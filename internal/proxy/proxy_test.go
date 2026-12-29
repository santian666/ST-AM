package proxy

import (
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"fymuse/internal/store"
)

func TestParseAndAutoAssignAndBridgeE2E(t *testing.T) {
	// 1. 验证静态与动态代理解析及粘性会话派生
	raw := `
198.51.100.11:1080:userA:passA #美国静态1
socks5://198.51.100.12:1080:userB:passB #美国静态2
socks5://acct-sess-{session}:secret@gate.example.com:1080 #动态住宅池
`
	items, errs := ParseProxyLines(raw, "", "socks5")
	if len(errs) != 0 || len(items) != 3 {
		t.Fatalf("解析代理异常: items=%d errs=%v", len(items), errs)
	}
	if items[0].Kind != store.ProxyKindStatic || items[1].Kind != store.ProxyKindStatic {
		t.Fatalf("前两条应识别为静态 IP: %+v", items[:2])
	}
	if items[2].Kind != store.ProxyKindDynamic {
		t.Fatalf("第三条含 {session} 应识别为动态 IP: %+v", items[2])
	}

	u1, _ := ResolveCredentials(items[2], "env_1111", "seedA")
	u2, _ := ResolveCredentials(items[2], "env_2222", "seedB")
	u1Rotated, _ := ResolveCredentials(items[2], "env_1111", "seedC")
	if u1 == u2 || u1 == u1Rotated || strings.Contains(u1, "{session}") {
		t.Fatalf("动态粘性会话派生错误: u1=%s u2=%s u1Rotated=%s", u1, u2, u1Rotated)
	}

	// 2. 验证 SQLite 存储与智能自动分配（2 条静态 + 1 条动态分配给 4 个独立环境）
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer st.Close()

	if _, err := st.BatchInsertProxies(items); err != nil {
		t.Fatalf("写入代理池失败: %v", err)
	}
	var accIDs []int64
	for i := 1; i <= 4; i++ {
		acc, err := st.CreateAccount("muse", "Muse-测试"+strconv.Itoa(i), "主力组", "", "", store.ProxyModeDirect, 0)
		if err != nil {
			t.Fatalf("创建环境失败: %v", err)
		}
		accIDs = append(accIDs, acc.ID)
	}

	assigned, err := AutoAssignProxies(st, accIDs, StrategySmart)
	if err != nil || assigned != 4 {
		t.Fatalf("自动分配失败: assigned=%d err=%v", assigned, err)
	}
	accs, err := st.ListAccounts(store.AccountFilter{Limit: 10})
	if err != nil {
		t.Fatalf("查询环境失败: %v", err)
	}
	staticUsed := map[int64]int{}
	dynamicCount := 0
	for _, a := range accs {
		if a.ProxyMode == store.ProxyModeStatic {
			staticUsed[a.ProxyID]++
		} else if a.ProxyMode == store.ProxyModeDynamic {
			dynamicCount++
		}
	}
	// 2 条静态 IP 应各被独享分配 1 次，其余 2 个环境自动落入动态粘性池
	if len(staticUsed) != 2 || dynamicCount != 2 {
		t.Fatalf("智能分配比例不符合预期: staticUsed=%v dynamicCount=%d", staticUsed, dynamicCount)
	}
	for pid, cnt := range staticUsed {
		if cnt != 1 {
			t.Fatalf("静态 IP #%d 被重复分配了 %d 次", pid, cnt)
		}
	}

	// 3. 端到端验证本地环境网桥 (EnvBridge) 对上游带认证 HTTP 代理转发 + 热换会话
	var lastProxyUser atomic.Value
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("MUSE_OK"))
	}))
	defer targetSrv.Close()

	upstreamProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimPrefix(r.Header.Get("Proxy-Authorization"), "Basic ")
		rawAuth, _ := base64.StdEncoding.DecodeString(auth)
		userPass := string(rawAuth)
		if !strings.HasSuffix(userPass, ":pass123") {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		lastProxyUser.Store(strings.TrimSuffix(userPass, ":pass123"))
		resp, err := http.Get(r.URL.String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer upstreamProxy.Close()

	upURL, _ := url.Parse(upstreamProxy.URL)
	upHost, upPortStr, _ := net.SplitHostPort(upURL.Host)
	upPort, _ := strconv.Atoi(upPortStr)

	dynProxy := store.ProxyItem{
		Kind:     store.ProxyKindDynamic,
		Protocol: "http",
		Host:     upHost,
		Port:     upPort,
		Username: "muse-{session}",
		Password: "pass123",
	}
	bridge, err := StartEnvBridge(dynProxy, "env_abcd12", "seed01")
	if err != nil {
		t.Fatalf("启动本地网桥失败: %v", err)
	}
	defer bridge.Close()

	bridgeURL, _ := url.Parse(bridge.LocalProxyURL())
	cli := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(bridgeURL)}}

	resp1, err := cli.Get(targetSrv.URL)
	if err != nil {
		t.Fatalf("通过本地网桥请求失败: %v", err)
	}
	b1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if string(b1) != "MUSE_OK" {
		t.Fatalf("响应异常: %s", string(b1))
	}
	firstSessionUser, _ := lastProxyUser.Load().(string)

	// 模拟点击「换 IP」热刷新会话种子，无需重启浏览器网桥
	bridge.UpdateUpstream(dynProxy, "seed99")
	resp2, err := cli.Get(targetSrv.URL)
	if err != nil {
		t.Fatalf("热切换后请求失败: %v", err)
	}
	_ = resp2.Body.Close()
	secondSessionUser, _ := lastProxyUser.Load().(string)
	if firstSessionUser == "" || secondSessionUser == "" || firstSessionUser == secondSessionUser {
		t.Fatalf("动态会话热切换未生效: first=%s second=%s", firstSessionUser, secondSessionUser)
	}

	// 4. 验证多平台隔离过滤、登录态同步及全局设置读写
	if err := st.SetPlatformEnabled("chatgpt", true); err != nil {
		t.Fatalf("启用平台失败: %v", err)
	}
	customPlat, err := st.AddCustomPlatform("Kimi", "Kimi", "https://kimi.moonshot.cn/", "#0EA5E9")
	if err != nil || customPlat.ID == "" {
		t.Fatalf("添加自定义平台失败: %v", err)
	}
	gptAcc, err := st.CreateAccount("chatgpt", "GPT-01", "默认分组", "", "", store.ProxyModeDirect, 0)
	if err != nil {
		t.Fatalf("创建 GPT 账号失败: %v", err)
	}
	if err := st.UpdateAccountAuthStatus(gptAcc.ID, store.AuthAuthenticated, "dev@example.com", "Plus"); err != nil {
		t.Fatalf("更新登录态失败: %v", err)
	}

	museList, _ := st.ListAccounts(store.AccountFilter{PlatformID: "muse"})
	gptList, _ := st.ListAccounts(store.AccountFilter{PlatformID: "chatgpt"})
	if len(museList) != 4 || len(gptList) != 1 {
		t.Fatalf("平台过滤不隔离: muse=%d gpt=%d", len(museList), len(gptList))
	}
	if gptList[0].AuthState != store.AuthAuthenticated || gptList[0].LoginIdentity != "dev@example.com" || gptList[0].QuotaSummary != "Plus" {
		t.Fatalf("登录态字段同步异常: %+v", gptList[0])
	}

	cfg := st.GetGlobalSettings()
	cfg.MaxWarmViews = 12
	cfg.DefaultPageZoom = 110
	cfg.MinimizeToTray = true
	if err := st.SaveGlobalSettings(cfg); err != nil {
		t.Fatalf("保存全局设置失败: %v", err)
	}
	reloadedCfg := st.GetGlobalSettings()
	if reloadedCfg.MaxWarmViews != 12 || reloadedCfg.DefaultPageZoom != 110 || !reloadedCfg.MinimizeToTray {
		t.Fatalf("读取全局设置不一致: %+v", reloadedCfg)
	}
}
