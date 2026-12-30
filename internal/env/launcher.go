package env

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fymuse/internal/fingerprint"
	"fymuse/internal/proxy"
	"fymuse/internal/store"

	"github.com/egoist/mygo"
)

type CookieEntry struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Secure   bool    `json:"secure"`
	HttpOnly bool    `json:"httpOnly"`
	SameSite string  `json:"sameSite,omitempty"`
	Expires  float64 `json:"expirationDate"`
}

type AccountSession struct {
	AccountID          int64
	PlatformID         string
	EntryURL           string
	EnvUID             string
	Bridge             *proxy.EnvBridge
	Session            *mygo.Session
	WebView            *mygo.WebView
	Loading            bool
	Suspended          bool
	ErrText            string
	LastAccessAt       time.Time
	cookieRestoredOnce bool
	readyCh            chan struct{}
}

type AutoLoginProgress struct {
	Active bool
	IsErr  bool
	Text   string
}

// Manager 管理多平台所有账号的独立隔离 Session、专属本地代理网桥、自动接码登录与后台 LRU 保活回收
type Manager struct {
	mu           sync.RWMutex
	st           *store.Store
	hostWin      *mygo.Window
	sessions     map[int64]*AccountSession
	bridges      map[string]*proxy.EnvBridge
	loginProg    map[int64]AutoLoginProgress
	loginCancels map[int64]context.CancelFunc
	loginSlotMu  sync.Mutex
	loginRunning int
	loginWakeCh  chan struct{}
	keepAccID    int64
	pinnedByPlat map[string]int64
	onChange     func()
	onProgress   func()
	onStageReady func(accountID int64)
	onNotice     func(msg string)

	wvSpawnMu      sync.Mutex
	lastWVSpawnAt  time.Time
	stageWidthDIP  float64
	monitorScale   float64
	appliedZoom    float64
	appliedFpMode  string
	lastSyncAt     map[int64]time.Time
	quotaBusy      map[int64]bool
	lastQuotaAt    map[int64]time.Time
	quotaSem       chan struct{}
	geoEnrichBusy  map[int64]bool
	geoEnrichSem   chan struct{}
	stopCh         chan struct{}
	stopOnce       sync.Once
}

func NewManager(st *store.Store, onChange func()) *Manager {
	cfg := st.GetGlobalSettings()
	m := &Manager{
		st:            st,
		sessions:      make(map[int64]*AccountSession),
		bridges:       make(map[string]*proxy.EnvBridge),
		loginProg:     make(map[int64]AutoLoginProgress),
		loginCancels:  make(map[int64]context.CancelFunc),
		loginWakeCh:   make(chan struct{}, 1),
		pinnedByPlat:  make(map[string]int64),
		onChange:      onChange,
		stageWidthDIP: 956,
		monitorScale:  1.25,
		appliedFpMode: cfg.HardwareFingerprint + "|" + cfg.WebRTCMode,
		lastSyncAt:    make(map[int64]time.Time),
		quotaBusy:     make(map[int64]bool),
		lastQuotaAt:   make(map[int64]time.Time),
		quotaSem:      make(chan struct{}, 4),
		geoEnrichBusy: make(map[int64]bool),
		geoEnrichSem:  make(chan struct{}, 2),
		stopCh:        make(chan struct{}),
	}
	go m.liveQuotaLoop()
	return m
}

// BuildFingerprintForAccount 零网络开销确定性构建单个账号的随机独立硬件与 IP 地理指纹配置
func BuildFingerprintForAccount(acc store.AccountEnv, cfg store.GlobalSettings) fingerprint.Profile {
	p := fingerprint.BuildProfileWithSeed(
		acc.EnvUID,
		acc.FpSeed,
		acc.UASeed,
		acc.ExitRegion,
		acc.ExitCity,
		acc.ExitTimezone,
		acc.ExitLatitude,
		acc.ExitLongitude,
		!cfg.GeoManualLock,
		cfg.WebRTCMode,
		cfg.CustomUserAgent,
	)
	p.HardwareIsolated = cfg.HardwareFingerprint != "native"
	return p
}

// RerandomizeAccountFingerprint 为单个账号重新随机生成一套全新的独立硬件指纹，并在会话打开时无损热重载生效（保留登录态）
func (m *Manager) RerandomizeAccountFingerprint(accountID int64) (fingerprint.Profile, error) {
	if _, err := m.st.RandomizeAccountFingerprint(accountID); err != nil {
		return fingerprint.Profile{}, err
	}
	acc, err := m.st.GetAccount(accountID)
	if err != nil || acc == nil {
		return fingerprint.Profile{}, err
	}
	fp := m.BuildAccountFingerprint(*acc)
	wasActive := m.lastKeepID() == accountID
	hadSession := m.GetSession(accountID) != nil
	if hadSession {
		m.CloseAccount(accountID)
		if wasActive {
			m.EnsureWebView(accountID)
		}
	}
	m.notifyChange()
	return fp, nil
}

// acquireLoginSlot 按全局设置中的 AutoLoginConcurrency 动态控制并发登录槽位，修改设置即时生效无需重启
func (m *Manager) acquireLoginSlot(ctx context.Context) bool {
	for {
		limit := m.st.GetGlobalSettings().AutoLoginConcurrency
		if limit < 1 {
			limit = 1
		} else if limit > 20 {
			limit = 20
		}
		m.loginSlotMu.Lock()
		if m.loginRunning < limit {
			m.loginRunning++
			m.loginSlotMu.Unlock()
			return true
		}
		m.loginSlotMu.Unlock()

		select {
		case <-ctx.Done():
			return false
		case <-m.stopCh:
			return false
		case <-m.loginWakeCh:
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (m *Manager) releaseLoginSlot() {
	m.loginSlotMu.Lock()
	if m.loginRunning > 0 {
		m.loginRunning--
	}
	m.loginSlotMu.Unlock()
	select {
	case m.loginWakeCh <- struct{}{}:
	default:
	}
}

func (m *Manager) BuildAccountFingerprint(acc store.AccountEnv) fingerprint.Profile {
	return BuildFingerprintForAccount(acc, m.st.GetGlobalSettings())
}

// RefreshAccountFingerprint 当账号完成出口 IP 地理探测或换绑代理后，热更新已运行会话的内核时区/语种/坐标与客户端提示头
func (m *Manager) RefreshAccountFingerprint(accountID int64) {
	s := m.GetSession(accountID)
	if s == nil || s.WebView == nil {
		return
	}
	acc, err := m.st.GetAccount(accountID)
	if err != nil || acc == nil {
		return
	}
	fp := m.BuildAccountFingerprint(*acc)
	s.WebView.Page().SetUserAgent(fp.UserAgent)
	fingerprint.ApplyCDPEmulation(s.WebView, fp)
}

// BackgroundAutoLoginWebViews 返回正在后台执行自动登录或额度刷新的 WebView 列表，供隐藏容器挂载防 Chromium 后台冻结节流
func (m *Manager) BackgroundAutoLoginWebViews(excludeAccountID int64) []*mygo.WebView {
	m.mu.RLock()
	type pair struct {
		id int64
		wv *mygo.WebView
	}
	var pairs []pair
	for id, s := range m.sessions {
		if id == excludeAccountID || s == nil || s.WebView == nil {
			continue
		}
		if m.loginProg[id].Active || m.quotaBusy[id] {
			pairs = append(pairs, pair{id: id, wv: s.WebView})
		}
	}
	m.mu.RUnlock()
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].id < pairs[j].id })
	out := make([]*mygo.WebView, len(pairs))
	for i, p := range pairs {
		out[i] = p.wv
	}
	return out
}

func (m *Manager) BindWindow(w *mygo.Window) {
	m.mu.Lock()
	m.hostWin = w
	m.mu.Unlock()
}

// SetFastCallbacks 注册高频内存进度刷新与 WebView 就绪零延迟挂载回调，避免每次状态提示都跑全量 SQLite 查询
func (m *Manager) SetFastCallbacks(onProgress func(), onStageReady func(accountID int64)) {
	m.mu.Lock()
	m.onProgress = onProgress
	m.onStageReady = onStageReady
	m.mu.Unlock()
}

func (m *Manager) notifyProgress() {
	m.mu.RLock()
	fn := m.onProgress
	m.mu.RUnlock()
	if fn != nil {
		fn()
		return
	}
	m.notifyChange()
}

func (m *Manager) notifyStageReady(accountID int64) {
	m.mu.RLock()
	fn := m.onStageReady
	m.mu.RUnlock()
	if fn != nil {
		fn(accountID)
	}
}

func (m *Manager) GetSession(accountID int64) *AccountSession {
	m.mu.RLock()
	s := m.sessions[accountID]
	m.mu.RUnlock()
	return s
}

func (m *Manager) GetAutoLoginProgress(accountID int64) AutoLoginProgress {
	m.mu.RLock()
	p := m.loginProg[accountID]
	m.mu.RUnlock()
	return p
}

func (m *Manager) setAutoLoginStatus(accountID int64, active, isErr bool, text string) {
	m.mu.Lock()
	if !active && !isErr && text == "" {
		if _, exists := m.loginProg[accountID]; !exists {
			m.mu.Unlock()
			return
		}
		delete(m.loginProg, accountID)
	} else {
		next := AutoLoginProgress{
			Active: active,
			IsErr:  isErr,
			Text:   text,
		}
		if prev, exists := m.loginProg[accountID]; exists && prev == next {
			m.mu.Unlock()
			return
		}
		m.loginProg[accountID] = next
	}
	m.mu.Unlock()
	m.notifyProgress()
}

func (m *Manager) isAutoLoginActiveLocked(accountID int64) bool {
	return m.loginProg[accountID].Active
}

func (m *Manager) registerLoginCancel(accountID int64, cancel context.CancelFunc) {
	m.mu.Lock()
	if prev, ok := m.loginCancels[accountID]; ok && prev != nil {
		prev()
	}
	m.loginCancels[accountID] = cancel
	m.mu.Unlock()
}

func (m *Manager) unregisterLoginCancel(accountID int64) {
	m.mu.Lock()
	delete(m.loginCancels, accountID)
	m.mu.Unlock()
}

func (m *Manager) cancelAutoLogin(accountID int64) {
	m.mu.Lock()
	if cancel, ok := m.loginCancels[accountID]; ok && cancel != nil {
		cancel()
		delete(m.loginCancels, accountID)
	}
	delete(m.loginProg, accountID)
	m.mu.Unlock()
}

func (m *Manager) lastKeepID() int64 {
	m.mu.RLock()
	id := m.keepAccID
	m.mu.RUnlock()
	return id
}

func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	cnt := 0
	for _, s := range m.sessions {
		if s.WebView != nil {
			cnt++
		}
	}
	m.mu.RUnlock()
	return cnt
}

// EffectivePageZoomPct 返回当前右侧分栏宽度、显示器 DPI 倍率与全局配置下应生效的网页缩放百分比
func (m *Manager) EffectivePageZoomPct() int {
	m.mu.RLock()
	widthDIP := m.stageWidthDIP
	scale := m.monitorScale
	m.mu.RUnlock()
	return store.ComputeEffectivePageZoomPct(m.st.GetGlobalSettings(), widthDIP, scale)
}

func (m *Manager) EffectivePageZoom() float64 {
	m.mu.RLock()
	widthDIP := m.stageWidthDIP
	scale := m.monitorScale
	m.mu.RUnlock()
	z := store.ComputeEffectivePageZoom(m.st.GetGlobalSettings(), widthDIP, scale)
	if z <= 0 {
		return 1.0
	}
	return z
}

// SetStageViewport 同步右侧会话分栏最新逻辑宽度与显示器 DPI 缩放倍率，无失真更新已加载视图的像素网格对齐缩放因子
func (m *Manager) SetStageViewport(widthDIP, monitorScale float64) int {
	cfg := m.st.GetGlobalSettings()
	m.mu.Lock()
	if widthDIP > 200 {
		m.stageWidthDIP = widthDIP
	}
	if monitorScale >= 1.0 {
		m.monitorScale = monitorScale
	}
	effW := m.stageWidthDIP
	effScale := m.monitorScale
	zoom := store.ComputeEffectivePageZoom(cfg, effW, effScale)
	diff := zoom - m.appliedZoom
	if diff < 0 {
		diff = -diff
	}
	changed := diff >= 0.002
	m.appliedZoom = zoom
	var views []*mygo.WebView
	if changed {
		views = make([]*mygo.WebView, 0, len(m.sessions))
		for _, s := range m.sessions {
			if s.WebView != nil {
				views = append(views, s.WebView)
			}
		}
	}
	m.mu.Unlock()

	if changed && len(views) > 0 {
		for _, wv := range views {
			wv.Page().SetZoomFactor(zoom)
		}
	}
	return int(zoom*100.0 + 0.5)
}

// ApplyGlobalSettingsToActiveViews 将全局网页缩放、指纹策略、低配省内存策略与最大保活数实时同步到所有已加载视图
func (m *Manager) ApplyGlobalSettingsToActiveViews(activeAccountID int64) {
	cfg := m.st.GetGlobalSettings()
	nextFpMode := cfg.HardwareFingerprint + "|" + cfg.WebRTCMode
	m.mu.Lock()
	zoom := store.ComputeEffectivePageZoom(cfg, m.stageWidthDIP, m.monitorScale)
	m.appliedZoom = zoom
	fpModeChanged := m.appliedFpMode != "" && m.appliedFpMode != nextFpMode
	m.appliedFpMode = nextFpMode
	type activePair struct {
		accID int64
		wv    *mygo.WebView
	}
	pairs := make([]activePair, 0, len(m.sessions))
	var staleIdleIDs []int64
	for id, s := range m.sessions {
		if s.Bridge != nil {
			s.Bridge.SetLowSpec(cfg.LowSpecMode)
		}
		if s.WebView != nil {
			if fpModeChanged && id != activeAccountID && !m.isAutoLoginActiveLocked(id) && !m.quotaBusy[id] {
				staleIdleIDs = append(staleIdleIDs, id)
				continue
			}
			pairs = append(pairs, activePair{accID: id, wv: s.WebView})
		}
	}
	m.mu.Unlock()

	for _, sid := range staleIdleIDs {
		m.CloseAccount(sid)
	}
	for _, item := range pairs {
		item.wv.Page().SetZoomFactor(zoom)
		if acc, err := m.st.GetAccount(item.accID); err == nil && acc != nil {
			fp := BuildFingerprintForAccount(*acc, cfg)
			item.wv.Page().SetUserAgent(fp.UserAgent)
			fingerprint.ApplyCDPEmulation(item.wv, fp)
			m.RefreshProxyBridge(item.accID, false)
		}
	}
	select {
	case m.loginWakeCh <- struct{}{}:
	default:
	}
	m.rebalanceMemoryTargets(activeAccountID, cfg.LowSpecMode)
	m.enforceWarmLimit(activeAccountID, cfg.MaxWarmViews)
}

// rebalanceMemoryTargets 动态调节前后台 WebView2 内存优先级（前台与任务中保持 MemoryNormal 极速响应，后台闲置降为 MemoryLow 节省 40%~60% 内存；低配模式下长时间闲置自动休眠）
func (m *Manager) rebalanceMemoryTargets(activeID int64, lowSpec bool) {
	idleSuspendThreshold := 10 * time.Minute
	if lowSpec {
		idleSuspendThreshold = 3 * time.Minute
	}
	now := time.Now()

	type memAction struct {
		wv      *mygo.WebView
		lowMem  bool
		suspend bool
	}
	var actions []memAction

	m.mu.Lock()
	for id, s := range m.sessions {
		if s == nil || s.WebView == nil || s.Loading {
			continue
		}
		isBusy := id == activeID || m.isAutoLoginActiveLocked(id) || m.quotaBusy[id]
		if isBusy {
			actions = append(actions, memAction{wv: s.WebView, lowMem: false, suspend: false})
			continue
		}
		shouldSuspend := !s.Suspended && now.Sub(s.LastAccessAt) >= idleSuspendThreshold
		if shouldSuspend {
			s.Suspended = true
		}
		actions = append(actions, memAction{wv: s.WebView, lowMem: true, suspend: shouldSuspend})
	}
	m.mu.Unlock()

	for _, act := range actions {
		if act.lowMem {
			act.wv.Page().SetMemoryTarget(mygo.MemoryLow)
			if act.suspend {
				act.wv.Page().Suspend(nil)
			}
		} else {
			act.wv.Page().SetMemoryTarget(mygo.MemoryNormal)
		}
	}
}

// PinPlatformActiveAccount 记录各平台当前正在使用的前台账号，全局保活池回收时优先保留各平台活跃会话以保障跨平台秒切
func (m *Manager) PinPlatformActiveAccount(platformID string, accountID int64) {
	if platformID == "" || accountID <= 0 {
		return
	}
	m.mu.Lock()
	m.pinnedByPlat[platformID] = accountID
	m.mu.Unlock()
}

func (m *Manager) isPinnedActiveLocked(accountID int64) bool {
	for _, pidAcc := range m.pinnedByPlat {
		if pidAcc == accountID {
			return true
		}
	}
	return false
}

func (m *Manager) enforceWarmLimit(keepAccountID int64, maxViews int) {
	if maxViews < 1 {
		maxViews = 1
	}
	for {
		m.mu.Lock()
		activeCnt := 0
		var oldestID int64
		var oldestTime time.Time
		var oldestTier int // 2: 已归档挂起视图(最先回收) | 1: 普通后台闲置视图 | 0: 其他平台当前驻留的活跃账号(最后才回收)
		for id, s := range m.sessions {
			if s.WebView == nil {
				continue
			}
			// 后台正在执行临时自动登录或测额的任务不挤占用户已打开的活跃/预热对话池配额（任务结束时会自动归并回收），
			// 确保批量自动登录期间点击任意已运行会话均可 0ms 秒切、绝不被误销毁重载
			if m.isAutoLoginActiveLocked(id) || m.quotaBusy[id] {
				continue
			}
			activeCnt++
			if id == keepAccountID {
				continue
			}
			tier := 1
			if s.Suspended {
				tier = 2
			} else if m.isPinnedActiveLocked(id) {
				tier = 0
			}
			betterVictim := false
			if oldestID == 0 {
				betterVictim = true
			} else if tier > oldestTier {
				betterVictim = true
			} else if tier == oldestTier && s.LastAccessAt.Before(oldestTime) {
				betterVictim = true
			}
			if betterVictim {
				oldestID = id
				oldestTime = s.LastAccessAt
				oldestTier = tier
			}
		}
		if activeCnt <= maxViews || oldestID == 0 {
			m.mu.Unlock()
			return
		}
		victim := m.sessions[oldestID]
		delete(m.sessions, oldestID)
		m.mu.Unlock()

		if victim != nil {
			m.snapshotSessionCookiesBestEffort(victim)
			if victim.WebView != nil {
				victim.WebView.Destroy()
			}
		}
	}
}

// EnsureWebView 异步初始化或零延迟唤醒指定账号的独立隔离环境与内嵌平台对话框
func (m *Manager) EnsureWebView(accountID int64) {
	m.mu.Lock()
	m.keepAccID = accountID
	if existing, ok := m.sessions[accountID]; ok {
		existing.LastAccessAt = time.Now()
		wasSuspended := existing.Suspended
		existing.Suspended = false
		wv := existing.WebView
		br := existing.Bridge
		activeCnt := len(m.sessions)
		if wv != nil || existing.Loading {
			m.mu.Unlock()
			cfg := m.st.GetGlobalSettings()
			if wv != nil {
				if wasSuspended {
					wv.Page().Resume()
				}
				wv.Page().SetMemoryTarget(mygo.MemoryNormal)
			}
			if br != nil {
				br.SetLowSpec(cfg.LowSpecMode)
				br.PrewarmBurst(4)
			}
			go func() {
				m.rebalanceMemoryTargets(accountID, cfg.LowSpecMode)
				if activeCnt > cfg.MaxWarmViews {
					m.enforceWarmLimit(accountID, cfg.MaxWarmViews)
				}
			}()
			return
		}
	}
	// 同步占位 Loading 槽，令 UI 点击切号当帧即可无竞态读取到目标会话加载态
	if m.hostWin != nil {
		holder := &AccountSession{
			AccountID:    accountID,
			Loading:      true,
			LastAccessAt: time.Now(),
			readyCh:      make(chan struct{}),
		}
		m.sessions[accountID] = holder
		m.mu.Unlock()
		go func() {
			_, _ = m.initSessionHolder(accountID, holder)
		}()
		return
	}
	m.mu.Unlock()

	go func() {
		_, _ = m.ensureSessionSync(accountID)
	}()
}

// ensureSessionSync 初始化或复用已有账号会话并等待就绪，供前台渲染与后台自动接码登录安全共享同一 WebView
func (m *Manager) ensureSessionSync(accountID int64) (*AccountSession, error) {
	m.mu.Lock()
	if existing, ok := m.sessions[accountID]; ok {
		existing.LastAccessAt = time.Now()
		wasSuspended := existing.Suspended
		existing.Suspended = false
		if existing.WebView != nil {
			wv := existing.WebView
			m.mu.Unlock()
			if wasSuspended {
				wv.Page().Resume()
			}
			return existing, nil
		}
		if existing.Loading && existing.readyCh != nil {
			ch := existing.readyCh
			m.mu.Unlock()
			<-ch
			s := m.GetSession(accountID)
			if s != nil && s.ErrText != "" {
				return s, errors.New(s.ErrText)
			}
			return s, nil
		}
	}
	if m.hostWin == nil {
		m.mu.Unlock()
		return nil, errors.New("主窗口尚未初始化")
	}
	holder := &AccountSession{
		AccountID:    accountID,
		Loading:      true,
		LastAccessAt: time.Now(),
		readyCh:      make(chan struct{}),
	}
	m.sessions[accountID] = holder
	m.mu.Unlock()
	m.notifyProgress()
	return m.initSessionHolder(accountID, holder)
}

func (m *Manager) initSessionHolder(accountID int64, holder *AccountSession) (*AccountSession, error) {
	defer close(holder.readyCh)

	m.mu.RLock()
	win := m.hostWin
	m.mu.RUnlock()
	if win == nil {
		m.failSession(accountID, holder, "主窗口尚未初始化")
		return nil, errors.New("主窗口尚未初始化")
	}

	acc, err := m.st.GetAccount(accountID)
	if err != nil {
		m.failSession(accountID, holder, err.Error())
		return nil, err
	}
	plat, err := m.st.GetPlatform(acc.PlatformID)
	entryURL := "https://muse.ai/"
	cookieDomains := []string{"muse.ai", "meta.ai", "metaaivm.com", "auth.meta.com"}
	if err == nil && plat != nil {
		if plat.EntryURL != "" {
			entryURL = plat.EntryURL
		}
		cookieDomains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
	}

	cfg := m.st.GetGlobalSettings()
	hasBoundProxy := acc.ProxyID > 0 && acc.ProxyMode != store.ProxyModeDirect
	requireProxy := cfg.StrictProxyAntiLeak && hasBoundProxy
	var pItem store.ProxyItem
	if hasBoundProxy {
		if p, err := m.st.GetProxy(acc.ProxyID); err == nil {
			pItem = *p
		}
	}

	bridge, err := m.getOrCreateBridge(pItem, acc.EnvUID, acc.SessionSeed, requireProxy)
	if err != nil {
		m.failSession(accountID, holder, err.Error())
		return nil, err
	}
	// 创建 WebView 的同时并行预热 6 条已认证 SOCKS5 隧道，省去首屏 HTML/JS/CSS 并发请求的跨洋握手 RTT
	if hasBoundProxy {
		bridge.PrewarmBurst(6)
	}

	sess, err := mygo.NewSessionWithOptions(mygo.SessionOptions{
		Name: acc.EnvUID,
		Proxy: &mygo.SessionProxyConfig{
			HTTPProxy: bridge.LocalProxyURL(),
		},
	})
	if err != nil {
		msg := "初始化隔离存储失败: " + err.Error()
		m.failSession(accountID, holder, msg)
		return nil, errors.New(msg)
	}

	// 重要优化：已同步过 Cookie 的账号其独立 Profile 目录已持久化全量会话数据；
	// 切勿在 NewWebView 前调用 sess.Cookies.List()，否则 WebView2 会额外创建并销毁一个隐藏临时控制器导致冷切耗时翻倍！
	cookieInjected := false
	if !acc.CookieSynced && strings.TrimSpace(acc.CookieRaw) != "" {
		if n := ApplyCookiesToSession(sess, acc.CookieRaw, cookieDomains); n > 0 {
			cookieInjected = true
		}
	}

	zoom := m.EffectivePageZoom()
	fp := BuildFingerprintForAccount(*acc, cfg)
	preloadJS := fingerprint.BuildPreloadScript(fp)

	// 后台批量创建 WebView 时错峰 75ms 调度主线程，兼顾 60fps UI 点击丝滑响应与 10 并发极速拉起；当前激活账号 0ms 优先放行
	if accountID != m.lastKeepID() {
		m.wvSpawnMu.Lock()
		if gap := 75*time.Millisecond - time.Since(m.lastWVSpawnAt); gap > 0 {
			time.Sleep(gap)
		}
		m.lastWVSpawnAt = time.Now()
		m.wvSpawnMu.Unlock()
	}

	// 先以空 URL 创建带完整 PreloadScript 的独立内核视图，待 C++ CDP 时区/语种/Sec-CH-UA 写入当帧再发起首包导航，0ms 阻塞且零首包泄漏；
	// 低配省内存模式下仅对正在执行自动登录的页面解除后台定时器节流，常规浏览标签保留 Chromium 原生低功耗节流
	bgThrottle := mygo.ThrottlingOff
	if cfg.LowSpecMode && !m.GetAutoLoginProgress(accountID).Active {
		bgThrottle = mygo.ThrottlingOn
	}
	wv, err := win.NewWebView(mygo.WebViewOptions{
		URL: "",
		Page: mygo.PageOptions{
			Session:              sess,
			ZoomControl:          true,
			ZoomFactor:           zoom,
			UserAgent:            fp.UserAgent,
			PreloadScript:        preloadJS,
			PreloadAllFrames:     true,
			BackgroundThrottling: bgThrottle,
		},
	})
	if err != nil {
		msg := "创建对话视图失败: " + err.Error()
		m.failSession(accountID, holder, msg)
		return nil, errors.New(msg)
	}
	m.wireSessionInteractions(accountID, *acc, entryURL, cookieDomains, fp, preloadJS, win, wv)

	var initZoomOnce sync.Once
	wv.Page().OnDOMReady(func() {
		initZoomOnce.Do(func() {
			// 首次就绪时覆盖 Chromium Profile 中可能残留的历史站点缩放记忆，之后不干扰用户临时 Ctrl+滚轮 微调
			wv.Page().SetZoomFactor(m.EffectivePageZoom())
		})
		go m.installQuotaHook(accountID)
	})
	wv.Page().OnDidFinishLoad(func() {
		go func() {
			m.inspectLoginStateInternal(accountID, false)
			m.onPageFinishedQuotaSync(accountID)
		}()
	})
	wv.Page().OnDidNavigate(func(_ string) {
		go func() {
			time.Sleep(700 * time.Millisecond)
			m.inspectLoginStateInternal(accountID, false)
		}()
	})

	m.mu.Lock()
	cur := m.sessions[accountID]
	if cur != holder {
		m.mu.Unlock()
		wv.Destroy()
		return nil, errors.New("会话已关闭")
	}
	holder.PlatformID = acc.PlatformID
	holder.EntryURL = entryURL
	holder.EnvUID = acc.EnvUID
	holder.Bridge = bridge
	holder.Session = sess
	holder.WebView = wv
	holder.Loading = false
	holder.ErrText = ""
	holder.LastAccessAt = time.Now()
	keepID := m.keepAccID
	m.mu.Unlock()

	// WebView 控制器一经就绪立即 0ms 通知 UI 挂载舞台，并在控制器成为就绪态当帧注入 C++ CDP 时区/语种/Sec-CH-UA 后直连目标页
	m.notifyStageReady(accountID)
	fingerprint.ApplyCDPEmulationAndLoad(wv, fp, entryURL)
	m.maybeEnrichAccountGeoAsync(*acc)

	go func(id int64, synced bool, keep int64, maxW int, lowSpec bool) {
		_ = m.st.MarkAccountOpened(id, synced)
		if keep == 0 {
			keep = id
		}
		m.rebalanceMemoryTargets(keep, lowSpec)
		m.enforceWarmLimit(keep, maxW)
	}(accountID, cookieInjected || acc.CookieSynced, keepID, cfg.MaxWarmViews, cfg.LowSpecMode)

	return holder, nil
}

func (m *Manager) failSession(accountID int64, holder *AccountSession, msg string) {
	m.mu.Lock()
	if m.sessions[accountID] == holder {
		holder.Loading = false
		holder.ErrText = msg
	}
	m.mu.Unlock()
	m.notifyStageReady(accountID)
}

func (m *Manager) getOrCreateBridge(pItem store.ProxyItem, envUID, sessionSeed string, requireProxy bool) (*proxy.EnvBridge, error) {
	lowSpec := m.st.GetGlobalSettings().LowSpecMode
	m.mu.Lock()
	existing := m.bridges[envUID]
	m.mu.Unlock()
	if existing != nil {
		existing.SetLowSpec(lowSpec)
		existing.UpdateUpstreamWithPolicy(pItem, sessionSeed, requireProxy)
		return existing, nil
	}
	b, err := proxy.StartEnvBridge(pItem, envUID, sessionSeed)
	if err != nil {
		return nil, err
	}
	b.SetLowSpec(lowSpec)
	b.UpdateUpstreamWithPolicy(pItem, sessionSeed, requireProxy)
	m.mu.Lock()
	if raced := m.bridges[envUID]; raced != nil {
		m.mu.Unlock()
		_ = b.Close()
		raced.SetLowSpec(lowSpec)
		raced.UpdateUpstreamWithPolicy(pItem, sessionSeed, requireProxy)
		return raced, nil
	}
	m.bridges[envUID] = b
	m.mu.Unlock()
	return b, nil
}

// maybeEnrichAccountGeoAsync 对尚未采集精确城市/IANA 时区的代理账号在后台空闲期静默补齐 GeoIP 并热更新 CDP，绝不阻塞切号或批量登录
func (m *Manager) maybeEnrichAccountGeoAsync(acc store.AccountEnv) {
	if acc.ExitTimezone != "" {
		return
	}
	m.mu.Lock()
	if m.geoEnrichBusy[acc.ID] {
		m.mu.Unlock()
		return
	}
	m.geoEnrichBusy[acc.ID] = true
	m.mu.Unlock()

	go func(a store.AccountEnv) {
		defer func() {
			m.mu.Lock()
			delete(m.geoEnrichBusy, a.ID)
			m.mu.Unlock()
		}()
		select {
		case <-m.stopCh:
			return
		case <-time.After(3500 * time.Millisecond):
		}
		// 批量自动登录执行期间让出全部代理带宽，待登录队列空闲后再低优静默补齐精确城市与时区
		for {
			m.mu.RLock()
			busyLogins := len(m.loginCancels)
			m.mu.RUnlock()
			if busyLogins == 0 {
				break
			}
			select {
			case <-m.stopCh:
				return
			case <-time.After(2500 * time.Millisecond):
			}
		}
		select {
		case m.geoEnrichSem <- struct{}{}:
			defer func() { <-m.geoEnrichSem }()
		case <-m.stopCh:
			return
		}

		cur, err := m.st.GetAccount(a.ID)
		if err != nil || cur == nil || cur.ExitTimezone != "" {
			return
		}
		var pItem store.ProxyItem
		if cur.ProxyID > 0 && cur.ProxyMode != store.ProxyModeDirect {
			if p, err := m.st.GetProxy(cur.ProxyID); err == nil && p != nil {
				pItem = *p
			} else {
				return
			}
		}
		res, err := proxy.ProbeExitIP(context.Background(), pItem, cur.EnvUID, cur.SessionSeed)
		if err != nil || res.ExitIP == "" {
			return
		}
		_ = m.st.UpdateAccountProbeGeo(cur.ID, res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
		if cur.ProxyID > 0 && cur.ProxyMode == store.ProxyModeStatic && res.Timezone != "" {
			_ = m.st.UpdateProxyProbeGeo(cur.ProxyID, "ok", res.ExitIP, res.Region, res.City, res.Timezone, res.Latitude, res.Longitude, res.LatencyMs)
		}
		m.RefreshAccountFingerprint(cur.ID)
		m.notifyChange()
	}(acc)
}

func (m *Manager) hasValidPlatformAuthCookie(platformID string, s *AccountSession, domains []string) bool {
	if s == nil || s.Session == nil {
		return false
	}
	return hasValidPlatformCookieInSession(platformID, s.Session, domains)
}

func hasValidPlatformCookieInSession(platformID string, sess *mygo.Session, domains []string) bool {
	if sess == nil {
		return false
	}
	cookies, err := sess.Cookies.List(mygo.CookieFilter{})
	if err != nil {
		return false
	}
	for _, c := range cookies {
		if !domainMatchesList(c.Domain, domains) {
			continue
		}
		if isValidPlatformAuthCookie(platformID, c.Name, c.Value) {
			return true
		}
	}
	return false
}

// PrewarmPlatformAccounts 后台快速错峰静默预热当前平台已登录账号，实现点击切换账号时 0ms 零转圈瞬切（低配省内存模式下自动跳过静默预热，按需加载防卡顿）
func (m *Manager) PrewarmPlatformAccounts(platformID string, skipID int64) {
	go func() {
		time.Sleep(450 * time.Millisecond)
		cfg := m.st.GetGlobalSettings()
		if cfg.LowSpecMode {
			return
		}
		maxWarm := cfg.MaxWarmViews
		if maxWarm < 2 {
			return
		}
		accs, err := m.st.ListAccounts(store.AccountFilter{PlatformID: platformID, Limit: maxWarm + 4})
		if err != nil {
			return
		}
		warmed := 1
		for _, acc := range accs {
			if warmed >= maxWarm {
				return
			}
			if acc.ID == skipID || acc.AuthState != store.AuthAuthenticated {
				continue
			}
			// 若后台正在跑批量自动登录，或全局已加载保活数已满（避免静默预热挤掉其他平台正在使用的活跃会话），则停止预热
			m.mu.RLock()
			busyLogins := len(m.loginCancels)
			already := m.sessions[acc.ID] != nil
			curActive := 0
			for _, s := range m.sessions {
				if s.WebView != nil || s.Loading {
					curActive++
				}
			}
			m.mu.RUnlock()
			if busyLogins > 0 || (!already && curActive >= maxWarm) {
				return
			}
			if already {
				warmed++
				continue
			}
			_, _ = m.ensureSessionSync(acc.ID)
			warmed++
			time.Sleep(320 * time.Millisecond)
		}
	}()
}

// InspectAndSyncLoginState 手动强制探测账号在对应平台是否已完成登录
func (m *Manager) InspectAndSyncLoginState(accountID int64) {
	m.inspectLoginStateInternal(accountID, true)
}

func (m *Manager) inspectLoginStateInternal(accountID int64, force bool) {
	if m.GetAutoLoginProgress(accountID).Active {
		return
	}
	if !force {
		m.mu.Lock()
		if last := m.lastSyncAt[accountID]; time.Since(last) < 3*time.Second {
			m.mu.Unlock()
			return
		}
		m.lastSyncAt[accountID] = time.Now()
		m.mu.Unlock()
	}
	cfg := m.st.GetGlobalSettings()
	if !cfg.AutoSyncAccountInfo {
		return
	}
	s := m.GetSession(accountID)
	if s == nil || s.Session == nil || s.WebView == nil {
		return
	}
	acc, err := m.st.GetAccount(accountID)
	if err != nil {
		return
	}

	curURL := strings.ToLower(s.WebView.Page().URL())
	onLoginPage := strings.Contains(curURL, "/login") ||
		strings.Contains(curURL, "/signin") ||
		strings.Contains(curURL, "/sign-in") ||
		strings.Contains(curURL, "accounts.google.com") ||
		strings.Contains(curURL, "appleid.apple.com") ||
		strings.Contains(curURL, "/oauth")

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	js := `(function(){
		try {
			function vis(el) {
				if (!el) return false;
				if (el.getAttribute('type') === 'hidden' || el.hasAttribute('hidden')) return false;
				var st = window.getComputedStyle(el);
				if (st && (st.visibility === 'hidden' || st.display === 'none')) return false;
				if (window.innerWidth > 10 && window.innerHeight > 10) {
					var r = el.getBoundingClientRect();
					if (r.width <= 0 || r.height <= 0) return false;
				}
				return true;
			}
			function anyVis(sel) {
				var list = document.querySelectorAll(sel);
				for (var i = 0; i < list.length; i++) {
					if (vis(list[i])) return true;
				}
				return false;
			}
			var ready = document.readyState || '';
			var hasLoginInput = anyVis('` + emailSelector + `, ` + otpSelector + `, input[type="password"]');
			var hasComposer = !hasLoginInput && anyVis('textarea, [contenteditable="true"], [role="textbox"]');
			var bodyText = (document.body && document.body.innerText) ? document.body.innerText.slice(0, 4500) : "";
			var email = "";
			if (!hasLoginInput) {
				var emailMatch = bodyText.match(/[a-zA-Z0-9._%+-]{2,40}@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,10}/);
				email = emailMatch ? emailMatch[0] : "";
			}
			return JSON.stringify({
				readyState: ready,
				email: email,
				hasComposer: hasComposer,
				hasLoginForm: hasLoginInput
			});
		} catch (e) {
			return "{}";
		}
	})()`

	var readyState, identity string
	var hasComposer, hasLoginForm bool
	if val, err := s.WebView.Page().EvalContext(ctx, js); err == nil {
		if rawStr, ok := val.(string); ok && rawStr != "" {
			var parsed struct {
				ReadyState   string `json:"readyState"`
				Email        string `json:"email"`
				HasComposer  bool   `json:"hasComposer"`
				HasLoginForm bool   `json:"hasLoginForm"`
			}
			if json.Unmarshal([]byte(rawStr), &parsed) == nil {
				readyState = parsed.ReadyState
				identity = strings.TrimSpace(parsed.Email)
				hasComposer = parsed.HasComposer
				hasLoginForm = parsed.HasLoginForm
			}
		}
	}

	// 页面尚未加载完成时不提前误判
	if !force && readyState != "complete" && !hasLoginForm && !hasComposer {
		return
	}

	// 若页面明确呈现出登录输入框或登录拦截墙（如跨机迁移数据库时本地 Profile 尚未写入备份 Cookie），先尝试无损回灌一次备份 Cookie
	if hasLoginForm && !hasComposer {
		if acc.AuthState == store.AuthAuthenticated && strings.TrimSpace(acc.CookieRaw) != "" {
			m.mu.Lock()
			triedRestore := s.cookieRestoredOnce
			s.cookieRestoredOnce = true
			m.mu.Unlock()
			if !triedRestore {
				plat, _ := m.st.GetPlatform(acc.PlatformID)
				var domains []string
				if plat != nil {
					domains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
				} else {
					domains = parseCookieDomainList("", s.EntryURL)
				}
				if !hasValidPlatformCookieInSession(acc.PlatformID, s.Session, domains) {
					entries := ParseCookiesFlexible(acc.CookieRaw, domains)
					hasValidBackup := false
					for _, e := range entries {
						if isValidPlatformAuthCookie(acc.PlatformID, e.Name, e.Value) {
							hasValidBackup = true
							break
						}
					}
					if hasValidBackup && ApplyEntriesToSession(s.Session, entries) > 0 {
						_ = s.WebView.Page().LoadURL(s.EntryURL)
						return
					}
				}
			}
		}
		if acc.AuthState == store.AuthAuthenticated {
			_ = m.st.MarkAccountUnauthenticated(accountID)
			m.notifyChange()
		}
		return
	}

	// 已登录且页面正常展示对话工作区（无任何登录框）时，无需重复枚举 Cookie COM 接口
	if !force && acc.AuthState == store.AuthAuthenticated && !onLoginPage && hasComposer && acc.CookieSynced {
		return
	}

	plat, _ := m.st.GetPlatform(acc.PlatformID)
	entryURL := s.EntryURL
	var domains []string
	if plat != nil {
		domains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
	} else {
		domains = parseCookieDomainList("", entryURL)
	}

	hasAuthCookie := m.hasValidPlatformAuthCookie(acc.PlatformID, s, domains)
	if identity == "" && acc.LoginEmail != "" {
		identity = acc.LoginEmail
	}

	nextState := acc.AuthState
	if !onLoginPage && !hasLoginForm {
		if acc.PlatformID == "muse" {
			if hasAuthCookie && hasComposer {
				nextState = store.AuthAuthenticated
			} else if readyState == "complete" && !hasAuthCookie {
				nextState = store.AuthUnauthenticated
			}
		} else if hasAuthCookie || (hasComposer && identity != "") {
			nextState = store.AuthAuthenticated
		}
	} else if (onLoginPage || hasLoginForm) && !hasAuthCookie {
		nextState = store.AuthUnauthenticated
	}

	if nextState == store.AuthUnauthenticated && acc.AuthState == store.AuthAuthenticated {
		_ = m.st.MarkAccountUnauthenticated(accountID)
		m.notifyChange()
		return
	}

	if nextState != acc.AuthState || (nextState == store.AuthAuthenticated && identity != "" && identity != acc.LoginIdentity) {
		cookieSnap := ""
		if nextState == store.AuthAuthenticated {
			cookieSnap = m.exportPlatformCookiesJSON(s, domains)
		}
		_ = m.st.SaveAccountAuthSnapshot(accountID, nextState, identity, "", cookieSnap)
		m.setAutoLoginStatus(accountID, false, false, "")
		m.notifyChange()
	}
}

func isValidPlatformAuthCookie(platformID, name, val string) bool {
	val = strings.TrimSpace(val)
	if len(val) < 16 {
		return false
	}
	ln := strings.ToLower(strings.TrimSpace(name))
	// Muse 平台仅认真实登录成功后的会话 Cookie（严格排除登录页预置的 hatch_native_auth_state / _csrf / _temp / _device 及 one_tap）
	if strings.EqualFold(strings.TrimSpace(platformID), "muse") {
		return ln == "hatch_sess" || ln == "hatch_gw" || ln == "hatch_vml"
	}

	// 通用平台严格排除登录前 OAuth / CSRF / 临时态 / 设备指纹 / 访客追踪 Cookie
	denySubstrings := []string{
		"hatch_native_auth", "one_tap", "onetap", "csrf", "xsrf",
		"oauth", "pkce", "state", "nonce", "verifier", "challenge",
		"_temp", "temp_", "device", "pending", "preauth", "callback",
		"redirect", "guest", "anon", "cf_clearance", "__cf_bm", "_cfuvid",
		"_ga", "_gid", "_fbp", "_fbc", "datr", "intercom", "amplitude",
	}
	for _, bad := range denySubstrings {
		if strings.Contains(ln, bad) {
			return false
		}
	}
	exactOrContains := []string{
		"session_token", "session-token", "sessionid", "session_id",
		"cue_session_id", "sessionkey", "sk-ant-sid", "__secure-1psid",
		"hatch_sess", "access_token", "id_token", "auth_token", "usertoken",
		"c_user", "sso", "jwt",
	}
	for _, h := range exactOrContains {
		if ln == h || strings.Contains(ln, h) {
			return true
		}
	}
	return ln == "sid" || ln == "ssid" || ln == "xs"
}

func parseCookieDomainList(csvDomains, fallbackURL string) []string {
	var out []string
	seen := map[string]bool{}
	for _, seg := range strings.Split(csvDomains, ",") {
		d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(seg), "."))
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if u, err := url.Parse(fallbackURL); err == nil && u.Hostname() != "" {
		h := strings.ToLower(u.Hostname())
		parts := strings.Split(h, ".")
		if len(parts) >= 2 {
			root := parts[len(parts)-2] + "." + parts[len(parts)-1]
			if !seen[root] {
				out = append(out, root)
			}
		} else if !seen[h] {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		out = []string{"muse.ai"}
	}
	return out
}

func domainMatchesList(cookieDom string, allowed []string) bool {
	cd := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cookieDom), "."))
	for _, a := range allowed {
		if cd == a || strings.HasSuffix(cd, "."+a) {
			return true
		}
	}
	return false
}

func (m *Manager) RefreshProxyBridge(accountID int64, reloadPage bool) {
	acc, err := m.st.GetAccount(accountID)
	if err != nil {
		return
	}
	m.mu.RLock()
	s := m.sessions[accountID]
	m.mu.RUnlock()
	if s == nil || s.Bridge == nil {
		return
	}

	cfg := m.st.GetGlobalSettings()
	hasBoundProxy := acc.ProxyID > 0 && acc.ProxyMode != store.ProxyModeDirect
	requireProxy := cfg.StrictProxyAntiLeak && hasBoundProxy
	var pItem store.ProxyItem
	if hasBoundProxy {
		if p, err := m.st.GetProxy(acc.ProxyID); err == nil {
			pItem = *p
		}
	}
	s.Bridge.UpdateUpstreamWithPolicy(pItem, acc.SessionSeed, requireProxy)
	m.RefreshAccountFingerprint(accountID)
	m.maybeEnrichAccountGeoAsync(*acc)
	if reloadPage && s.WebView != nil {
		s.WebView.Page().Reload()
	}
}

func (m *Manager) ReloadPage(accountID int64) {
	if s := m.GetSession(accountID); s != nil && s.WebView != nil {
		s.WebView.Page().Reload()
	}
}

func (m *Manager) GoBack(accountID int64) {
	if s := m.GetSession(accountID); s != nil && s.WebView != nil {
		s.WebView.Page().GoBack()
	}
}

func (m *Manager) InjectCookiesNow(accountID int64, rawCookie string) (int, error) {
	acc, err := m.st.GetAccount(accountID)
	if err != nil {
		return 0, err
	}
	plat, _ := m.st.GetPlatform(acc.PlatformID)
	entryURL := "https://muse.ai/"
	var domains []string
	if plat != nil {
		entryURL = plat.EntryURL
		domains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
	} else {
		domains = []string{"muse.ai", "meta.ai", "metaaivm.com", "auth.meta.com"}
	}

	entries := ParseCookiesFlexible(rawCookie, domains)
	if len(entries) == 0 {
		return 0, errors.New("未识别到有效的 Cookie 内容")
	}
	s := m.GetSession(accountID)
	if s == nil || s.Session == nil {
		return len(entries), nil
	}
	applied := ApplyEntriesToSession(s.Session, entries)
	if applied == 0 {
		return 0, errors.New("Cookie 格式校验未通过")
	}
	_ = m.st.MarkAccountOpened(accountID, true)
	_ = m.st.UpdateAccountAuthStatus(accountID, store.AuthAuthenticated, "", "")
	if s.WebView != nil {
		_ = s.WebView.Page().LoadURL(entryURL)
	}
	return applied, nil
}

func (m *Manager) ExportCookiesJSON(accountID int64) (string, int, error) {
	s := m.GetSession(accountID)
	if s == nil || s.Session == nil {
		return "", 0, errors.New("请先点击左侧账号加载环境后再导出 Cookie")
	}
	acc, err := m.st.GetAccount(accountID)
	if err != nil {
		return "", 0, err
	}
	plat, _ := m.st.GetPlatform(acc.PlatformID)
	var domains []string
	if plat != nil {
		domains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
	} else {
		domains = parseCookieDomainList("", s.EntryURL)
	}

	all, err := s.Session.Cookies.List(mygo.CookieFilter{})
	if err != nil {
		return "", 0, err
	}
	var out []CookieEntry
	for _, c := range all {
		if !domainMatchesList(c.Domain, domains) {
			continue
		}
		var exp float64
		if !c.Expires.IsZero() {
			exp = float64(c.Expires.Unix())
		}
		out = append(out, CookieEntry{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Secure:   c.Secure,
			HttpOnly: c.HTTPOnly,
			SameSite: string(c.SameSite),
			Expires:  exp,
		})
	}
	if len(out) == 0 {
		return "", 0, errors.New("当前环境暂无该平台的登录 Cookie")
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return "", 0, err
	}
	return string(b), len(out), nil
}

func (m *Manager) ClearAccountSiteData(accountID int64) error {
	m.cancelAutoLogin(accountID)
	_ = m.st.ResetAccountAuthStatus(accountID)
	s := m.GetSession(accountID)
	if s == nil || s.Session == nil {
		m.notifyChange()
		return nil
	}
	if err := s.Session.ClearData(mygo.SiteDataAll); err != nil {
		return err
	}
	if s.WebView != nil && s.EntryURL != "" {
		_ = s.WebView.Page().LoadURL(s.EntryURL)
	}
	m.notifyChange()
	return nil
}

// ArchiveAccountSession 归档账号时无损保存最新 Cookie 并将会话挂起休眠（绝不退出登录、绝不清除环境，还原时零重登直接继续对话）
func (m *Manager) ArchiveAccountSession(accountID int64) {
	m.cancelAutoLogin(accountID)
	m.mu.Lock()
	s := m.sessions[accountID]
	if s != nil {
		s.Suspended = true
	}
	if m.keepAccID == accountID {
		m.keepAccID = 0
	}
	m.mu.Unlock()
	if s == nil {
		return
	}
	m.snapshotSessionCookiesBestEffort(s)
	if s.WebView != nil {
		s.WebView.Page().Suspend(nil)
	}
	m.notifyChange()
}

// ResumeAccountSession 还原已归档会话时立即唤醒已有内存视图（若曾重启则由持久磁盘环境+Cookie备份无缝直通）
func (m *Manager) ResumeAccountSession(accountID int64) {
	m.mu.Lock()
	s := m.sessions[accountID]
	var wv *mygo.WebView
	if s != nil && s.Suspended {
		s.Suspended = false
		s.LastAccessAt = time.Now()
		wv = s.WebView
	}
	m.mu.Unlock()
	if wv != nil {
		wv.Page().Resume()
	}
	m.notifyChange()
}

func (m *Manager) snapshotSessionCookiesBestEffort(s *AccountSession) {
	if s == nil || s.Session == nil || s.AccountID <= 0 {
		return
	}
	acc, err := m.st.GetAccount(s.AccountID)
	if err != nil || acc == nil || acc.AuthState != store.AuthAuthenticated {
		return
	}
	plat, _ := m.st.GetPlatform(acc.PlatformID)
	var domains []string
	if plat != nil {
		domains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
	} else {
		domains = parseCookieDomainList("", s.EntryURL)
	}
	if !hasValidPlatformCookieInSession(acc.PlatformID, s.Session, domains) {
		return
	}
	if snap := m.exportPlatformCookiesJSON(s, domains); snap != "" {
		_ = m.st.UpdateAccountCookiesBackup(s.AccountID, snap)
	}
}

func (m *Manager) CloseAccount(accountID int64) {
	m.cancelAutoLogin(accountID)
	m.mu.Lock()
	s := m.sessions[accountID]
	delete(m.sessions, accountID)
	delete(m.lastSyncAt, accountID)
	delete(m.lastQuotaAt, accountID)
	for pid, pinned := range m.pinnedByPlat {
		if pinned == accountID {
			delete(m.pinnedByPlat, pid)
		}
	}
	m.mu.Unlock()
	if s == nil {
		return
	}
	m.snapshotSessionCookiesBestEffort(s)
	if s.WebView != nil {
		s.WebView.Destroy()
	}
	m.notifyChange()
}

// DestroyAccountBridge 彻底删除账号时关闭其专属本地代理网桥
func (m *Manager) DestroyAccountBridge(envUID string) {
	if envUID == "" {
		return
	}
	m.mu.Lock()
	b := m.bridges[envUID]
	delete(m.bridges, envUID)
	m.mu.Unlock()
	if b != nil {
		_ = b.Close()
	}
}

func (m *Manager) StopAll() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.mu.Lock()
	for id, cancel := range m.loginCancels {
		if cancel != nil {
			cancel()
		}
		delete(m.loginCancels, id)
	}
	all := make([]*AccountSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.sessions = make(map[int64]*AccountSession)
	bridges := make([]*proxy.EnvBridge, 0, len(m.bridges))
	for _, b := range m.bridges {
		bridges = append(bridges, b)
	}
	m.bridges = make(map[string]*proxy.EnvBridge)
	m.mu.Unlock()

	for _, s := range all {
		if s.WebView != nil {
			s.WebView.Destroy()
		}
	}
	for _, b := range bridges {
		if b != nil {
			_ = b.Close()
		}
	}
}

func (m *Manager) notifyChange() {
	if m.onChange != nil {
		m.onChange()
	}
}

func ApplyCookiesToSession(sess *mygo.Session, raw string, defaultDomains []string) int {
	return ApplyEntriesToSession(sess, ParseCookiesFlexible(raw, defaultDomains))
}

func ApplyEntriesToSession(sess *mygo.Session, entries []CookieEntry) int {
	applied := 0
	for _, e := range entries {
		name := strings.TrimSpace(e.Name)
		val := strings.TrimSpace(e.Value)
		if name == "" || strings.ContainsAny(name, ";=") || strings.Contains(val, ";") {
			continue
		}
		dom := strings.TrimSpace(e.Domain)
		if dom == "" {
			dom = ".muse.ai"
		}
		path := strings.TrimSpace(e.Path)
		if path == "" || !strings.HasPrefix(path, "/") {
			path = "/"
		}
		secure := e.Secure
		if strings.HasPrefix(name, "__Host-") {
			secure = true
			path = "/"
			dom = strings.TrimPrefix(dom, ".")
		} else if strings.HasPrefix(name, "__Secure-") {
			secure = true
		}

		var exp time.Time
		if e.Expires > 100000 {
			exp = time.Unix(int64(e.Expires), 0).UTC()
		}
		err := sess.Cookies.Set(mygo.Cookie{
			Name:     name,
			Value:    val,
			Domain:   dom,
			Path:     path,
			Expires:  exp,
			Secure:   secure,
			HTTPOnly: e.HttpOnly,
			SameSite: mygo.CookieSameSite(e.SameSite),
		})
		if err == nil {
			applied++
		}
	}
	return applied
}

func ParseCookiesFlexible(raw string, defaultDomains []string) []CookieEntry {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if len(defaultDomains) == 0 {
		defaultDomains = []string{"muse.ai"}
	}
	primaryDom := "." + strings.TrimPrefix(defaultDomains[0], ".")

	if strings.HasPrefix(raw, "[") {
		var arr []CookieEntry
		if err := json.Unmarshal([]byte(raw), &arr); err == nil && len(arr) > 0 {
			var out []CookieEntry
			for _, c := range arr {
				if strings.TrimSpace(c.Name) == "" {
					continue
				}
				if c.Domain == "" {
					c.Domain = primaryDom
				}
				if c.Path == "" {
					c.Path = "/"
				}
				out = append(out, c)
			}
			return out
		}
	}
	if strings.Contains(raw, "\t") {
		var out []CookieEntry
		for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			cols := strings.Split(line, "\t")
			if len(cols) >= 7 {
				exp, _ := strconv.ParseFloat(cols[4], 64)
				out = append(out, CookieEntry{
					Domain:  cols[0],
					Path:    cols[2],
					Secure:  strings.EqualFold(cols[3], "TRUE"),
					Expires: exp,
					Name:    cols[5],
					Value:   cols[6],
				})
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	raw = strings.TrimPrefix(raw, "Cookie:")
	raw = strings.TrimPrefix(raw, "cookie:")
	var out []CookieEntry
	for _, seg := range strings.Split(raw, ";") {
		seg = strings.TrimSpace(seg)
		eq := strings.Index(seg, "=")
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(seg[:eq])
		v := strings.TrimSpace(seg[eq+1:])
		if k == "" {
			continue
		}
		for _, d := range defaultDomains {
			dom := "." + strings.TrimPrefix(d, ".")
			out = append(out, CookieEntry{
				Name:   k,
				Value:  v,
				Domain: dom,
				Path:   "/",
				Secure: true,
			})
		}
	}
	return out
}
