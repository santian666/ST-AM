package proxy

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"fymuse/internal/store"
)

func TestBridgeLocalDirectVsBoundProxyAntiLeak(t *testing.T) {
	// 本地模拟目标站点
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("direct-ok"))
	}))
	defer origin.Close()

	// 1. 未导入代理 / 本机直连模式 (requireProxy=false)：自动使用本地网络直连
	br, err := StartEnvBridge(store.ProxyItem{}, "env_test_direct", "seed_01")
	if err != nil {
		t.Fatalf("StartEnvBridge failed: %v", err)
	}
	defer br.Close()

	pURL, _ := url.Parse(br.LocalProxyURL())
	cli := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(pURL)},
		Timeout:   4 * time.Second,
	}
	resp, err := cli.Get(origin.URL)
	if err != nil {
		t.Fatalf("expected empty-pool direct mode to route via local network, got err: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK in direct mode, got %d", resp.StatusCode)
	}

	// 2. 账号已绑定代理但代理节点缺失/失效 (requireProxy=true)：严格阻断，绝不静默回退本机直连
	br.UpdateUpstreamWithPolicy(store.ProxyItem{}, "seed_02", true)
	resp2, err := cli.Get(origin.URL)
	if err == nil {
		defer resp2.Body.Close()
		if resp2.StatusCode == http.StatusOK {
			t.Fatalf("anti-leak violation: bound proxy mode fell back to local direct network!")
		}
	}
}
