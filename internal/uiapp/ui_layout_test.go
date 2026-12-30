package uiapp

import (
	"fmt"
	"strings"
	"testing"

	"fymuse/internal/env"
	"fymuse/internal/store"
	"fymuse/internal/updater"

	"github.com/egoist/mygo/ui"
)

func TestTenAccountsFitSingleViewportAndArchiveRestoreButtonsWork(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var created []*store.AccountEnv
	for i := 1; i <= 10; i++ {
		email := fmt.Sprintf("muse%06d@example.com", 100000+i)
		cookie := fmt.Sprintf(`[{"name":"hatch_sess","value":"valid_session_token_%02d_1234567890","domain":".muse.ai"}]`, i)
		acc, err := st.CreateAccountWithMail("muse", email, "", "", email, "http://mail.example.com/api", cookie, store.ProxyModeStatic, 0)
		if err != nil {
			t.Fatalf("create acc %d: %v", i, err)
		}
		_ = st.UpdateAccountQuotaDetail(acc.ID, "已用 0%", "免费版", 0, store.QuotaStateNormal, "1月5日 06:57 重置", "")
		_ = st.UpdateAccountProbe(acc.ID, fmt.Sprintf("198.51.100.%d", 10+i), "US", 2010)
		created = append(created, acc)
	}

	app := NewAppUI(st, "0.0.1")
	defer app.Shutdown()

	// 按用户实测 125% DPI 下的窗口客户区尺寸 (1305 × 793 DIPs) 渲染完整界面
	tt := ui.NewTester(app.View, 1305, 793)

	// 0. 校验右侧会话 WebView 顶边 (Y=80 DIP) 与左边 (X=364 DIP) 严格落在 4-DIP 物理整数像素网格上，零亚像素重采样
	chatBarRect, okBar := tt.Find("右侧对话顶栏")
	if !okBar {
		t.Fatalf("expected '右侧对话顶栏' found")
	}
	wvStartX := chatBarRect.X
	wvStartY := chatBarRect.Y + chatBarRect.H
	if wvStartX != 364 || wvStartY != 80 {
		t.Fatalf("WebView origin not on 4-DIP integer pixel grid: got X=%.2f (want 364), Y=%.2f (want 80); chatBar=%+v", wvStartX, wvStartY, chatBarRect)
	}

	// 1. 校验 10 个账号全部在单屏内完整可见且零重叠
	footerRect, ok := tt.Find("在线 10 / 10")
	if !ok {
		t.Fatalf("expected footer '在线 10 / 10' visible")
	}
	var prevBottom float32
	for i, acc := range created {
		nameRect, ok := tt.Find(acc.Name)
		if !ok {
			t.Fatalf("account #%d (%s) not found in tree", i+1, acc.Name)
		}
		if i > 0 && nameRect.Y <= prevBottom {
			t.Fatalf("account #%d overlaps previous account: prevBottom=%.1f curY=%.1f", i+1, prevBottom, nameRect.Y)
		}
		if nameRect.Y+nameRect.H >= footerRect.Y {
			t.Fatalf("10th account clipped by footer: nameBottom=%.1f footerY=%.1f", nameRect.Y+nameRect.H, footerRect.Y)
		}
		prevBottom = nameRect.Y + nameRect.H

		archBtnRect, okA := tt.Find(fmt.Sprintf("归档-%d", acc.ID))
		delBtnRect, okD := tt.Find(fmt.Sprintf("删除-%d", acc.ID))
		if !okA || !okD {
			t.Fatalf("archive/delete buttons missing on row #%d", i+1)
		}
		if archBtnRect.X+archBtnRect.W > delBtnRect.X {
			t.Fatalf("archive and delete buttons overlap on row #%d: archEnd=%.1f delX=%.1f", i+1, archBtnRect.X+archBtnRect.W, delBtnRect.X)
		}
		if nameRect.X+nameRect.W > archBtnRect.X {
			t.Fatalf("account name overlaps archive button on row #%d: nameEnd=%.1f archX=%.1f", i+1, nameRect.X+nameRect.W, archBtnRect.X)
		}
	}

	// 2. 点击第 1 个账号卡片右侧的「归档」按钮：验证自动从左侧隐藏，但绝不退出账号、不清空 Cookie
	first := created[0]
	tt.Click(fmt.Sprintf("归档-%d", first.ID))
	tt.Frame()

	dbFirst, err := st.GetAccount(first.ID)
	if err != nil || !dbFirst.Archived {
		t.Fatalf("CLICK DID NOT TRIGGER ARCHIVE! dbFirst.Archived=%v err=%v texts=%v", dbFirst != nil && dbFirst.Archived, err, tt.Texts())
	}
	if _, stillVisible := tt.Find(first.Name); stillVisible {
		t.Fatalf("archived account %s should be hidden from active sidebar; texts=%v", first.Name, tt.Texts())
	}
	if dbFirst.AuthState != store.AuthAuthenticated || dbFirst.CookieRaw == "" {
		t.Fatalf("archiving must NOT log out or clear cookies! got auth=%q cookieLen=%d", dbFirst.AuthState, len(dbFirst.CookieRaw))
	}

	// 3. 进入「账号管理 -> 已归档」点击「恢复显示」，验证无损还原回左侧列表且保持已登录状态
	tt.Click("账号管理")
	tt.Frame()
	tt.Click("已归档 (1)")
	tt.Frame()
	tt.Click("恢复显示")
	tt.Frame()

	dbRestored, err := st.GetAccount(first.ID)
	if err != nil || dbRestored.Archived {
		t.Fatalf("expected account #%d restored to active", first.ID)
	}
	if dbRestored.AuthState != store.AuthAuthenticated || dbRestored.CookieRaw == "" {
		t.Fatalf("restored account lost authentication! auth=%q cookieLen=%d", dbRestored.AuthState, len(dbRestored.CookieRaw))
	}

	// 切回工作台，确认还原后的账号重新出现在左侧列表，再测试点击「删除」按钮正常唤起确认框
	tt.Click("账号管理")
	tt.Frame()
	if _, visibleAgain := tt.Find(first.Name); !visibleAgain {
		t.Fatalf("restored account %s should reappear in sidebar", first.Name)
	}
	tt.Click(fmt.Sprintf("删除-%d", first.ID))
	tt.Frame()
	if !app.dlg.delOpen.Peek() {
		t.Fatalf("clicking delete icon button should open delete confirmation dialog")
	}
	app.dlg.delOpen.Set(false)
	tt.Frame()

	// 4. 验证新增弹窗「只创建」仅创建待登录账号而不触发自动登录
	tt.Click("新增账号")
	tt.Frame()
	app.dlg.createCookie.Set("muse999001@example.com----http://mail.example.com/api/controller.php?username=muse999001@example.com&password=abc")
	app.dlg.createAutoAssign.Set(false)
	tt.Frame()
	tt.Click("只创建 (1)")
	tt.Frame()

	allAccs, _ := st.ListAccounts(store.AccountFilter{PlatformID: "muse"})
	if len(allAccs) != 11 {
		t.Fatalf("expected 11 accounts after create-only, got %d", len(allAccs))
	}
	newest := allAccs[len(allAccs)-1]
	if newest.AuthState != store.AuthUnauthenticated || app.envMgr.GetAutoLoginProgress(newest.ID).Active {
		t.Fatalf("create-only must NOT start auto-login: auth=%q prog=%+v", newest.AuthState, app.envMgr.GetAutoLoginProgress(newest.ID))
	}

	// 5. 验证分栏视口自适应像素网格对齐缩放：125% DPI 下 937 DIP 窄分栏自动选用 80% (1.25 × 0.80 = 1.000 严格 1:1 物理像素网格)
	effZoom := store.ComputeEffectivePageZoom(st.GetGlobalSettings(), 956, 1.25)
	if effZoom != 0.80 || effZoom*1.25 != 1.0 {
		t.Fatalf("expected exact 0.80 zoom (1.000 DPR) on 125%% DPI split pane, got zoom=%.4f dpr=%.4f", effZoom, effZoom*1.25)
	}
	// 当窗口拉宽至右侧 >= 1160 DIP 时，自动无损恢复为 100% 原生比例
	if widePct := store.ComputeEffectivePageZoomPct(st.GetGlobalSettings(), 1180, 1.25); widePct != 100 {
		t.Fatalf("expected 100%% zoom when right pane >= 1160 DIP, got %d%%", widePct)
	}

	// 6. 验证「添加或启用 AI 平台」弹窗所有输入框与下拉选择器严格收敛在弹窗边界内，零越界零重叠
	app.openAddPlatformDialog()
	tt.Frame()
	nameIn, okN := tt.Find("平台名称")
	shortIn, okS := tt.Find("导轨简称")
	colorSel, okC := tt.Find("标签配色")
	urlIn, okU := tt.Find("入口网址")
	if !okN || !okS || !okC || !okU {
		t.Fatalf("missing controls in add platform dialog: name=%v short=%v color=%v url=%v", okN, okS, okC, okU)
	}
	if nameIn.X+nameIn.W > shortIn.X || shortIn.X+shortIn.W > colorSel.X {
		t.Fatalf("add platform row controls overlap: nameEnd=%.1f short=[%.1f..%.1f] colorX=%.1f",
			nameIn.X+nameIn.W, shortIn.X, shortIn.X+shortIn.W, colorSel.X)
	}
	rowRight := colorSel.X + colorSel.W
	urlRight := urlIn.X + urlIn.W
	if rowRight > urlRight+2 {
		t.Fatalf("color select overflows dialog content right boundary: colorRight=%.1f urlRight=%.1f", rowRight, urlRight)
	}

	// 7. 验证账号悬浮详情提示按二字标签逐行对齐排版，无重复"重置"、无英文"tokens left"混排、无超长乱折行
	tip := formatAccountRowTooltip(AccountRow{
		Env: store.AccountEnv{
			Name:           "muse600001@example.com",
			AuthState:      store.AuthAuthenticated,
			QuotaPlan:      "免费版",
			QuotaUsedPct:   0,
			QuotaResetText: "1月5日 06:57 重置",
			QuotaExtraText: "0% used (18 tokens left)",
			ProxyMode:      store.ProxyModeStatic,
			ExitIP:         "198.51.100.24",
			ExitRegion:     "US",
			LatencyMs:      1970,
		},
	})
	if strings.Contains(tip, "tokens left") || strings.Contains(tip, "重置：1月5日 06:57 重置") {
		t.Fatalf("tooltip still contains unlocalized English or duplicate reset word:\n%s", tip)
	}
	for _, line := range strings.Split(tip, "\n") {
		if len([]rune(line)) > 42 {
			t.Fatalf("tooltip line too long (causes ugly mid-word wrapping): %q", line)
		}
	}
}

// TestSwitchSessionWhileAutoLoginProgressMutates 真实模拟批量自动登录高频刷新进度期间，鼠标按下与松开之间触发多次列表更新，点击切换运行中会话必须 100% 生效
func TestSwitchSessionWhileAutoLoginProgressMutates(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var accs []*store.AccountEnv
	for i := 1; i <= 7; i++ {
		email := fmt.Sprintf("muse%06d@example.com", 200000+i)
		cookie := ""
		if i <= 6 {
			cookie = fmt.Sprintf(`[{"name":"hatch_sess","value":"valid_session_token_%02d_1234567890","domain":".muse.ai"}]`, i)
		}
		acc, err := st.CreateAccountWithMail("muse", email, "", "", email, "http://mail.example.com/api", cookie, store.ProxyModeStatic, 0)
		if err != nil {
			t.Fatalf("create acc %d: %v", i, err)
		}
		accs = append(accs, acc)
	}

	app := NewAppUI(st, "0.0.1")
	defer app.Shutdown()

	// 当前处于正在登录的第 7 个账号
	loginAcc := accs[6]
	runningTarget := accs[1]
	app.selectAccount(loginAcc.ID)

	tt := ui.NewTester(app.View, 1305, 793)

	cardRect, ok := tt.Find(fmt.Sprintf("账号卡片-%d", runningTarget.ID))
	if !ok {
		t.Fatalf("target running session card not found")
	}
	clickPt := cardRect.Center()

	// 1. 鼠标左键按下目标运行中会话卡片
	tt.PressButton(clickPt, 0, 1)

	// 2. 在鼠标尚未松开的 80~150ms 窗口内，模拟后台自动登录连续触发进度文案变更与全量列表快照刷新
	steps := []string{"正在启动独立浏览器环境…", "正在自动输入邮箱…", "正在接收邮箱验证码…", "已获验证码 839201，正在确认登录…"}
	for _, msg := range steps {
		cur := app.accountRows.Peek()
		next := make([]AccountRow, len(cur))
		copy(next, cur)
		for i := range next {
			if next[i].Env.ID == loginAcc.ID {
				next[i].LoginProg = env.AutoLoginProgress{Active: true, Text: msg}
			}
		}
		app.accountRows.Set(next)
		tt.Frame()
	}
	app.reloadAllOnMain()
	tt.Frame()

	// 3. 鼠标左键松开：必须立即切换到点击的目标运行中会话，绝不能吞点击失效
	tt.ReleaseButton(clickPt, 0)

	if got := app.activeAccID.Peek(); got != runningTarget.ID {
		t.Fatalf("click to switch running session during auto-login FAILED: activeAccID=%d, want %d", got, runningTarget.ID)
	}
	if stageID := app.activeStageSig.Peek().AccID; stageID != runningTarget.ID {
		t.Fatalf("stage did not switch to running session: stage.AccID=%d, want %d", stageID, runningTarget.ID)
	}
}

// TestSettingsPageSingleScreenAlignmentAndEnvironmentPersistence 校验新设置页在 1305×793 视口下单屏完整展示、右侧控件共轴对齐零重叠、且新环境参数即时落盘
func TestSettingsPageSingleScreenAlignmentAndEnvironmentPersistence(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	app := NewAppUI(st, "0.0.1")
	defer app.Shutdown()

	tt := ui.NewTester(app.View, 1305, 793)
	tt.Click("设置")
	tt.Frame()

	selectPairs := [][2]string{
		{"每账号随机硬件指纹（Canvas / WebGL / 声卡 / 设备）", "硬件指纹隔离模式"},
		{"WebRTC 防泄漏策略", "WebRTC防泄漏模式"},
		{"时区 / 语言 / 地理坐标", "时区与语言模式"},
		{"默认代理分配策略", "默认代理分配模式"},
		{"会话网页缩放", "会话网页缩放模式"},
	}
	var refX, refW float32
	for i, pair := range selectPairs {
		titleRect, okT := tt.Find(pair[0])
		r, ok := tt.Find(pair[1])
		if !okT || !ok {
			t.Fatalf("settings row %v not found (title=%v select=%v)", pair, okT, ok)
		}
		if titleRect.X+titleRect.W > r.X {
			t.Fatalf("settings row %q text overlaps select: textEnd=%.1f selectX=%.1f", pair[0], titleRect.X+titleRect.W, r.X)
		}
		if r.W != settingsControlSelectWid {
			t.Fatalf("select %q width=%.1f, want %d", pair[1], r.W, settingsControlSelectWid)
		}
		if i == 0 {
			refX, refW = r.X, r.W
		} else if r.X != refX || r.W != refW {
			t.Fatalf("select %q misaligned: got X=%.1f W=%.1f, want X=%.1f W=%.1f", pair[1], r.X, r.W, refX, refW)
		}
	}

	// 校验底部最后一项仍在单屏视口 (Y < 793) 内完整展示，无需滚动且零裁切
	lastRow, okLast := tt.Find("关闭最小化到托盘")
	if !okLast {
		t.Fatalf("bottom switch '关闭最小化到托盘' not visible in single screen")
	}
	if lastRow.Y+lastRow.H > 790 {
		t.Fatalf("settings bottom row overflows 793px viewport: bottom=%.1f", lastRow.Y+lastRow.H)
	}
	rightEdge := refX + refW
	if diff := (lastRow.X + lastRow.W) - rightEdge; diff < -2 || diff > 2 {
		t.Fatalf("switch right edge %.1f not aligned with select right edge %.1f", lastRow.X+lastRow.W, rightEdge)
	}

	// 校验修改新环境设置与低配省内存模式即时自动落盘生效
	app.cfgState.webrtcChoice.Set(webrtcDisabledLabel)
	app.cfgState.hwChoice.Set(hwNativeLabel)
	app.cfgState.strictProxyAntiLeak.Set(false)
	app.cfgState.autoLoginConcurrency.Set(12)
	app.cfgState.lowSpecMode.Set(true)
	tt.Frame()

	saved := st.GetGlobalSettings()
	if saved.WebRTCMode != "disabled" || saved.HardwareFingerprint != "native" || saved.StrictProxyAntiLeak != false || saved.AutoLoginConcurrency != 12 || !saved.LowSpecMode {
		t.Fatalf("new environment settings did not auto-save cleanly: %+v", saved)
	}

	// 恢复随机独立硬件指纹模式，验证同毫秒连续创建的 15 个账号全部拥有互不相同的随机硬件指纹（绝不雷同）
	app.cfgState.hwChoice.Set(hwIsolatedLabel)
	tt.Frame()
	cfgNow := st.GetGlobalSettings()
	fpSet := make(map[string]bool)
	hwSet := make(map[string]bool)
	for i := 0; i < 15; i++ {
		acc, err := st.CreateAccountWithMail("muse", fmt.Sprintf("rand%02d@example.com", i), "", "", "", "", "", store.ProxyModeDirect, 0)
		if err != nil {
			t.Fatalf("create account #%d: %v", i, err)
		}
		if acc.FpSeed == "" {
			t.Fatalf("account #%d missing crypto random FpSeed", i)
		}
		fp := env.BuildFingerprintForAccount(*acc, cfgNow)
		if fpSet[fp.FingerprintID] {
			t.Fatalf("collision on random FingerprintID %s at #%d", fp.FingerprintID, i)
		}
		fpSet[fp.FingerprintID] = true
		hwSet[fp.HardwareSummaryLabel()] = true
	}
	if len(hwSet) < 10 {
		t.Fatalf("expected diverse randomized hardware summaries across 15 batch accounts, got only %d unique", len(hwSet))
	}

	// 校验检测到 GitHub 新版本时：前台「设置」按钮红点角标、顶栏新版提醒胶囊与设置页「立即更新」按钮完整联动且零重叠
	app.activeTab.Set(TabWorkspace)
	app.updStatus.Set(updater.Status{
		CurrentVersion: "0.0.2",
		LatestVersion:  "0.0.9",
		SummaryNote:    "新增 GitHub 自动检测更新与覆盖升级",
		HasUpdate:      true,
		CheckedAt:      1798567000,
	})
	tt.Frame()

	if _, okDot := tt.Find("设置新版本红点"); !okDot {
		t.Fatalf("expected red update badge dot on foreground Settings button when HasUpdate=true")
	}
	topPill, okPill := tt.Find("顶栏新版本提醒")
	if !okPill {
		t.Fatalf("expected topbar new-version notification pill when HasUpdate=true")
	}
	assignBtn, okAssign := tt.Find("自动分配代理 IP")
	if okAssign && topPill.X+topPill.W > assignBtn.X {
		t.Fatalf("topbar update pill overlaps '分配 IP' button: pillEnd=%.1f assignX=%.1f", topPill.X+topPill.W, assignBtn.X)
	}

	// 点击顶栏提醒胶囊直达「设置」页，验证「检查更新」与「立即更新 v0.0.9」按钮不重叠且整页仍在单屏内
	tt.Click("顶栏新版本提醒")
	tt.Frame()
	if app.activeTab.Peek() != TabSettings {
		t.Fatalf("clicking topbar update pill should navigate to Settings tab")
	}
	chkBtn, okChk := tt.Find("检查更新按钮")
	updBtn, okUpd := tt.Find("立即更新按钮")
	if !okChk || !okUpd {
		t.Fatalf("missing update buttons in Settings card: check=%v update=%v", okChk, okUpd)
	}
	if chkBtn.X+chkBtn.W > updBtn.X {
		t.Fatalf("check and apply update buttons overlap: chkEnd=%.1f updX=%.1f", chkBtn.X+chkBtn.W, updBtn.X)
	}
	lastAfterUpd, okLast2 := tt.Find("关闭最小化到托盘")
	if !okLast2 || lastAfterUpd.Y+lastAfterUpd.H > 790 {
		t.Fatalf("settings bottom row overflows single 793px viewport after adding update card: ok=%v bottom=%.1f", okLast2, lastAfterUpd.Y+lastAfterUpd.H)
	}
}

func TestCreateAndEditPasswordAccountDialogLayoutAndPersistence(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	app := NewAppUI(st, "0.0.2")
	defer app.Shutdown()

	tt := ui.NewTester(app.View, 1305, 793)

	// 1. 打开新增账号弹窗，粘贴「邮箱----密码----接码网址」与「邮箱----密码」混合格式，验证自动识别计数与落库
	app.openCreateAccountDialog()
	tt.Frame()
	app.dlg.createAutoAssign.Set(false)
	app.dlg.createCookie.Set(strings.Join([]string{
		"demo_pw01@example.com----Demo#102030aA!----https://mail-gateway.example.com/a/demo_pw01@example.com",
		"demo_pw02@example.com----Demo#405060bB!",
		"demo_otp3@example.com----http://mail.example.com/api/controller.php?username=demo_otp3@example.com&password=tok",
	}, "\n"))
	tt.Frame()

	if _, okBadge := tt.Find("已识别 3 个账号（2 个优先密码登录）"); !okBadge {
		t.Fatalf("expected live password recognition count badge in create dialog, texts=%v", tt.Texts())
	}

	tt.Click("只创建 (3)")
	tt.Frame()

	accs, err := st.ListAccounts(store.AccountFilter{PlatformID: "muse"})
	if err != nil || len(accs) != 3 {
		t.Fatalf("expected 3 created accounts, got len=%d err=%v", len(accs), err)
	}
	if accs[0].LoginEmail != "demo_pw01@example.com" || accs[0].LoginPassword != "Demo#102030aA!" || accs[0].MailAPIURL != "https://mail-gateway.example.com/a/demo_pw01@example.com" {
		t.Fatalf("acc[0] credentials mismatch: %+v", accs[0])
	}
	if accs[1].LoginEmail != "demo_pw02@example.com" || accs[1].LoginPassword != "Demo#405060bB!" || accs[1].MailAPIURL != "" {
		t.Fatalf("acc[1] credentials mismatch: %+v", accs[1])
	}
	if accs[2].LoginEmail != "demo_otp3@example.com" || accs[2].LoginPassword != "" || accs[2].MailAPIURL == "" {
		t.Fatalf("acc[2] credentials mismatch: %+v", accs[2])
	}

	// 2. 打开编辑账号弹窗，校验新增的「登录邮箱」「登录密码」「接码网址」与上下控件严格零重叠，且修改可持久化
	app.openEditAccountDialog(accs[0])
	tt.Frame()

	emailRect, okEm := tt.Find("登录邮箱")
	pwRect, okPw := tt.Find("登录密码")
	mailURLRect, okUrl := tt.Find("接码网址")
	saveRect, okSave := tt.Find("保存")
	if !okEm || !okPw || !okUrl || !okSave {
		t.Fatalf("missing controls in edit dialog: email=%v pw=%v url=%v save=%v", okEm, okPw, okUrl, okSave)
	}
	if emailRect.X+emailRect.W > pwRect.X {
		t.Fatalf("edit email overlaps edit password: emailEnd=%.1f pwX=%.1f", emailRect.X+emailRect.W, pwRect.X)
	}
	if emailRect.Y+emailRect.H >= mailURLRect.Y {
		t.Fatalf("credentials row overlaps mail URL field: emailBottom=%.1f urlY=%.1f", emailRect.Y+emailRect.H, mailURLRect.Y)
	}
	if saveRect.Y+saveRect.H > 790 {
		t.Fatalf("edit dialog save button clipped outside 793px viewport: bottom=%.1f", saveRect.Y+saveRect.H)
	}

	app.dlg.editPassword.Set("Updated#998877zZ!")
	tt.Click("保存")
	tt.Frame()

	reloaded, err := st.GetAccount(accs[0].ID)
	if err != nil || reloaded.LoginPassword != "Updated#998877zZ!" {
		t.Fatalf("expected updated password persisted, got %+v err=%v", reloaded, err)
	}
}
