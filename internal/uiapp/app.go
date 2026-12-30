package uiapp

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fymuse/internal/env"
	"fymuse/internal/proxy"
	"fymuse/internal/store"
	"fymuse/internal/sys"
	"fymuse/internal/updater"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	TabWorkspace = 0 // 默认主界面：平台账号与右侧对话窗口
	TabAccounts  = 1 // 左上角标签：账号管理
	TabProxies   = 2 // 左上角标签：代理池
	TabSettings  = 3 // 仅通过左下角「设置」进入
)

type AccountRow struct {
	Env             store.AccountEnv
	FpSummary       string
	FpGeo           string
	Active          bool
	Loading         bool
	Probing         bool
	QuotaRefreshing bool
	ErrText         string
	LoginProg       env.AutoLoginProgress
}

type ProxyRow struct {
	Item    store.ProxyItem
	Testing bool
}

type stageViewState struct {
	AccID     int64
	AccName   string
	PlatShort string
	Loading   bool
	ErrText   string
	WebView   *mygo.WebView
}

type AppUI struct {
	st      *store.Store
	envMgr  *env.Manager
	updSvc  *updater.Service
	mainWin *mygo.Window
	version string
	quitFn  func()

	uiCtxMu sync.RWMutex
	uiCtx   *ui.Context

	reloadReqCh   chan struct{}
	progressReqCh chan struct{}
	reloadGen     atomic.Uint64

	probeMu      sync.Mutex
	probingAccs  map[int64]bool
	testingProxs map[int64]bool
	accCache     map[int64]AccountRow

	// 顶栏与全局响应式信号
	activeTab        *ui.Signal[int] // 0: 对话工作台 | 1: 账号管理 | 2: 代理池 | 3: 设置(仅设置按钮进入)
	darkTheme        *ui.Signal[bool]
	sidebarWidth     *ui.Signal[float32]
	effectiveZoomPct *ui.Signal[int]
	sessionTick      *ui.Signal[int]
	activeStageSig   *ui.Signal[stageViewState]
	bgViewsSig       *ui.Signal[[]*mygo.WebView]
	updStatus        *ui.Signal[updater.Status]

	// 平台导航导轨信号
	selectedPlatID *ui.Signal[string]
	enabledPlats   *ui.Signal[[]store.Platform]
	allPlats       *ui.Signal[[]store.Platform]
	lastAccByPlat  map[string]int64

	// 中间列（当前选中平台下的账号列表）与右侧激活账号信号
	accQuery     *ui.Signal[string]
	accGroup     *ui.Signal[string]
	groupOptions *ui.Signal[[]string]
	activeAccID  *ui.Signal[int64]
	batchMode    *ui.Signal[bool]
	accChosen    *ui.Set[int64]
	accountRows  *ui.Signal[[]AccountRow]

	// 顶栏「账号管理」总表专用信号
	mgrArchiveMode *ui.Signal[string] // active: 使用中 | archived: 已归档
	mgrCatCounts   *ui.Signal[store.AccountCategoryCounts]
	mgrPlatFilter  *ui.Signal[string]
	mgrPlatOptions *ui.Signal[[]string]
	mgrPlatMap     map[string]string
	mgrSelected    *ui.Signal[int64]
	mgrChosen      *ui.Set[int64]
	mgrAccountRows *ui.Signal[[]AccountRow]

	// 代理池表格信号
	prxQuery    *ui.Signal[string]
	prxKind     *ui.Signal[string]
	prxSort     *ui.Signal[ui.SortOrder]
	prxSelected *ui.Signal[int64]
	prxChosen   *ui.Set[int64]
	proxyRows   *ui.Signal[[]ProxyRow]

	// 全局设置表单信号
	cfgState settingsSignals

	dlg dialogsState
}

func NewAppUI(st *store.Store, version string) *AppUI {
	a := &AppUI{
		st:            st,
		version:       version,
		reloadReqCh:   make(chan struct{}, 1),
		progressReqCh: make(chan struct{}, 1),
		probingAccs:   make(map[int64]bool),
		testingProxs:  make(map[int64]bool),
		accCache:      make(map[int64]AccountRow),
		lastAccByPlat: make(map[string]int64),
	}
	a.envMgr = env.NewManager(st, a.PostReloadAll)
	a.envMgr.SetFastCallbacks(a.PostProgressRefresh, a.onAccountWebViewReady)
	a.envMgr.SetNoticeCallback(a.toast)

	// 首次运行自动探测低配电脑（<=8GB 内存或 <=4 线程 CPU），自动启用省内存流畅模式并调优安全并发与保活数
	if st.GetSetting("low_spec_probed_v1", "") == "" {
		if sys.IsLowSpecHardware() {
			initCfg := st.GetGlobalSettings()
			initCfg.LowSpecMode = true
			if initCfg.MaxWarmViews > 4 {
				initCfg.MaxWarmViews = 4
			}
			if initCfg.AutoLoginConcurrency > 4 {
				initCfg.AutoLoginConcurrency = 4
			}
			_ = st.SaveGlobalSettings(initCfg)
		}
		_ = st.SetSetting("low_spec_probed_v1", "1")
	}

	cfg := st.GetGlobalSettings()
	sys.SetPreventSleep(cfg.PreventSleep)

	a.activeTab = ui.NewSignal(0)
	a.darkTheme = ui.NewSignal(cfg.Theme == "dark")
	a.sidebarWidth = ui.NewSignal[float32](312)
	a.effectiveZoomPct = ui.NewSignal(a.envMgr.EffectivePageZoomPct())
	a.sessionTick = ui.NewSignal(0)
	a.activeStageSig = ui.NewSignal(stageViewState{})
	a.bgViewsSig = ui.NewSignalFunc([]*mygo.WebView{}, slices.Equal)
	a.updStatus = ui.NewSignal(updater.Status{CurrentVersion: updater.NormalizeVersion(version)})
	a.updSvc = updater.NewService(st, version, func(ust updater.Status) {
		a.postUI(func() {
			a.updStatus.Set(ust)
		})
	}, func() {
		a.requestAppQuitForUpdate()
	})

	a.selectedPlatID = ui.NewSignal(store.DefaultPlatform)
	a.enabledPlats = ui.NewSignalFunc([]store.Platform{}, slices.Equal)
	a.allPlats = ui.NewSignalFunc([]store.Platform{}, slices.Equal)

	a.accQuery = ui.NewSignal("")
	a.accGroup = ui.NewSignal("全部分组")
	a.groupOptions = ui.NewSignalFunc([]string{"全部分组", store.DefaultGroup}, slices.Equal)
	a.activeAccID = ui.NewSignal[int64](0)
	a.batchMode = ui.NewSignal(false)
	a.accChosen = ui.NewSet[int64]()
	a.accountRows = ui.NewSignalFunc([]AccountRow{}, slices.Equal)

	a.mgrArchiveMode = ui.NewSignal(store.ArchiveFilterActive)
	a.mgrCatCounts = ui.NewSignal(store.AccountCategoryCounts{})
	a.mgrPlatFilter = ui.NewSignal("全部平台")
	a.mgrPlatOptions = ui.NewSignalFunc([]string{"全部平台"}, slices.Equal)
	a.mgrPlatMap = make(map[string]string)
	a.mgrSelected = ui.NewSignal[int64](0)
	a.mgrChosen = ui.NewSet[int64]()
	a.mgrAccountRows = ui.NewSignalFunc([]AccountRow{}, slices.Equal)

	a.prxQuery = ui.NewSignal("")
	a.prxKind = ui.NewSignal("全部类型")
	a.prxSort = ui.NewSignal(ui.SortOrder{Column: "id", Descending: true})
	a.prxSelected = ui.NewSignal[int64](0)
	a.prxChosen = ui.NewSet[int64]()
	a.proxyRows = ui.NewSignalFunc([]ProxyRow{}, slices.Equal)

	a.initSettingsSignals(cfg)
	a.initDialogs()
	a.reloadAllOnMain()
	go a.backgroundReloadLoop()
	go a.progressReloadLoop()
	return a
}

func applyThemeSource(theme string) {
	switch theme {
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	case "system":
		mygo.Theme.SetSource(mygo.ThemeSystem)
	default:
		mygo.Theme.SetSource(mygo.ThemeLight)
	}
}

func (a *AppUI) syncWindowFrame(dark bool) {
	if a.mainWin == nil {
		return
	}
	sys.SyncWindowFrameTheme(a.mainWin.NativeHandle(), dark)
}

func (a *AppUI) syncWindowButtonsTheme(dark bool) {
	if a.mainWin == nil {
		return
	}
	if dark {
		a.mainWin.SetWindowButtonsTheme(mygo.ThemeDark)
	} else {
		a.mainWin.SetWindowButtonsTheme(mygo.ThemeLight)
	}
}

func computeRightStageWidthDIP(winWidthDIP, sidebarWidthDIP float32) float64 {
	return float64(winWidthDIP) - 52.0 - float64(sidebarWidthDIP)
}

func snapSidebarWidthToPixelGrid(w float32) float32 {
	// 对齐 4 DIP 网格，确保在 100%/125%/150%/175%/200% 任意 Windows DPI 下 WebView 左起点 (52+w)*scale 恒为精确整数物理像素
	snapped := float32(int((w+2.0)/4.0)) * 4.0
	if snapped < 220 {
		snapped = 220
	}
	return snapped
}

func (a *AppUI) BindWindow(w *mygo.Window) {
	a.mainWin = w
	applyThemeSource(a.st.GetGlobalSettings().Theme)
	a.syncWindowButtonsTheme(a.darkTheme.Peek())
	go a.syncWindowFrame(a.darkTheme.Peek())
	a.envMgr.BindWindow(w)
	w.OnFileDrop(func(e *mygo.FileDropEvent) {
		if e == nil || len(e.Paths) == 0 || a.activeTab.Peek() != TabWorkspace || a.hasOpenModalDialog() {
			return
		}
		stageLeft := int(50 + a.sidebarWidth.Peek())
		if e.X < stageLeft || e.Y < 76 {
			return
		}
		if curID := a.activeAccID.Peek(); curID > 0 {
			a.envMgr.HandleStageFileDrop(curID, e.Paths)
		}
	})
	a.updSvc.StartAutoCheckLoop(func(info updater.ReleaseInfo) {
		a.toast(fmt.Sprintf("发现新版本 v%s，点击左下角「设置」即可一键下载覆盖更新", info.Version))
	})
	dpiScale := sys.WindowDPIScale(w.NativeHandle())
	winW, _ := w.ContentSize()
	if winW <= 200 {
		winW = 1320
	}
	pct := a.envMgr.SetStageViewport(computeRightStageWidthDIP(float32(winW), a.sidebarWidth.Peek()), dpiScale)
	a.effectiveZoomPct.Set(pct)
	rows := a.accountRows.Peek()
	if len(rows) > 0 {
		firstID := rows[0].Env.ID
		curPID := a.selectedPlatID.Peek()
		a.activeAccID.Set(firstID)
		a.lastAccByPlat[curPID] = firstID
		a.envMgr.PinPlatformActiveAccount(curPID, firstID)
		a.envMgr.EnsureWebView(firstID)
		a.syncActiveStageSignal()
		a.envMgr.PrewarmPlatformAccounts(curPID, firstID)
	}
}

func (a *AppUI) ShouldMinimizeToTray() bool {
	return a.st.GetGlobalSettings().MinimizeToTray
}

func (a *AppUI) BindQuitHandler(fn func()) {
	a.quitFn = fn
}

func (a *AppUI) requestAppQuitForUpdate() {
	a.postUI(func() {
		if a.quitFn != nil {
			a.quitFn()
		}
	})
}

func (a *AppUI) triggerManualUpdateCheck() {
	if a.updSvc == nil {
		return
	}
	go func() {
		info, err := a.updSvc.CheckLatest(true)
		if err != nil {
			a.toast("检测更新失败: " + err.Error())
			return
		}
		if info.HasUpdate {
			a.toast(fmt.Sprintf("发现新版本 v%s，可点击「立即更新」自动下载覆盖旧版", info.Version))
		} else {
			a.toast(fmt.Sprintf("当前 v%s 已是 GitHub 最新正式版本", a.updSvc.Snapshot().CurrentVersion))
		}
	}()
}

func (a *AppUI) triggerOneClickSelfUpdate() {
	if a.updSvc == nil {
		return
	}
	snap := a.updSvc.Snapshot()
	if snap.Downloading {
		return
	}
	a.toast(fmt.Sprintf("开始后台下载新版本 v%s，完成后将自动覆盖旧版并重启…", snap.LatestVersion))
	a.updSvc.StartDownloadAndApply(func(err error) {
		if err != nil {
			a.toast("自动更新失败: " + err.Error())
			return
		}
		a.toast("新版本覆盖完成，正在自动重启…")
	})
}

func (a *AppUI) Shutdown() {
	sys.SetPreventSleep(false)
	if a.updSvc != nil {
		a.updSvc.Stop()
	}
	if a.envMgr != nil {
		a.envMgr.StopAll()
	}
}

func (a *AppUI) postUI(fn func()) {
	a.uiCtxMu.RLock()
	c := a.uiCtx
	a.uiCtxMu.RUnlock()
	if c != nil {
		c.Post(fn)
	}
}

func (a *AppUI) toast(msg string) {
	a.postUI(func() {
		a.uiCtxMu.RLock()
		c := a.uiCtx
		a.uiCtxMu.RUnlock()
		if c != nil {
			c.Toast(msg)
		}
	})
}

func (a *AppUI) writeClipboard(text string) {
	a.postUI(func() {
		a.uiCtxMu.RLock()
		c := a.uiCtx
		a.uiCtxMu.RUnlock()
		if c != nil {
			c.WriteClipboard(text)
		}
	})
}

// PostProgressRefresh 轻量级内存进度刷新通道（零 SQLite 查询，专用于 10 并发登录进度文案与测额动画高频刷新，杜绝阻塞 UI）
func (a *AppUI) PostProgressRefresh() {
	select {
	case a.progressReqCh <- struct{}{}:
	default:
	}
}

func (a *AppUI) progressReloadLoop() {
	for range a.progressReqCh {
		time.Sleep(45 * time.Millisecond)
		select {
		case <-a.progressReqCh:
		default:
		}
		a.postUI(a.refreshInMemoryProgressOnMain)
	}
}

func (a *AppUI) refreshInMemoryProgressOnMain() {
	curRows := a.accountRows.Peek()
	if len(curRows) > 0 {
		nextRows := make([]AccountRow, len(curRows))
		a.probeMu.Lock()
		for i, item := range curRows {
			id := item.Env.ID
			sess := a.envMgr.GetSession(id)
			errTxt := ""
			if sess != nil {
				errTxt = sess.ErrText
			}
			r := AccountRow{
				Env:             item.Env,
				FpSummary:       item.FpSummary,
				FpGeo:           item.FpGeo,
				Active:          sess != nil && sess.WebView != nil,
				Loading:         sess != nil && sess.Loading,
				Probing:         a.probingAccs[id],
				QuotaRefreshing: a.envMgr.IsQuotaRefreshing(id),
				ErrText:         errTxt,
				LoginProg:       a.envMgr.GetAutoLoginProgress(id),
			}
			nextRows[i] = r
			a.accCache[id] = r
		}
		a.probeMu.Unlock()
		a.accountRows.Set(nextRows)
	}
	if a.activeTab.Peek() == TabAccounts {
		curMgr := a.mgrAccountRows.Peek()
		if len(curMgr) > 0 {
			nextMgr := make([]AccountRow, len(curMgr))
			a.probeMu.Lock()
			for i, item := range curMgr {
				id := item.Env.ID
				sess := a.envMgr.GetSession(id)
				errTxt := ""
				if sess != nil {
					errTxt = sess.ErrText
				}
				nextMgr[i] = AccountRow{
					Env:             item.Env,
					FpSummary:       item.FpSummary,
					FpGeo:           item.FpGeo,
					Active:          sess != nil && sess.WebView != nil,
					Loading:         sess != nil && sess.Loading,
					Probing:         a.probingAccs[id],
					QuotaRefreshing: a.envMgr.IsQuotaRefreshing(id),
					ErrText:         errTxt,
					LoginProg:       a.envMgr.GetAutoLoginProgress(id),
				}
			}
			a.probeMu.Unlock()
			a.mgrAccountRows.Set(nextMgr)
		}
	}
	a.syncActiveStageSignal()
	a.syncBgLoginViewsSignal()
	a.sessionTick.Update(func(n int) int { return n + 1 })
}

// onAccountWebViewReady 当后台 WebView 实例创建完成时 0ms 直通挂载到右侧会话舞台，无需等待 35ms SQLite 轮询
func (a *AppUI) onAccountWebViewReady(accountID int64) {
	a.postUI(func() {
		a.probeMu.Lock()
		if cached, ok := a.accCache[accountID]; ok {
			sess := a.envMgr.GetSession(accountID)
			cached.Active = sess != nil && sess.WebView != nil
			cached.Loading = sess != nil && sess.Loading
			if sess != nil {
				cached.ErrText = sess.ErrText
			}
			a.accCache[accountID] = cached
		}
		a.probeMu.Unlock()
		if a.activeAccID.Peek() == accountID {
			a.syncActiveStageSignal()
			if a.activeTab.Peek() == TabWorkspace && !a.hasOpenModalDialog() {
				if sess := a.envMgr.GetSession(accountID); sess != nil && sess.WebView != nil {
					sess.WebView.Focus()
				}
			}
		}
		a.syncBgLoginViewsSignal()
		a.PostProgressRefresh()
	})
}

// PostReloadAll 合并高频后台状态变更通知，在后台协程完成 SQLite 读取后再无阻塞投递到 UI 线程
func (a *AppUI) PostReloadAll() {
	select {
	case a.reloadReqCh <- struct{}{}:
	default:
	}
}

func (a *AppUI) backgroundReloadLoop() {
	for range a.reloadReqCh {
		time.Sleep(35 * time.Millisecond)
		// 吞掉窗口期内叠加的重复通知，合并为单次数据库快照读取
		select {
		case <-a.reloadReqCh:
		default:
		}
		a.fetchAndPostSnapshot()
	}
}

func (a *AppUI) fetchAndPostSnapshot() {
	gen := a.reloadGen.Load()
	curPID := a.selectedPlatID.Peek()
	accQ := a.accQuery.Peek()
	accG := a.accGroup.Peek()
	mgrSel := a.mgrPlatFilter.Peek()
	mgrArch := a.mgrArchiveMode.Peek()
	prxQ := a.prxQuery.Peek()
	prxK := a.prxKind.Peek()
	prxS := a.prxSort.Peek()

	allPlats, _ := a.st.ListPlatforms(false)
	grps, _ := a.st.ListGroups(curPID)
	accList, _ := a.st.ListAccounts(store.AccountFilter{
		PlatformID:  curPID,
		Query:       accQ,
		GroupName:   accG,
		ArchiveMode: store.ArchiveFilterActive,
		Limit:       2000,
	})

	mgrPID := ""
	if mgrSel != "" && mgrSel != "全部平台" {
		for _, p := range allPlats {
			if p.Name == mgrSel {
				mgrPID = p.ID
				break
			}
		}
	}
	var mgrList []store.AccountEnv
	if mgrPID == curPID && mgrArch != store.ArchiveFilterArchived {
		mgrList = accList
	} else {
		mgrList, _ = a.st.ListAccounts(store.AccountFilter{
			PlatformID:  mgrPID,
			Query:       accQ,
			GroupName:   accG,
			ArchiveMode: mgrArch,
			Limit:       2000,
		})
	}
	catCounts, _ := a.st.GetAccountCategoryCounts(mgrPID, accG, accQ)

	kindFilter := ""
	switch prxK {
	case "静态 IP":
		kindFilter = store.ProxyKindStatic
	case "动态 IP":
		kindFilter = store.ProxyKindDynamic
	}
	prxList, _ := a.st.ListProxies(store.ProxyFilter{
		Query:    prxQ,
		Kind:     kindFilter,
		SortBy:   prxS.Column,
		SortDesc: prxS.Descending,
		Limit:    2000,
	})

	a.postUI(func() {
		if a.reloadGen.Load() != gen {
			return
		}
		a.applyPlatformsSnapshot(allPlats)
		opts := make([]string, 0, len(grps)+1)
		opts = append(opts, "全部分组")
		opts = append(opts, grps...)
		a.groupOptions.Set(opts)
		a.mgrCatCounts.Set(catCounts)
		a.applyAccountsSnapshot(curPID, accList, mgrList)
		a.applyProxiesSnapshot(prxList)
		a.syncActiveStageSignal()
		a.syncBgLoginViewsSignal()
		a.sessionTick.Update(func(n int) int { return n + 1 })
	})
}

func (a *AppUI) reloadAllOnMain() {
	a.reloadGen.Add(1)
	a.reloadPlatforms()
	a.reloadGroupsAndStats()
	a.reloadAccounts()
	a.reloadProxies()
	a.syncActiveStageSignal()
	a.syncBgLoginViewsSignal()
	a.sessionTick.Update(func(n int) int { return n + 1 })
}

func (a *AppUI) applyPlatformsSnapshot(all []store.Platform) {
	if len(all) == 0 {
		return
	}
	var enabled []store.Platform
	curPID := a.selectedPlatID.Peek()
	foundCur := false
	for _, p := range all {
		if p.Enabled {
			enabled = append(enabled, p)
			if p.ID == curPID {
				foundCur = true
			}
		}
	}
	if len(enabled) == 0 && len(all) > 0 {
		_ = a.st.SetPlatformEnabled(all[0].ID, true)
		all[0].Enabled = true
		enabled = append(enabled, all[0])
	}
	if !foundCur && len(enabled) > 0 {
		a.selectedPlatID.Set(enabled[0].ID)
	}
	a.allPlats.Set(all)
	a.enabledPlats.Set(enabled)

	pOpts := []string{"全部平台"}
	pMap := make(map[string]string, len(all))
	for _, p := range all {
		pOpts = append(pOpts, p.Name)
		pMap[p.Name] = p.ID
	}
	a.mgrPlatMap = pMap
	a.mgrPlatOptions.Set(pOpts)
}

func (a *AppUI) reloadPlatforms() {
	all, err := a.st.ListPlatforms(false)
	if err != nil {
		return
	}
	a.applyPlatformsSnapshot(all)
}

func (a *AppUI) currentPlatform() store.Platform {
	pid := a.selectedPlatID.Get()
	for _, p := range a.enabledPlats.Get() {
		if p.ID == pid {
			return p
		}
	}
	return store.Platform{
		ID:         store.DefaultPlatform,
		Name:       "Muse · Meta",
		ShortName:  "Muse",
		EntryURL:   "https://muse.ai/",
		BadgeColor: "#2563EB",
	}
}

func (a *AppUI) currentPlatformPeek() store.Platform {
	pid := a.selectedPlatID.Peek()
	for _, p := range a.enabledPlats.Peek() {
		if p.ID == pid {
			return p
		}
	}
	return store.Platform{
		ID:         store.DefaultPlatform,
		Name:       "Muse · Meta",
		ShortName:  "Muse",
		EntryURL:   "https://muse.ai/",
		BadgeColor: "#2563EB",
	}
}

func (a *AppUI) switchPlatform(platID string) {
	if a.selectedPlatID.Peek() == platID && a.activeTab.Peek() == 0 {
		return
	}
	a.activeTab.Set(0)
	a.selectedPlatID.Set(platID)
	a.accGroup.Set("全部分组")
	a.accChosen.Clear()
	a.reloadGroupsAndStats()
	a.reloadAccounts()
	a.syncActiveStageSignal()
	a.syncBgLoginViewsSignal()
	a.envMgr.PrewarmPlatformAccounts(platID, a.activeAccID.Peek())
}

func (a *AppUI) reloadGroupsAndStats() {
	grps, _ := a.st.ListGroups(a.selectedPlatID.Peek())
	opts := make([]string, 0, len(grps)+1)
	opts = append(opts, "全部分组")
	opts = append(opts, grps...)
	a.groupOptions.Set(opts)
}

func (a *AppUI) buildAccountRows(list []store.AccountEnv) []AccountRow {
	cfg := a.st.GetGlobalSettings()
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	rows := make([]AccountRow, len(list))
	for i, item := range list {
		sess := a.envMgr.GetSession(item.ID)
		errTxt := ""
		if sess != nil {
			errTxt = sess.ErrText
		}
		fp := env.BuildFingerprintForAccount(item, cfg)
		r := AccountRow{
			Env:             item,
			FpSummary:       fp.HardwareSummaryLabel(),
			FpGeo:           fp.GeoSummaryLabel(),
			Active:          sess != nil && sess.WebView != nil,
			Loading:         sess != nil && sess.Loading,
			Probing:         a.probingAccs[item.ID],
			QuotaRefreshing: a.envMgr.IsQuotaRefreshing(item.ID),
			ErrText:         errTxt,
			LoginProg:       a.envMgr.GetAutoLoginProgress(item.ID),
		}
		rows[i] = r
		a.accCache[item.ID] = r
	}
	return rows
}

func (a *AppUI) getCachedAccount(id int64) (AccountRow, bool) {
	a.probeMu.Lock()
	r, ok := a.accCache[id]
	a.probeMu.Unlock()
	if ok {
		return r, true
	}
	acc, err := a.st.GetAccount(id)
	if err != nil || acc == nil {
		return AccountRow{}, false
	}
	cfg := a.st.GetGlobalSettings()
	sess := a.envMgr.GetSession(id)
	errTxt := ""
	if sess != nil {
		errTxt = sess.ErrText
	}
	fp := env.BuildFingerprintForAccount(*acc, cfg)
	a.probeMu.Lock()
	r = AccountRow{
		Env:             *acc,
		FpSummary:       fp.HardwareSummaryLabel(),
		FpGeo:           fp.GeoSummaryLabel(),
		Active:          sess != nil && sess.WebView != nil,
		Loading:         sess != nil && sess.Loading,
		Probing:         a.probingAccs[id],
		QuotaRefreshing: a.envMgr.IsQuotaRefreshing(id),
		ErrText:         errTxt,
		LoginProg:       a.envMgr.GetAutoLoginProgress(id),
	}
	a.accCache[id] = r
	a.probeMu.Unlock()
	return r, true
}

func (a *AppUI) applyAccountsSnapshot(curPID string, list, mgrList []store.AccountEnv) {
	// 先清理已删除或移出的旧缓存条目，防止长时间批量增删账号累积过期缓存
	a.probeMu.Lock()
	clear(a.accCache)
	a.probeMu.Unlock()

	mgrRows := a.buildAccountRows(mgrList)
	rows := a.buildAccountRows(list)
	curAccID := a.activeAccID.Peek()
	rememberedID := a.lastAccByPlat[curPID]
	foundCur := false
	foundRemembered := false
	for _, r := range rows {
		if r.Env.ID == curAccID {
			foundCur = true
		}
		if r.Env.ID == rememberedID && rememberedID != 0 {
			foundRemembered = true
		}
	}
	a.accountRows.Set(rows)
	a.mgrAccountRows.Set(mgrRows)

	if foundCur {
		return
	}
	if foundRemembered {
		a.activeAccID.Set(rememberedID)
		a.envMgr.PinPlatformActiveAccount(curPID, rememberedID)
		a.envMgr.EnsureWebView(rememberedID)
		return
	}
	if len(rows) > 0 {
		nextID := rows[0].Env.ID
		a.activeAccID.Set(nextID)
		a.lastAccByPlat[curPID] = nextID
		a.envMgr.PinPlatformActiveAccount(curPID, nextID)
		a.envMgr.EnsureWebView(nextID)
	} else {
		a.activeAccID.Set(0)
	}
}

func (a *AppUI) reloadAccounts() {
	curPID := a.selectedPlatID.Peek()
	list, err := a.st.ListAccounts(store.AccountFilter{
		PlatformID:  curPID,
		Query:       a.accQuery.Peek(),
		GroupName:   a.accGroup.Peek(),
		ArchiveMode: store.ArchiveFilterActive,
		Limit:       2000,
	})
	if err != nil {
		return
	}
	a.applyAccountsSnapshot(curPID, list, list)
	a.reloadManagerAccounts()
	a.syncActiveStageSignal()
}

func (a *AppUI) reloadManagerAccounts() {
	pid := ""
	if sel := a.mgrPlatFilter.Peek(); sel != "" && sel != "全部平台" {
		pid = a.mgrPlatMap[sel]
	}
	q := a.accQuery.Peek()
	g := a.accGroup.Peek()
	arch := a.mgrArchiveMode.Peek()
	list, err := a.st.ListAccounts(store.AccountFilter{
		PlatformID:  pid,
		Query:       q,
		GroupName:   g,
		ArchiveMode: arch,
		Limit:       2000,
	})
	if err != nil {
		return
	}
	a.mgrAccountRows.Set(a.buildAccountRows(list))
	if counts, err := a.st.GetAccountCategoryCounts(pid, g, q); err == nil {
		a.mgrCatCounts.Set(counts)
	}
}

func (a *AppUI) applyProxiesSnapshot(list []store.ProxyItem) {
	a.probeMu.Lock()
	rows := make([]ProxyRow, len(list))
	for i, item := range list {
		rows[i] = ProxyRow{
			Item:    item,
			Testing: a.testingProxs[item.ID],
		}
	}
	a.probeMu.Unlock()
	a.proxyRows.Set(rows)
}

func (a *AppUI) reloadProxies() {
	kindFilter := ""
	switch a.prxKind.Peek() {
	case "静态 IP":
		kindFilter = store.ProxyKindStatic
	case "动态 IP":
		kindFilter = store.ProxyKindDynamic
	}
	sort := a.prxSort.Peek()
	list, err := a.st.ListProxies(store.ProxyFilter{
		Query:    a.prxQuery.Peek(),
		Kind:     kindFilter,
		SortBy:   sort.Column,
		SortDesc: sort.Descending,
		Limit:    2000,
	})
	if err != nil {
		return
	}
	a.applyProxiesSnapshot(list)
}

func (a *AppUI) syncActiveStageSignal() {
	curID := a.activeAccID.Peek()
	if curID == 0 {
		a.activeStageSig.Set(stageViewState{})
		return
	}
	plat := a.currentPlatformPeek()
	accName := ""
	if r, ok := a.getCachedAccount(curID); ok {
		accName = r.Env.Name
	}
	sess := a.envMgr.GetSession(curID)
	var st stageViewState
	st.AccID = curID
	st.AccName = accName
	st.PlatShort = plat.ShortName
	if sess == nil || sess.Loading {
		st.Loading = true
	} else if sess.ErrText != "" {
		st.ErrText = sess.ErrText
	} else {
		st.WebView = sess.WebView
	}
	a.activeStageSig.Set(st)
}

func (a *AppUI) syncBgLoginViewsSignal() {
	excludeID := int64(0)
	if a.activeTab.Peek() == TabWorkspace {
		excludeID = a.activeAccID.Peek()
	}
	a.bgViewsSig.Set(a.envMgr.BackgroundAutoLoginWebViews(excludeID))
}

func (a *AppUI) selectAccount(id int64) {
	if id <= 0 {
		return
	}
	if a.activeTab.Peek() != TabWorkspace {
		a.activeTab.Set(TabWorkspace)
	}
	curPID := a.selectedPlatID.Peek()
	a.activeAccID.Set(id)
	a.lastAccByPlat[curPID] = id
	a.envMgr.PinPlatformActiveAccount(curPID, id)
	a.envMgr.EnsureWebView(id)
	a.syncActiveStageSignal()
	a.syncBgLoginViewsSignal()
	if !a.hasOpenModalDialog() {
		if sess := a.envMgr.GetSession(id); sess != nil && sess.WebView != nil {
			sess.WebView.Focus()
		}
	}
}

func (a *AppUI) hasOpenModalDialog() bool {
	return a.dlg.platOpen.Peek() ||
		a.dlg.createOpen.Peek() ||
		a.dlg.editOpen.Peek() ||
		a.dlg.cookieOpen.Peek() ||
		a.dlg.assignOpen.Peek() ||
		a.dlg.importOpen.Peek() ||
		a.dlg.groupOpen.Peek() ||
		a.dlg.delOpen.Peek()
}

func (a *AppUI) View() {
	c := ui.Current()
	a.uiCtxMu.Lock()
	a.uiCtx = c
	a.uiCtxMu.Unlock()

	ui.Watch(a.activeTab.Get, func(_, _ int) {
		a.syncActiveStageSignal()
		a.syncBgLoginViewsSignal()
	})
	szSig := c.Size()
	scSig := c.Scale()
	c.Post(func() {
		if initPaneW := computeRightStageWidthDIP(szSig.Peek().Width, a.sidebarWidth.Peek()); initPaneW > 200 {
			if pct := a.envMgr.SetStageViewport(initPaneW, float64(scSig.Peek())); a.effectiveZoomPct.Peek() != pct {
				a.effectiveZoomPct.Set(pct)
			}
		}
	})
	ui.Watch(a.sidebarWidth.Get, func(rawW, _ float32) {
		if snapped := snapSidebarWidthToPixelGrid(rawW); snapped != rawW {
			a.sidebarWidth.Set(snapped)
		}
	})
	ui.Watch(func() [2]int {
		paneW := int(computeRightStageWidthDIP(szSig.Get().Width, a.sidebarWidth.Get()))
		scPct := int(scSig.Get()*100 + 0.5)
		return [2]int{paneW, scPct}
	}, func(cur, _ [2]int) {
		if cur[0] > 200 {
			pct := a.envMgr.SetStageViewport(float64(cur[0]), float64(cur[1])/100.0)
			a.effectiveZoomPct.Set(pct)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyEqual, func() { a.stepSessionZoom(5) })
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() { a.stepSessionZoom(-5) })
	ui.Shortcut(ui.Cmd, ui.Key0, func() { a.resetSessionZoomAuto() })
	ui.Watch(a.accQuery.Get, func(_, _ string) { a.PostReloadAll() })
	ui.Watch(a.accGroup.Get, func(_, _ string) { a.PostReloadAll() })
	ui.Watch(a.mgrPlatFilter.Get, func(_, _ string) { a.PostReloadAll() })
	ui.Watch(a.mgrArchiveMode.Get, func(_, _ string) { a.PostReloadAll() })
	ui.Watch(a.prxQuery.Get, func(_, _ string) { a.PostReloadAll() })
	ui.Watch(a.prxKind.Get, func(_, _ string) { a.PostReloadAll() })
	ui.Watch(a.prxSort.Get, func(_, _ ui.SortOrder) { a.PostReloadAll() })

	ui.Column().Style(styleRoot, s.Dynamic(func() s.Attr {
		tk := themeTokens(a.darkTheme.Get())
		return s.Background(tk.RailBg)
	})).Children(func() {
		a.renderBackgroundLoginKeeper()
		a.renderTopbar()
		// 左侧平台导轨与顶栏共享一体化外框底色，右侧内容区以内嵌圆角白板承托
		ui.Row().Style(styleWorkspaceRow).Children(func() {
			a.renderPlatformRail()
			ui.Column().Style(styleWorkspaceSheet, s.Dynamic(func() s.Attr {
				tk := themeTokens(a.darkTheme.Get())
				return s.Of(s.Background(tk.ListBg), s.BorderColor(tk.Border))
			})).Children(func() {
				ui.Dynamic(func() {
					switch a.activeTab.Get() {
					case TabAccounts:
						a.renderAccountsManagerStage()
					case TabProxies:
						a.renderProxiesStage()
					case TabSettings:
						a.renderGlobalSettingsStage()
					default:
						ui.Split(a.sidebarWidth, func() {
							a.renderPlatformAccountsColumn()
						}, func() {
							a.renderRightAccountDialogStage()
						}).Reset(312).Style(styleFillSplit)
					}
				})
			})
		})
		a.mountDialogs()
	})
}

// renderBackgroundLoginKeeper 将后台并发自动登录中的 WebView 挂载到 1×1 裁剪保活槽，且严格排除当前右侧前台舞台正在展示的 WebView
func (a *AppUI) renderBackgroundLoginKeeper() {
	ui.Dynamic(func() {
		bgViews := a.bgViewsSig.Get()
		activeWV := a.activeStageSig.Get().WebView
		if len(bgViews) == 0 {
			return
		}
		hasAny := false
		for _, wv := range bgViews {
			if wv != nil && wv != activeWV {
				hasAny = true
				break
			}
		}
		if !hasAny {
			return
		}
		ui.Box().Style(
			s.Position(s.Absolute),
			s.Left(1),
			s.Bottom(1),
			s.Width(1),
			s.Height(1),
			s.Overflow(s.Clip),
			s.Opacity(0.01),
		).Children(func() {
			for _, wv := range bgViews {
				if wv == nil || wv == activeWV {
					continue
				}
				ui.WebView(wv).Style(s.Width(960), s.Height(640), s.NoShrink(true))
			}
		})
	})
}

func (a *AppUI) renderNavChip(label string, isActive func() bool, onClick func()) {
	chipBase := s.Of(
		s.Height(26),
		s.Padding(0, 13),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	)
	ui.Row().Style(s.Dynamic(func() s.Attr {
		dark := a.darkTheme.Get()
		tk := themeTokens(dark)
		if isActive() {
			activeBg := s.Hex("#FFFFFF")
			if dark {
				activeBg = s.Hex("#1E293B")
			}
			return s.Of(
				chipBase,
				s.Background(activeBg),
				s.TextColor(tk.Primary),
				cardRestingShadow,
			)
		}
		return s.Of(
			chipBase,
			s.TextColor(tk.SubText),
			s.Hover(s.Background(tk.RailHover), s.TextColor(s.Palette.Text)),
		)
	})).Label(label).OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.NoWrap(true))
	})
}

func (a *AppUI) renderTopbar() {
	tbInsets := ui.Current().TitleBar()
	ui.Row().DragWindow().Style(styleTopbar, s.Dynamic(func() s.Attr {
		tk := themeTokens(a.darkTheme.Get())
		b := tbInsets.Get()
		rightPad := b.Right + 8
		if rightPad < 14 {
			rightPad = 14
		}
		// 左边距 50px 与下方白色圆角工作区左边缘严格垂直对齐，形成无割裂感的一体式 L 型外壳
		return s.Of(s.Background(tk.RailBg), s.Padding(0, rightPad, 0, 50))
	})).Children(func() {
		// 左侧：统一分段胶囊槽收纳「账号管理」「代理池」，告别裸字漂浮感
		ui.Row().Style(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Padding(2),
			s.Gap(2),
			s.Radius(8),
			s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if a.darkTheme.Get() {
					return s.Background(s.Hex("#172033"))
				}
				return s.Background(s.Hex("#E4EBF5"))
			}),
		).Children(func() {
			a.renderNavChip("账号管理", func() bool {
				return a.activeTab.Get() == TabAccounts
			}, func() {
				if a.activeTab.Peek() == TabAccounts {
					a.activeTab.Set(TabWorkspace)
					return
				}
				a.reloadManagerAccounts()
				a.activeTab.Set(TabAccounts)
			})
			a.renderNavChip("代理池", func() bool {
				return a.activeTab.Get() == TabProxies
			}, func() {
				if a.activeTab.Peek() == TabProxies {
					a.activeTab.Set(TabWorkspace)
					return
				}
				a.activeTab.Set(TabProxies)
			})
		})

		ui.Spacer()

		// 右侧：有新版本时醒目展示可点击升级胶囊 + 统一轻幽灵操作按钮
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.NoShrink(true)).Children(func() {
			ui.Show(func() bool { return a.updStatus.Get().HasUpdate }, func() {
				ui.Row().Style(
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Height(25),
					s.Padding(0, 10),
					s.Gap(5),
					s.Radius(99),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						tk := themeTokens(a.darkTheme.Get())
						return s.Of(
							s.Background(tk.WarnBg),
							s.TextColor(tk.WarnTxt),
						)
					}),
				).Label("顶栏新版本提醒").Tooltip("检测到 GitHub 新版本，点击前往设置一键下载覆盖更新").OnClick(func() {
					a.syncSettingsFormFromStore()
					a.activeTab.Set(TabSettings)
				}).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Hex("#EF4444")), s.NoShrink(true))
					ui.Text(func() string {
						v := a.updStatus.Get().LatestVersion
						if v != "" {
							return "发现新版 v" + v
						}
						return "发现新版本"
					}).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.NoWrap(true))
				})
			})
			ui.Row().Style(
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Height(28),
				s.Padding(0, 10),
				s.Gap(5),
				s.Radius(7),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					tk := themeTokens(a.darkTheme.Get())
					return s.Of(
						s.TextColor(tk.SubText),
						s.Hover(s.Background(tk.RailHover), s.TextColor(s.Palette.Text)),
					)
				}),
			).Label("自动分配代理 IP").Tooltip("自动分配代理池 IP").OnClick(func() {
				a.openAutoAssignDialog()
			}).Children(func() {
				ui.Icon(IconShuffle).Style(s.Width(13), s.Height(13), s.NoShrink(true))
				ui.Text("分配 IP").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.NoWrap(true))
			})

			ui.Column().Style(
				s.Width(28),
				s.Height(28),
				s.Radius(7),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					tk := themeTokens(a.darkTheme.Get())
					return s.Of(
						s.TextColor(tk.SubText),
						s.Hover(s.Background(tk.RailHover), s.TextColor(s.Palette.Text)),
					)
				}),
			).Label("切换明暗主题").Tooltip("切换浅色 / 深色界面").OnClick(func() {
				nextDark := !a.darkTheme.Peek()
				cfg := a.st.GetGlobalSettings()
				if nextDark {
					cfg.Theme = "dark"
				} else {
					cfg.Theme = "light"
				}
				a.darkTheme.Set(nextDark)
				if a.mainWin != nil {
					applyThemeSource(cfg.Theme)
					a.syncWindowButtonsTheme(nextDark)
				}
				go func(c store.GlobalSettings, d bool) {
					a.syncWindowFrame(d)
					_ = a.st.SaveGlobalSettings(c)
				}(cfg, nextDark)
			}).Children(func() {
				ui.Show(a.darkTheme, func() {
					ui.Icon(IconSun).Style(styleIcon14)
				}, func() {
					ui.Icon(IconMoon).Style(styleIcon14)
				})
			})
		})
	})
}

func (a *AppUI) renderPlatformRail() {
	ui.Column().Style(stylePlatformRail, s.Dynamic(func() s.Attr {
		tk := themeTokens(a.darkTheme.Get())
		return s.Background(tk.RailBg)
	})).Children(func() {
		ui.ScrollView().Style(styleRailScroll).Label("平台列表").Children(func() {
			ui.Column().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.ForStore(a.enabledPlats, func(p store.Platform) string { return p.ID }, func(ps *ui.Store[store.Platform]) {
					platID := ps.Peek().ID
					ui.Row().Style(
						s.Width(38),
						s.Height(38),
						s.Radius(11),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Position(s.Relative),
						s.Dynamic(func() s.Attr {
							tk := themeTokens(a.darkTheme.Get())
							isCur := platID == a.selectedPlatID.Get() && a.activeTab.Get() == TabWorkspace
							wrapBg := s.Transparent
							if isCur {
								wrapBg = tk.RailActiveBg
							}
							return s.Of(s.Background(wrapBg), s.Hover(s.Background(tk.RailHover)))
						}),
					).Label(ps.Peek().Name).Tooltip(func() string {
						p := ps.Get()
						if p.AccountCount > 0 {
							return fmt.Sprintf("%s（在线 %d / 共 %d）", p.Name, p.AuthedCount, p.AccountCount)
						}
						return p.Name
					}).OnClick(func() {
						a.switchPlatform(platID)
					}).Children(func() {
						ui.Show(func() bool {
							return platID == a.selectedPlatID.Get() && a.activeTab.Get() == TabWorkspace
						}, func() {
							ui.Box().Style(
								s.Position(s.Absolute),
								s.Left(-5),
								s.Top(10),
								s.Width(3),
								s.Height(18),
								s.Radius(2),
								s.Dynamic(func() s.Attr {
									return s.Background(themeTokens(a.darkTheme.Get()).Primary)
								}),
							)
						})
						ui.Column().Style(
							s.Width(30),
							s.Height(30),
							s.Radius(9),
							s.Align(s.Center),
							s.Justify(s.Center),
							cardRestingShadow,
							s.Dynamic(func() s.Attr {
								return s.Background(s.Hex(ps.Get().BadgeColor))
							}),
						).Children(func() {
							ui.Text(func() string {
								return singleAvatarLetter(ps.Get().ShortName)
							}).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(s.RGB(255, 255, 255)), s.NoWrap(true))
						})
					})
				})
			})
		})

		ui.Column().Style(styleRailGhostBtn, s.Dynamic(func() s.Attr {
			tk := themeTokens(a.darkTheme.Get())
			return s.Hover(s.Background(tk.RailHover), s.TextColor(s.Palette.Text))
		})).Label("添加或启用平台").Tooltip("添加或启用平台").OnClick(func() {
			a.openAddPlatformDialog()
		}).Children(func() {
			ui.Icon(IconPlus).Style(styleIcon16)
		})

		ui.Column().Style(styleRailGhostBtn, s.Position(s.Relative), s.Dynamic(func() s.Attr {
			tk := themeTokens(a.darkTheme.Get())
			if a.activeTab.Get() == TabSettings {
				return s.Of(s.Background(tk.RailActiveBg), s.TextColor(tk.Primary))
			}
			return s.Hover(s.Background(tk.RailHover), s.TextColor(s.Palette.Text))
		})).Label("设置").Tooltip(func() string {
			us := a.updStatus.Get()
			if us.HasUpdate && us.LatestVersion != "" {
				return fmt.Sprintf("设置（发现新版本 v%s，点击一键更新）", us.LatestVersion)
			}
			return "设置"
		}).OnClick(func() {
			if a.activeTab.Peek() == TabSettings {
				a.activeTab.Set(TabWorkspace)
				return
			}
			a.syncSettingsFormFromStore()
			a.activeTab.Set(TabSettings)
		}).Children(func() {
			ui.Icon(IconGear).Style(styleIcon16)
			// 前台「设置」按钮右上角红点新版本角标提示
			ui.Show(func() bool { return a.updStatus.Get().HasUpdate }, func() {
				ui.Box().Label("设置新版本红点").Style(
					s.Position(s.Absolute),
					s.Top(4),
					s.Right(4),
					s.Width(8.5),
					s.Height(8.5),
					s.Radius(4.5),
					s.Background(s.Hex("#EF4444")),
					s.BorderWidth(1.5),
					s.Dynamic(func() s.Attr {
						return s.BorderColor(themeTokens(a.darkTheme.Get()).RailBg)
					}),
				)
			})
		})
	})
}

func (a *AppUI) renderPlatformAccountsColumn() {
	ui.Column().Style(styleLeftPane, s.Dynamic(func() s.Attr {
		tk := themeTokens(a.darkTheme.Get())
		return s.Of(s.Background(tk.ListBg), s.BorderColor(tk.Border))
	})).Children(func() {
		ui.Column().Style(styleLeftHeader, s.Dynamic(func() s.Attr {
			tk := themeTokens(a.darkTheme.Get())
			return s.Of(s.Background(tk.ListBg), s.BorderColor(tk.BorderSubtle))
		})).Children(func() {
			// 第一行：清爽平台标题 + 数量胶囊 + 新增按钮
			ui.Dynamic(func() {
				plat := a.currentPlatform()
				tk := themeTokens(a.darkTheme.Get())
				cnt := len(a.accountRows.Get())
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text(plat.Name).Style(s.FontSize(14), s.FontWeight(s.Bold), s.SingleLine(true))
					if cnt > 0 {
						renderSoftPill(fmt.Sprintf("%d", cnt), "", tk.ChipBg, tk.ChipTxt)
					}
					ui.Spacer()
					ui.PrimaryButton("").Style(styleCompactBtn).Label("新增账号").Tooltip("在当前平台下新增账号").OnClick(func() {
						a.openCreateAccountDialog()
					}).Children(func() {
						ui.Icon(IconPlus).Style(styleIcon14)
						ui.Text("新增").Style(styleNoWrap)
					})
				})
			})

			// 第二行：搜索框与「多选」同行紧凑排布
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.SearchField(a.accQuery).Placeholder("搜索账号 / 出口 IP…").Label("搜索当前平台账号").Style(s.Grow(1), s.MinWidth(0))
				ui.Button(func() string {
					if a.batchMode.Get() {
						return "完成"
					}
					return "多选"
				}).Style(styleCompactBtn).OnClick(func() {
					next := !a.batchMode.Peek()
					a.batchMode.Set(next)
					if !next {
						a.accChosen.Clear()
					}
				})
			})

			ui.Dynamic(func() {
				if len(a.groupOptions.Get()) <= 2 {
					return
				}
				ui.Select(a.accGroup, a.groupOptions).Label("分组筛选").Style(s.AlignSelf(s.Stretch))
			})

			ui.Show(a.batchMode, func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(4), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Button("全选").Style(styleCompactBtn).OnClick(func() {
						for _, r := range a.accountRows.Peek() {
							a.accChosen.Add(r.Env.ID)
						}
					})
					ui.Button("登录").Style(styleCompactBtn).Disabled(func() bool { return a.accChosen.Len() == 0 }).OnClick(func() {
						ids := a.selectedAccountIDs()
						if len(ids) > 0 {
							a.envMgr.StartAutoLogin(ids, ids[0])
							a.toast(fmt.Sprintf("已启动 %d 个账号自动登录（带密码优先，失败接码兜底）", len(ids)))
						}
					})
					ui.Button("测额").Style(styleCompactBtn).Disabled(func() bool { return a.accChosen.Len() == 0 }).OnClick(func() {
						a.batchRefreshQuotaForRows(a.selectedAccountIDs())
					})
					ui.Button("归档").Style(styleCompactBtn).Disabled(func() bool { return a.accChosen.Len() == 0 }).OnClick(func() {
						a.archiveAccounts(a.selectedAccountIDs())
					})
					ui.Button("删").Style(styleCompactBtn).Disabled(func() bool { return a.accChosen.Len() == 0 }).OnClick(func() {
						a.confirmDeleteAccounts(a.selectedAccountIDs())
					})
				})
			})
		})

		// 紧凑精致账号卡片列表：采用 Keyed ForStore 持久保留每个账号卡片与按钮节点，登录进度高频刷新时绝不销毁正在按下的节点，点击 100% 即时切换会话
		cardBaseStyle := s.Of(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Padding(7, 9),
			s.Gap(9),
			s.Radius(10),
			s.AlignSelf(s.Stretch),
			s.Cursor(s.CursorPointer),
			s.Position(s.Relative),
			s.Overflow(s.Clip),
		)
		opBtnBase := s.Of(
			s.Width(26),
			s.Height(26),
			s.Radius(7),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.TextColor(s.Palette.TextMuted),
		)
		ui.ScrollView().Style(styleLeftScroll).Label("当前平台账号列表").Children(func() {
			ui.Column().Style(styleLeftListBody).Children(func() {
				ui.Show(func() bool { return len(a.accountRows.Get()) == 0 }, func() {
					ui.Dynamic(func() {
						plat := a.currentPlatform()
						ui.Column().Style(s.Padding(36, 12), s.Align(s.Center), s.Gap(10), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text(fmt.Sprintf("暂无 %s 账号", plat.ShortName)).Style(styleMuted12)
							ui.PrimaryButton(fmt.Sprintf("+ 新增 %s 账号", plat.ShortName)).OnClick(func() {
								a.openCreateAccountDialog()
							})
						})
					})
				})

				ui.ForStore(a.accountRows, func(r AccountRow) int64 { return r.Env.ID }, func(rs *ui.Store[AccountRow]) {
					accID := rs.Peek().Env.ID

					card := ui.Row().Label(fmt.Sprintf("账号卡片-%d", accID)).Style(
						cardBaseStyle,
						s.Dynamic(func() s.Attr {
							tk := themeTokens(a.darkTheme.Get())
							acc := rs.Get().Env
							isSelected := accID == a.activeAccID.Get()
							cardBg := s.Transparent
							cardHover := tk.CardHoverBg
							if acc.IsQuotaDepleted() {
								cardBg = tk.CardDepletedBg
							} else if acc.QuotaState == store.QuotaStateLow || acc.QuotaUsedPct >= 80 {
								cardBg = tk.CardLowBg
							}
							if isSelected {
								cardBg = tk.CardActiveBg
								cardHover = tk.CardActiveBg
							}
							return s.Of(s.Background(cardBg), s.Hover(s.Background(cardHover)))
						}),
					).Tooltip(func() string {
						return formatAccountRowTooltip(rs.Get())
					}).OnClick(func() {
						if a.batchMode.Peek() {
							if a.accChosen.PeekHas(accID) {
								a.accChosen.Delete(accID)
							} else {
								a.accChosen.Add(accID)
							}
							return
						}
						a.selectAccount(accID)
					}).Children(func() {
						ui.Show(a.batchMode, func() {
							ui.Text(func() string {
								if a.accChosen.Has(accID) {
									return "☑"
								}
								return "☐"
							}).Style(s.Dynamic(func() s.Attr {
								if a.accChosen.Has(accID) {
									return styleAccent12
								}
								return styleMuted12
							}))
						})

						// 左侧展示区（头像 + 账号名 + 进度/额度第二行），仅数据变更时重绘内部文本，外层卡片节点恒定不重建
						ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Dynamic(func() {
								dark := a.darkTheme.Get()
								tk := themeTokens(dark)
								r := rs.Get()
								acc := r.Env
								isAuthed := acc.AuthState == store.AuthAuthenticated
								isSelected := accID == a.activeAccID.Get()
								plat := a.currentPlatform()
								warnShared := a.st.GetGlobalSettings().SharedIPWarning

								avBg, avFg := tk.AvatarPendingBg, tk.AvatarPendingTxt
								if isAuthed {
									avBg, avFg = softBrandTint(plat.BadgeColor, dark)
								}
								dotBorder := tk.ListBg
								if isSelected {
									dotBorder = tk.CardActiveBg
								}

								ui.Column().Style(
									s.Width(30),
									s.Height(30),
									s.Radius(8),
									s.NoShrink(true),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Position(s.Relative),
									s.Background(avBg),
								).Children(func() {
									ui.Text(singleAvatarLetter(acc.Name)).Style(
										s.FontSize(12.5),
										s.FontWeight(s.Bold),
										s.TextColor(avFg),
										s.NoWrap(true),
									)
									dotCol := s.Hex("#CBD5E1")
									if isAuthed {
										if acc.IsQuotaDepleted() {
											dotCol = s.Hex("#EF4444")
										} else if acc.QuotaState == store.QuotaStateLow || acc.QuotaUsedPct >= 80 {
											dotCol = s.Hex("#F59E0B")
										} else {
											dotCol = s.Hex("#10B981")
										}
									}
									ui.Box().Style(
										s.Position(s.Absolute),
										s.Right(-1),
										s.Bottom(-1),
										s.Width(8.5),
										s.Height(8.5),
										s.Radius(4.5),
										s.Background(dotCol),
										s.BorderWidth(1.5),
										s.BorderColor(dotBorder),
									)
								})

								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
									ui.Text(acc.Name).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.SingleLine(true))
									renderCardSecondRow(r, warnShared, tk)
								})
							})
						})

						// 右侧快捷操作区：「归档」与「删除」按键持久存活，登录期间点击同样零丢失
						ui.Show(func() bool { return !a.batchMode.Get() }, func() {
							ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
								ui.Column().Style(
									opBtnBase,
									s.Dynamic(func() s.Attr {
										tk := themeTokens(a.darkTheme.Get())
										return s.Hover(s.Background(tk.PrimarySoftBg), s.TextColor(tk.Primary))
									}),
								).Label(fmt.Sprintf("归档-%d", accID)).Tooltip("归档隐藏会话（不退出登录，在账号管理可无损还原）").OnClick(func() {
									a.archiveAccounts([]int64{accID})
								}).Children(func() {
									ui.Icon(IconArchive).Style(styleIcon14)
								})

								ui.Column().Style(
									opBtnBase,
									s.Dynamic(func() s.Attr {
										tk := themeTokens(a.darkTheme.Get())
										return s.Hover(s.Background(tk.DangerBg), s.TextColor(tk.DangerTxt))
									}),
								).Label(fmt.Sprintf("删除-%d", accID)).Tooltip("删除账号及本地隔离环境").OnClick(func() {
									a.confirmDeleteAccounts([]int64{accID})
								}).Children(func() {
									ui.Icon(IconTrash).Style(styleIcon14)
								})
							})
						})
					})

					card.ContextMenu(func(m *ui.Menu) {
						targetAcc := rs.Peek().Env
						if targetAcc.AuthState == store.AuthAuthenticated {
							m.Item("刷新额度").OnClick(func() {
								a.refreshSingleAccountQuota(targetAcc.ID, true)
							})
						} else if targetAcc.LoginEmail != "" {
							m.Item("自动登录").OnClick(func() {
								a.envMgr.StartAutoLogin([]int64{targetAcc.ID}, targetAcc.ID)
							})
						}
						m.Item("更换 IP").OnClick(func() { a.rotateOrRebindIP(targetAcc) })
						m.Item("编辑账号").OnClick(func() { a.openEditAccountDialog(targetAcc) })
						m.Separator()
						m.Item("归档账号").OnClick(func() {
							a.archiveAccounts([]int64{targetAcc.ID})
						})
						m.Item("删除账号").OnClick(func() {
							a.confirmDeleteAccounts([]int64{targetAcc.ID})
						})
					})
				})
			})
		})

		// 底部状态与高频快捷动作栏（持久按钮节点，杜绝登录刷新时吞点击）
		ui.Row().Style(styleLeftFooter, s.Dynamic(func() s.Attr {
			tk := themeTokens(a.darkTheme.Get())
			return s.Of(s.Background(tk.ListBg), s.BorderColor(tk.BorderSubtle))
		})).Children(func() {
			ui.Text(func() string {
				rows := a.accountRows.Get()
				authed := 0
				depleted := 0
				for _, r := range rows {
					if r.Env.AuthState == store.AuthAuthenticated {
						authed++
					}
					if r.Env.IsQuotaDepleted() {
						depleted++
					}
				}
				if depleted > 0 {
					return fmt.Sprintf("在线 %d/%d · 用尽 %d", authed, len(rows), depleted)
				}
				return fmt.Sprintf("在线 %d / %d", authed, len(rows))
			}).Style(styleMuted11, s.Grow(1), s.Basis(0), s.MinWidth(0))

			ui.Show(func() bool {
				for _, r := range a.accountRows.Get() {
					if r.Env.AuthState == store.AuthAuthenticated && r.Env.IsQuotaDepleted() {
						return true
					}
				}
				return false
			}, func() {
				ui.Button(func() string {
					cnt := 0
					for _, r := range a.accountRows.Get() {
						if r.Env.AuthState == store.AuthAuthenticated && r.Env.IsQuotaDepleted() {
							cnt++
						}
					}
					return fmt.Sprintf("归档用尽(%d)", cnt)
				}).Style(styleCompactBtn).Tooltip("一键归档当前平台所有额度已用尽的账号").OnClick(func() {
					var depIDs []int64
					for _, r := range a.accountRows.Peek() {
						if r.Env.AuthState == store.AuthAuthenticated && r.Env.IsQuotaDepleted() {
							depIDs = append(depIDs, r.Env.ID)
						}
					}
					if len(depIDs) > 0 {
						a.archiveAccounts(depIDs)
					}
				})
			}, func() {
				ui.Show(func() bool {
					for _, r := range a.accountRows.Get() {
						if r.Env.AuthState != store.AuthAuthenticated && r.Env.LoginEmail != "" && !r.LoginProg.Active {
							return true
						}
					}
					return false
				}, func() {
					ui.PrimaryButton(func() string {
						cnt := 0
						for _, r := range a.accountRows.Get() {
							if r.Env.AuthState != store.AuthAuthenticated && r.Env.LoginEmail != "" && !r.LoginProg.Active {
								cnt++
							}
						}
						return fmt.Sprintf("登录(%d)", cnt)
					}).Style(styleCompactBtn).Tooltip("并发自动登录未登录账号（带密码优先密码登录，失败自动接码兜底）").OnClick(func() {
						var ids []int64
						for _, r := range a.accountRows.Peek() {
							if r.Env.AuthState != store.AuthAuthenticated && r.Env.LoginEmail != "" && !r.LoginProg.Active {
								ids = append(ids, r.Env.ID)
							}
						}
						if len(ids) > 0 {
							a.envMgr.StartAutoLogin(ids, a.activeAccID.Peek())
							a.toast(fmt.Sprintf("已并发启动 %d 个账号自动登录", len(ids)))
						}
					})
				})
			})

			ui.Show(func() bool {
				for _, r := range a.accountRows.Get() {
					if r.Env.AuthState == store.AuthAuthenticated {
						return true
					}
				}
				return false
			}, func() {
				ui.Button("测额度").Style(styleCompactBtn).Tooltip("并发刷新已登录账号的使用额度").OnClick(func() {
					var authIDs []int64
					for _, r := range a.accountRows.Peek() {
						if r.Env.AuthState == store.AuthAuthenticated {
							authIDs = append(authIDs, r.Env.ID)
						}
					}
					a.batchRefreshQuotaForRows(authIDs)
				})
			})

			ui.Button("测IP").Style(styleCompactBtn).Tooltip("并发检测当前列表出口 IP").OnClick(func() {
				a.batchProbeAccounts()
			})
		})
	})
}

func (a *AppUI) renderRightAccountDialogStage() {
	ui.Column().Style(styleRightPane, s.Dynamic(func() s.Attr {
		return s.Background(themeTokens(a.darkTheme.Get()).AppBg)
	})).Children(func() {
		// 1. 轻量化现代对话顶栏（去繁琐方框，保留清晰身份、柔和额度胶囊与可点代理标签）
		ui.Dynamic(func() {
			_ = a.sessionTick.Get()
			curID := a.activeAccID.Get()
			if curID == 0 {
				return
			}
			row, ok := a.getCachedAccount(curID)
			if !ok {
				return
			}
			tk := themeTokens(a.darkTheme.Get())
			acc := row.Env
			isProbing := row.Probing
			isAuthed := acc.AuthState == store.AuthAuthenticated
			prog := row.LoginProg

			ui.Row().Label("右侧对话顶栏").Style(styleChatTopbar, s.Background(tk.TopbarBg), s.BorderColor(tk.Border)).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					ui.Column().Style(styleGhostIcon28).Label("后退").Tooltip("返回上一页").OnClick(func() {
						a.envMgr.GoBack(acc.ID)
					}).Children(func() {
						ui.Icon(IconBack).Style(styleIcon14)
					})
					ui.Column().Style(styleGhostIcon28).Label("刷新").Tooltip("刷新页面").OnClick(func() {
						if sess := a.envMgr.GetSession(acc.ID); sess != nil && sess.WebView != nil {
							a.envMgr.ReloadPage(acc.ID)
						} else {
							a.envMgr.EnsureWebView(acc.ID)
						}
					}).Children(func() {
						ui.Icon(IconRefresh).Style(styleIcon14)
					})
				})

				ui.Text(acc.Name).Tooltip(acc.Name).Style(styleBold, s.MaxWidth(215))

				if prog.Active {
					renderSoftPill(prog.Text, prog.Text, tk.PrimarySoftBg, tk.Primary)
				} else if !isAuthed {
					if prog.IsErr {
						renderSoftPill(prog.Text, prog.Text, tk.DangerBg, tk.DangerTxt)
					} else {
						renderSoftPill("待登录", "点击右侧自动登录完成验证", tk.ChipBg, tk.ChipTxt)
					}
				} else {
					a.renderTopbarQuotaPill(row, tk)
				}

				// 轻量代理状态胶囊（点击直接测出口 IP 并同步时区/地理指纹，省掉多余独立测IP按钮）
				ipText := formatCleanCardIP(row)
				ipTip := "代理：" + formatFullProxyTooltip(row)
				if row.FpSummary != "" {
					ipTip += "\n硬件：" + row.FpSummary
				}
				if row.FpGeo != "" {
					ipTip += "\n定位：" + row.FpGeo
				}
				ipTip += "\n点击：重新检测出口 IP 与时区定位"
				ui.Row().Style(
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Gap(5),
					s.Padding(3, 10),
					s.Radius(99),
					s.Background(tk.ChipBg),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
				).Tooltip(ipTip).OnClick(func() {
					if !isProbing {
						a.probeSingleAccount(acc)
					}
				}).Children(func() {
					dotCol := s.Hex("#94A3B8")
					if acc.ExitIP != "" {
						dotCol = s.Hex("#10B981")
					} else if acc.ProxyID > 0 {
						dotCol = tk.Primary
					}
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
					ui.Text(ipText).Style(s.FontSize(11.5), s.TextColor(tk.ChipTxt), s.NoWrap(true))
				})

				ui.Spacer()

				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					if !isAuthed && acc.LoginEmail != "" && !prog.Active {
						ui.PrimaryButton("自动登录").Style(styleCompactBtn).Tooltip("优先使用密码自动登录，无密码或失败时自动邮箱接码验证").OnClick(func() {
							a.envMgr.StartAutoLogin([]int64{acc.ID}, acc.ID)
						})
					}
					if isAuthed && acc.IsQuotaDepleted() {
						ui.PrimaryButton("归档").Style(styleCompactBtn).Tooltip("该账号额度已用尽，点击归档并切换到下一个可用账号").OnClick(func() {
							a.archiveAccounts([]int64{acc.ID})
						})
					}
					ui.Button("换 IP").Style(styleCompactBtn).Tooltip("更换新代理节点或旋转动态会话").OnClick(func() {
						a.rotateOrRebindIP(acc)
					})
					targetAcc := acc
					ui.MenuButton("更多", func(m *ui.Menu) {
						if targetAcc.AuthState == store.AuthAuthenticated {
							m.Item("刷新额度").OnClick(func() {
								a.refreshSingleAccountQuota(targetAcc.ID, true)
							})
						} else if targetAcc.LoginEmail != "" {
							m.Item("自动登录").OnClick(func() {
								a.envMgr.StartAutoLogin([]int64{targetAcc.ID}, targetAcc.ID)
							})
						}
						m.Item("Cookie 管理").OnClick(func() {
							a.openCookieDialog(targetAcc)
						})
						m.Item("编辑账号").OnClick(func() {
							a.openEditAccountDialog(targetAcc)
						})
						m.Separator()
						m.Item("归档账号").OnClick(func() {
							a.archiveAccounts([]int64{targetAcc.ID})
						})
						m.Item("退出登录").OnClick(func() {
							go func(id int64, name string) {
								if err := a.envMgr.ClearAccountSiteData(id); err != nil {
									a.toast("清理失败: " + err.Error())
									return
								}
								a.toast(fmt.Sprintf("已清空 [%s] 登录态", name))
							}(targetAcc.ID, targetAcc.Name)
						})
						m.Item("删除账号").OnClick(func() {
							a.confirmDeleteAccounts([]int64{targetAcc.ID})
						})
					}).Style(styleCompactBtn)
				})
			})
		})

		// 2. 下方 WebView 容器独立响应式区域（仅当激活 WebView 指针或加载态真正变化时才切换合成层，实现毫秒级无感切号）
		ui.Dynamic(func() {
			st := a.activeStageSig.Get()
			if st.AccID == 0 {
				plat := a.currentPlatform()
				ui.Column().Style(styleCenterStage).Children(func() {
					badgeBox := s.Of(s.Width(52), s.Height(52), s.Radius(14), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Hex(plat.BadgeColor)))
					ui.Column().Style(badgeBox).Children(func() {
						ui.Text(firstTokenLetters(plat.ShortName)).Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(s.RGB(255, 255, 255)))
					})
					ui.Text(plat.Name).Style(s.FontSize(16), s.FontWeight(s.Bold))
					ui.PrimaryButton(fmt.Sprintf("+ 新增 %s 账号", plat.ShortName)).OnClick(func() {
						a.openCreateAccountDialog()
					})
				})
				return
			}
			switch {
			case st.Loading:
				a.envMgr.EnsureWebView(st.AccID)
				ui.Column().Style(styleCenterStage).Children(func() {
					ui.Spinner().Label("加载中")
					ui.Text(fmt.Sprintf("正在加载 [%s · %s] 独立隔离对话环境…", st.PlatShort, st.AccName)).Style(styleSubText)
				})
			case st.ErrText != "":
				ui.Column().Style(styleCenterStage).Children(func() {
					ui.Text("加载异常：" + st.ErrText).Style(styleDanger12)
					ui.PrimaryButton("重新加载").OnClick(func() {
						a.envMgr.CloseAccount(st.AccID)
						a.envMgr.EnsureWebView(st.AccID)
						a.syncActiveStageSignal()
					})
				})
			case st.WebView != nil:
				// 精确对齐物理整数像素边界，令 DirectComposition 合成矩阵恒为 1:1 单位矩阵，彻底消除 1px 亚像素双线性重采样发虚与 ClearType 丢失
				ui.WebView(st.WebView).Label("会话网页视图").Style(s.Dynamic(func() s.Attr {
					uc := ui.Current()
					sz := uc.Size().Get()
					sc := uc.Scale().Get()
					if sc <= 0 {
						sc = 1
					}
					leftDIP := float32(52) + a.sidebarWidth.Get()
					const topDIP = float32(80)
					leftPx := float32(math.Floor(float64(leftDIP*sc) + 0.5))
					topPx := float32(math.Floor(float64(topDIP*sc) + 0.5))
					rightPx := float32(math.Floor(float64(sz.Width*sc) + 0.5))
					bottomPx := float32(math.Floor(float64(sz.Height*sc) + 0.5))
					exactW := rightPx/sc - leftPx/sc
					exactH := bottomPx/sc - topPx/sc
					if exactW > 10 && exactH > 10 {
						return s.Of(s.Width(exactW), s.Height(exactH), s.NoShrink(true))
					}
					return s.Of(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill))
				}))
			}
		})
	})
}

func (a *AppUI) renderProxiesStage() {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(styleToolbar).Children(func() {
		ui.SearchField(a.prxQuery).Placeholder("搜索代理 IP、备注、出口地区…").Label("搜索代理").Style(s.Width(250))
		ui.Select(a.prxKind, []string{"全部类型", "静态 IP", "动态 IP"}).Label("类型筛选").Style(s.Width(126))

		ui.Show(func() bool { return a.prxChosen.Len() > 0 }, func() {
			ui.Button(func() string { return fmt.Sprintf("删除选中 (%d)", a.prxChosen.Len()) }).OnClick(func() {
				a.deleteSelectedProxies()
			})
		})

		ui.Spacer()

		ui.Button("").Label("批量测速").OnClick(func() {
			a.batchTestProxies()
		}).Children(func() {
			ui.Icon(IconRefresh).Style(styleIcon14)
			ui.Text("批量测速验活").Style(styleNoWrap)
		})

		ui.Button("清理失效").OnClick(func() {
			n, err := a.st.DeleteFailedProxies()
			if err != nil {
				a.toast("清理失败: " + err.Error())
				return
			}
			a.prxChosen.Clear()
			a.reloadAllOnMain()
			a.toast(fmt.Sprintf("已清理 %d 条失效代理", n))
		})

		ui.PrimaryButton("").Label("导入代理").OnClick(func() {
			a.openImportProxyDialog()
		}).Children(func() {
			ui.Icon(IconPlus).Style(styleIcon14)
			ui.Text("导入静态 / 动态 IP").Style(styleNoWrap)
		})
	})

	cols := []ui.TableColumn{
		{ID: "kind", Title: "类型", Width: 88, Sortable: true},
		{ID: "host", Title: "代理地址 / 动态网关模板", Width: 0, MinWidth: 250, Sortable: true},
		{ID: "remark", Title: "备注", Width: 140},
		{ID: "latency", Title: "连通状态 & 出口 IP", Width: 230, Sortable: true},
		{ID: "assigned", Title: "绑定账号数", Width: 100, Align: s.Center, Sortable: true},
		{ID: "ops", Title: "操作", Width: 136, Fixed: true},
	}

	ui.Column().Style(styleMainStage).Children(func() {
		ui.Dynamic(func() {
			tk := themeTokens(a.darkTheme.Get())
			tb := ui.Table(
				a.proxyRows,
				func(r ProxyRow) int64 { return r.Item.ID },
				cols,
				func(r ProxyRow, col int) {
					p := r.Item
					switch col {
					case 0:
						if p.Kind == store.ProxyKindDynamic {
							renderSoftPill("动态 IP", "", tk.SuccessBg, tk.SuccessTxt)
						} else {
							renderSoftPill("静态 IP", "", tk.PrimarySoftBg, tk.Primary)
						}
					case 1:
						ui.Text(proxy.MaskProxyDisplay(p)).Style(styleNoWrap)
					case 2:
						if p.Remark == "" {
							ui.Text("—").Style(styleMuted12)
						} else {
							ui.Text(p.Remark).Style(styleNoWrap)
						}
					case 3:
						switch {
						case r.Testing:
							ui.Text("测速中…").Style(styleAccent12)
						case p.Status == "ok":
							loc := p.Region
							if loc != "" {
								loc = " [" + loc + "]"
							}
							ui.Text(fmt.Sprintf("%s%s · %dms", p.ExitIP, loc, p.LatencyMs)).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(tk.SuccessTxt), s.NoWrap(true))
						case p.Status == "fail":
							ui.Text("连接超时 / 不可用").Style(s.FontSize(12), s.TextColor(tk.DangerTxt), s.NoWrap(true))
						default:
							ui.Text("未检测").Style(styleMuted12)
						}
					case 4:
						ui.Text(fmt.Sprintf("%d 个账号", p.AssignedCount)).Style(styleNoWrap)
					case 5:
						pid := p.ID
						ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Button("测速").Style(styleTableOpBtn).Disabled(r.Testing).OnClick(func() {
								a.testSingleProxy(p)
							})
							ui.Button("删").Style(styleTableOpBtn).OnClick(func() {
								_ = a.st.DeleteProxies([]int64{pid})
								a.prxChosen.Delete(pid)
								a.reloadAllOnMain()
								a.toast("已删除该代理节点")
							})
						})
					}
				},
			).RowHeight(40).Sort(a.prxSort).Select(a.prxSelected).SelectMany(a.prxChosen).
				RowLabel(func(r ProxyRow) string { return r.Item.Host }).
				Label("代理池列表").Style(styleTableCard)
			tb.Rows.SelectionColor(tk.CardActiveBg)
		})

		ui.Row().Style(styleFooterBar).Children(func() {
			ui.Text("支持静态住宅 IP 一对一独享分配，以及动态住宅网关（{session} / {account}）为每个账号自动派生独立粘性出口 IP").Style(styleSubText)
			ui.Spacer()
			ui.Text(func() string {
				return fmt.Sprintf("代理池共 %d 条节点", len(a.proxyRows.Get()))
			}).Style(styleSubText)
		})
	})
	})
}

func singleAvatarLetter(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "M"
	}
	r := []rune(raw)
	return strings.ToUpper(string(r[:1]))
}

func firstTokenLetters(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "AI"
	}
	r := []rune(raw)
	if r[0] > 127 {
		return string(r[:1])
	}
	if len(r) >= 2 {
		return strings.ToUpper(string(r[:2]))
	}
	return strings.ToUpper(string(r[:1]))
}

func formatAccountIdentityLine(r AccountRow, isAuthed bool) string {
	if r.LoginProg.Text != "" {
		return r.LoginProg.Text
	}
	acc := r.Env
	if isAuthed {
		if acc.LoginIdentity != "" && acc.LoginIdentity != acc.Name {
			if acc.Remark != "" {
				return acc.LoginIdentity + " · " + acc.Remark
			}
			return acc.LoginIdentity
		}
		if acc.Remark != "" {
			return acc.Remark + " · 独立环境已保存"
		}
		return "独立浏览器环境已保存"
	}
	if acc.LoginEmail != "" && acc.LoginEmail != acc.Name {
		return "待登录 · " + acc.LoginEmail
	}
	if acc.Remark != "" {
		return "待登录 · " + acc.Remark
	}
	if acc.LoginPassword != "" || acc.MailAPIURL != "" {
		return "点击自动登录完成验证"
	}
	return "点击在右侧登录或导入 Cookie"
}

func formatSidebarProxySummary(r AccountRow) string {
	acc := r.Env
	if r.Probing {
		return "正在测 IP…"
	}
	if acc.ExitIP != "" {
		if acc.ExitRegion != "" {
			return fmt.Sprintf("%s [%s] %dms", acc.ExitIP, acc.ExitRegion, acc.LatencyMs)
		}
		return fmt.Sprintf("%s · %dms", acc.ExitIP, acc.LatencyMs)
	}
	if acc.ProxyID > 0 && acc.ProxyHost != "" {
		if acc.ProxyRemark != "" {
			return acc.ProxyRemark
		}
		return fmt.Sprintf("%s:%d", acc.ProxyHost, acc.ProxyPort)
	}
	return "未绑代理"
}

func formatActiveStageIP(acc store.AccountEnv, probing bool) string {
	if probing {
		return "正在检测出口 IP…"
	}
	if acc.ProxyID == 0 || acc.ProxyMode == store.ProxyModeDirect {
		if acc.ExitIP != "" {
			return fmt.Sprintf("出口 %s [%s]", acc.ExitIP, acc.ExitRegion)
		}
		return "未分配代理"
	}
	ep := fmt.Sprintf("%s://%s:%d", acc.ProxyProtocol, acc.ProxyHost, acc.ProxyPort)
	if acc.ProxyRemark != "" {
		ep = acc.ProxyRemark
	}
	if acc.ExitIP != "" {
		reg := ""
		if acc.ExitRegion != "" {
			reg = "[" + acc.ExitRegion + "] "
		}
		return fmt.Sprintf("出口 %s %s%dms", acc.ExitIP, reg, acc.LatencyMs)
	}
	return ep
}

func (a *AppUI) selectedAccountIDs() []int64 {
	var ids []int64
	for _, r := range a.accountRows.Peek() {
		if a.accChosen.PeekHas(r.Env.ID) {
			ids = append(ids, r.Env.ID)
		}
	}
	return ids
}

func (a *AppUI) rotateOrRebindIP(acc store.AccountEnv) {
	autoProbe := a.st.GetGlobalSettings().AutoProbeOnBind
	if acc.ProxyMode == store.ProxyModeDynamic && acc.ProxyID > 0 {
		if _, err := a.st.RotateAccountSession(acc.ID); err != nil {
			a.toast("更换动态会话失败: " + err.Error())
			return
		}
		a.envMgr.RefreshProxyBridge(acc.ID, true)
		a.reloadAccounts()
		if updated, err := a.st.GetAccount(acc.ID); err == nil {
			a.toast(fmt.Sprintf("账号 [%s] 已刷新动态粘性出口并重载页面", acc.Name))
			if autoProbe {
				a.probeSingleAccount(*updated)
			}
		}
		return
	}

	proxies, _ := a.st.ListProxies(store.ProxyFilter{Limit: 5000})
	if len(proxies) == 0 {
		a.toast("代理池为空，请先在「代理池管理」导入静态或动态 IP")
		return
	}
	var best *store.ProxyItem
	for i := range proxies {
		p := &proxies[i]
		if p.ID == acc.ProxyID || p.Status == "fail" {
			continue
		}
		if best == nil || p.AssignedCount < best.AssignedCount {
			best = p
		}
	}
	if best == nil {
		if len(proxies) == 1 && proxies[0].ID == acc.ProxyID {
			a.toast("代理池仅此 1 条静态节点，无可替换的其他静态 IP")
			return
		}
		for i := range proxies {
			if proxies[i].ID != acc.ProxyID {
				best = &proxies[i]
				break
			}
		}
	}
	if best == nil {
		return
	}
	mode := store.ProxyModeStatic
	if best.Kind == store.ProxyKindDynamic {
		mode = store.ProxyModeDynamic
	}
	if err := a.st.BindAccountProxy(acc.ID, best.ID, mode); err != nil {
		a.toast("换绑失败: " + err.Error())
		return
	}
	a.envMgr.RefreshProxyBridge(acc.ID, true)
	a.reloadAllOnMain()
	if updated, err := a.st.GetAccount(acc.ID); err == nil {
		a.toast(fmt.Sprintf("账号 [%s] 已换绑新节点并重载页面", acc.Name))
		if autoProbe {
			a.probeSingleAccount(*updated)
		}
	}
}

func (a *AppUI) probeSingleAccount(acc store.AccountEnv) {
	a.probeMu.Lock()
	if a.probingAccs[acc.ID] {
		a.probeMu.Unlock()
		return
	}
	a.probingAccs[acc.ID] = true
	a.probeMu.Unlock()
	a.reloadAllOnMain()

	go func() {
		var pItem store.ProxyItem
		if acc.ProxyID > 0 {
			if p, err := a.st.GetProxy(acc.ProxyID); err == nil {
				pItem = *p
			}
		}
		res, err := proxy.ProbeExitIP(context.Background(), pItem, acc.EnvUID, acc.SessionSeed)
		a.probeMu.Lock()
		delete(a.probingAccs, acc.ID)
		a.probeMu.Unlock()

		if err != nil {
			a.toast(fmt.Sprintf("账号 [%s] 出口检测失败: %v", acc.Name, err))
			a.PostReloadAll()
			return
		}
		_ = a.st.UpdateAccountProbeGeo(acc.ID, res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
		if acc.ProxyID > 0 && acc.ProxyMode == store.ProxyModeStatic && res.Timezone != "" {
			_ = a.st.UpdateProxyProbeGeo(acc.ProxyID, "ok", res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
		}
		a.envMgr.RefreshAccountFingerprint(acc.ID)
		locStr := res.Region
		if res.Timezone != "" {
			locStr += " · " + res.Timezone
		}
		a.toast(fmt.Sprintf("账号 [%s] 出口 IP: %s [%s] (%dms)", acc.Name, res.ExitIP, locStr, res.LatencyMs))
		a.PostReloadAll()
	}()
}

func (a *AppUI) batchProbeAccounts() {
	rows := a.accountRows.Peek()
	ids := a.selectedAccountIDs()
	targetSet := make(map[int64]bool)
	for _, id := range ids {
		targetSet[id] = true
	}
	var targets []store.AccountEnv
	for _, r := range rows {
		if len(targetSet) == 0 || targetSet[r.Env.ID] {
			targets = append(targets, r.Env)
		}
	}
	if len(targets) == 0 {
		a.toast("当前平台暂无可检测的账号")
		return
	}
	a.toast(fmt.Sprintf("正在并发检测 %d 个账号的真实出口 IP 与时区定位…", len(targets)))
	go func() {
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for _, acc := range targets {
			acc := acc
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				a.probeMu.Lock()
				a.probingAccs[acc.ID] = true
				a.probeMu.Unlock()
				a.PostReloadAll()

				var pItem store.ProxyItem
				if acc.ProxyID > 0 {
					if p, err := a.st.GetProxy(acc.ProxyID); err == nil {
						pItem = *p
					}
				}
				res, err := proxy.ProbeExitIP(context.Background(), pItem, acc.EnvUID, acc.SessionSeed)
				a.probeMu.Lock()
				delete(a.probingAccs, acc.ID)
				a.probeMu.Unlock()
				if err == nil {
					_ = a.st.UpdateAccountProbeGeo(acc.ID, res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
					if acc.ProxyID > 0 && acc.ProxyMode == store.ProxyModeStatic && res.Timezone != "" {
						_ = a.st.UpdateProxyProbeGeo(acc.ProxyID, "ok", res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
					}
					a.envMgr.RefreshAccountFingerprint(acc.ID)
				}
				a.PostReloadAll()
			}()
		}
		wg.Wait()
		a.toast("当前平台账号出口 IP 与时区定位同步完成")
	}()
}

func (a *AppUI) testSingleProxy(p store.ProxyItem) {
	a.probeMu.Lock()
	if a.testingProxs[p.ID] {
		a.probeMu.Unlock()
		return
	}
	a.testingProxs[p.ID] = true
	a.probeMu.Unlock()
	a.reloadProxies()

	go func() {
		res, err := proxy.ProbeExitIP(context.Background(), p, "probe01", store.NewToken("t", 3))
		a.probeMu.Lock()
		delete(a.testingProxs, p.ID)
		a.probeMu.Unlock()

		if err != nil {
			_ = a.st.UpdateProxyProbe(p.ID, "fail", "", "", 0)
			a.toast(fmt.Sprintf("代理 %s:%d 不可用: %v", p.Host, p.Port, err))
		} else {
			_ = a.st.UpdateProxyProbeGeo(p.ID, "ok", res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
		}
		a.PostReloadAll()
	}()
}

func (a *AppUI) batchTestProxies() {
	rows := a.proxyRows.Peek()
	if len(rows) == 0 {
		a.toast("代理池为空，请先导入代理")
		return
	}
	a.toast(fmt.Sprintf("开始并发测速 %d 条代理节点…", len(rows)))
	go func() {
		sem := make(chan struct{}, 10)
		var wg sync.WaitGroup
		okCnt := 0
		var cntMu sync.Mutex
		for _, r := range rows {
			p := r.Item
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				a.probeMu.Lock()
				a.testingProxs[p.ID] = true
				a.probeMu.Unlock()
				a.PostReloadAll()

				res, err := proxy.ProbeExitIP(context.Background(), p, "probe01", store.NewToken("t", 3))
				a.probeMu.Lock()
				delete(a.testingProxs, p.ID)
				a.probeMu.Unlock()
				if err != nil {
					_ = a.st.UpdateProxyProbe(p.ID, "fail", "", "", 0)
				} else {
					_ = a.st.UpdateProxyProbeGeo(p.ID, "ok", res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
					cntMu.Lock()
					okCnt++
					cntMu.Unlock()
				}
				a.PostReloadAll()
			}()
		}
		wg.Wait()
		a.toast(fmt.Sprintf("测速完成：可用 %d / 共 %d 条", okCnt, len(rows)))
	}()
}

func (a *AppUI) deleteSelectedProxies() {
	var ids []int64
	for _, r := range a.proxyRows.Peek() {
		if a.prxChosen.PeekHas(r.Item.ID) {
			ids = append(ids, r.Item.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	if err := a.st.DeleteProxies(ids); err != nil {
		a.toast("删除失败: " + err.Error())
		return
	}
	a.prxChosen.Clear()
	a.reloadAllOnMain()
	a.toast(fmt.Sprintf("已删除 %d 条代理节点", len(ids)))
}

func splitNonEmptyLines(raw string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}
