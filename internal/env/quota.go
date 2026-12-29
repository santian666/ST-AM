package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fymuse/internal/store"
)

var cstZone = time.FixedZone("CST", 8*3600)

type rawQuotaState struct {
	Inflight  bool            `json:"inflight"`
	UpdatedAt int64           `json:"updatedAt"`
	Seq       int             `json:"seq"`
	Err       string          `json:"err"`
	Detail    *rawQuotaDetail `json:"detail"`
}

type rawQuotaDetail struct {
	PlanLabel    string  `json:"planLabel"`
	PlanValue    string  `json:"planValue"`
	PlanSubtext  string  `json:"planSubtext"`
	UsedPercent  int     `json:"usedPercent"`
	QuotaStatus  string  `json:"quotaStatus"`
	ResetsAtUnix int64   `json:"resetsAtUnix"`
	ExtraValue   string  `json:"extraValue"`
	TopupBalance float64 `json:"topupBalance"`
	TopupTotal   float64 `json:"topupTotal"`
}

// IsQuotaRefreshing 返回指定账号是否正在刷新使用额度
func (m *Manager) IsQuotaRefreshing(accountID int64) bool {
	m.mu.RLock()
	busy := m.quotaBusy[accountID]
	m.mu.RUnlock()
	return busy
}

func (m *Manager) setQuotaRefreshing(accountID int64, busy bool) {
	m.mu.Lock()
	if busy {
		m.quotaBusy[accountID] = true
	} else {
		delete(m.quotaBusy, accountID)
	}
	m.mu.Unlock()
	m.notifyChange()
}

// installQuotaHook 在页面 DOM 就绪时第一时间注入 Turbopack 模块钩子与 fetch 响应拦截器
func (m *Manager) installQuotaHook(accountID int64) {
	s := m.GetSession(accountID)
	if s == nil || s.WebView == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = s.WebView.Page().EvalContext(ctx, jsInstallQuotaHooks)
}

func (m *Manager) onPageFinishedQuotaSync(accountID int64) {
	m.installQuotaHook(accountID)
	time.Sleep(1800 * time.Millisecond)
	if m.GetAutoLoginProgress(accountID).Active {
		return
	}
	acc, err := m.st.GetAccount(accountID)
	if err != nil || acc == nil || acc.Archived || acc.AuthState != store.AuthAuthenticated {
		return
	}
	m.mu.RLock()
	last := m.lastQuotaAt[accountID]
	m.mu.RUnlock()
	if time.Since(last) < 45*time.Second && acc.QuotaUpdatedAt > 0 {
		// 仅轻量读取页面内被动拦截到的最新额度快照
		_ = m.harvestPassiveQuota(accountID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	_, _ = m.SyncAccountQuota(ctx, accountID, false)
}

// liveQuotaLoop 后台轻量巡检当前打开的对话视图，实时捕获对话过程中被动拦截到的额度变化与耗尽状态
func (m *Manager) liveQuotaLoop() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			cfg := m.st.GetGlobalSettings()
			keepID := m.lastKeepID()
			m.rebalanceMemoryTargets(keepID, cfg.LowSpecMode)
			if keepID <= 0 || m.GetAutoLoginProgress(keepID).Active {
				continue
			}
			s := m.GetSession(keepID)
			if s == nil || s.WebView == nil || s.Loading {
				continue
			}
			acc, err := m.st.GetAccount(keepID)
			if err != nil || acc == nil || acc.Archived || acc.AuthState != store.AuthAuthenticated {
				continue
			}
			// 优先零网络开销读取页面被动捕获的额度；超过 2 分钟未刷新时静默触发一次后台同步
			if !m.harvestPassiveQuota(keepID) {
				m.mu.RLock()
				last := m.lastQuotaAt[keepID]
				m.mu.RUnlock()
				if time.Since(last) > 120*time.Second {
					go func(id int64) {
						ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
						defer cancel()
						_, _ = m.SyncAccountQuota(ctx, id, false)
					}(keepID)
				}
			}
		}
	}
}

func (m *Manager) harvestPassiveQuota(accountID int64) bool {
	s := m.GetSession(accountID)
	if s == nil || s.WebView == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	st, ok := evalQuotaState(ctx, s)
	if !ok || st.Detail == nil || st.UpdatedAt <= 0 {
		return false
	}
	acc, err := m.st.GetAccount(accountID)
	if err != nil || acc == nil {
		return false
	}
	// 若 JS 捕获时间比数据库更新时间更新，则同步落盘
	if st.UpdatedAt/1000 <= acc.QuotaUpdatedAt && acc.QuotaSummary != "" {
		return false
	}
	m.persistQuotaDetail(accountID, *acc, st.Detail)
	return true
}

// SyncAccountQuota 主动在指定账号的独立浏览器会话内采集最新使用额度并落盘
func (m *Manager) SyncAccountQuota(ctx context.Context, accountID int64, force bool) (string, error) {
	acc, err := m.st.GetAccount(accountID)
	if err != nil || acc == nil {
		return "", fmt.Errorf("未找到账号 #%d", accountID)
	}
	if acc.AuthState != store.AuthAuthenticated {
		return "", errors.New("账号尚未登录，无法查询额度")
	}

	m.mu.Lock()
	if m.quotaBusy[accountID] {
		m.mu.Unlock()
		return acc.QuotaSummary, nil
	}
	m.quotaBusy[accountID] = true
	m.lastQuotaAt[accountID] = time.Now()
	m.mu.Unlock()
	m.notifyProgress()
	defer m.setQuotaRefreshing(accountID, false)

	s := m.GetSession(accountID)
	if s == nil || s.WebView == nil {
		if !force {
			return acc.QuotaSummary, nil
		}
		var ensureErr error
		s, ensureErr = m.ensureSessionSync(accountID)
		if ensureErr != nil || s == nil || s.WebView == nil {
			if ensureErr != nil {
				return "", ensureErr
			}
			return "", errors.New("浏览器会话未就绪")
		}
	}
	// 确保首屏脚本与 Turbopack 运行时已水合（已就绪页面毫秒级直通，高延迟代理自动等待就绪）
	if !m.waitPageInteractive(ctx, s, 16*time.Second) {
		return "", errors.New("等待页面脚本加载超时")
	}

	evalCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	_, _ = s.WebView.Page().EvalContext(evalCtx, jsInstallQuotaHooks)
	forceArg := "false"
	if force {
		forceArg = "true"
	}
	_, _ = s.WebView.Page().EvalContext(evalCtx, fmt.Sprintf(`window.__stStartQuotaFetch && window.__stStartQuotaFetch(%s)`, forceArg))
	cancel()

	// 轮询 JS 异步采集结果（避免依赖 WebView2 ExecuteScript Promise 行为，兼容 2000ms+ 静态代理延迟）
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		pCtx, pCancel := context.WithTimeout(ctx, 2*time.Second)
		st, ok := evalQuotaState(pCtx, s)
		pCancel()
		if ok && !st.Inflight {
			if st.Detail != nil {
				summary := m.persistQuotaDetail(accountID, *acc, st.Detail)
				return summary, nil
			}
			if st.Err != "" {
				return "", errors.New(st.Err)
			}
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(420 * time.Millisecond):
		}
	}
	return "", errors.New("暂未获取到该账号的额度返回，请确认页面已正常加载")
}

// RefreshAccountsQuota 批量并发刷新一组已登录账号的使用额度，完成后自动按最大保活数回收多余后台视图
func (m *Manager) RefreshAccountsQuota(ids []int64, onDone func(okCnt, depletedCnt int)) {
	go func() {
		var targets []int64
		for _, id := range ids {
			acc, err := m.st.GetAccount(id)
			if err == nil && acc != nil && acc.AuthState == store.AuthAuthenticated {
				targets = append(targets, id)
			}
		}
		if len(targets) == 0 {
			if onDone != nil {
				onDone(0, 0)
			}
			return
		}

		var (
			wg          sync.WaitGroup
			cntMu       sync.Mutex
			okCnt       int
			depletedCnt int
		)
		for _, id := range targets {
			id := id
			wg.Add(1)
			m.quotaSem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-m.quotaSem }()
				ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
				defer cancel()
				if _, err := m.SyncAccountQuota(ctx, id, true); err == nil {
					acc, _ := m.st.GetAccount(id)
					cntMu.Lock()
					okCnt++
					if acc != nil && acc.IsQuotaDepleted() {
						depletedCnt++
					}
					cntMu.Unlock()
				}
			}()
		}
		wg.Wait()

		cfg := m.st.GetGlobalSettings()
		m.enforceWarmLimit(m.lastKeepID(), cfg.MaxWarmViews)
		m.notifyChange()
		if onDone != nil {
			onDone(okCnt, depletedCnt)
		}
	}()
}

func (m *Manager) waitPageInteractive(ctx context.Context, s *AccountSession, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil || s == nil || s.WebView == nil {
			return false
		}
		eCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
		val, err := s.WebView.Page().EvalContext(eCtx, `(function(){
			if (!document || document.readyState === 'loading') return '';
			if ((location.hostname || '').endsWith('muse.ai')) {
				var tp = globalThis.TURBOPACK;
				return (tp && !Array.isArray(tp) && typeof tp.push === 'function') ? 'ready' : '';
			}
			return document.readyState === 'complete' ? 'ready' : '';
		})()`)
		cancel()
		if err == nil {
			if str, ok := val.(string); ok && str == "ready" {
				time.Sleep(600 * time.Millisecond)
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false
}

func evalQuotaState(ctx context.Context, s *AccountSession) (rawQuotaState, bool) {
	var out rawQuotaState
	if s == nil || s.WebView == nil {
		return out, false
	}
	val, err := s.WebView.Page().EvalContext(ctx, `window.__stQuotaState ? JSON.stringify(window.__stQuotaState) : ""`)
	if err != nil {
		return out, false
	}
	raw, ok := val.(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return out, false
	}
	if json.Unmarshal([]byte(raw), &out) != nil {
		return out, false
	}
	return out, true
}

func (m *Manager) persistQuotaDetail(accountID int64, prev store.AccountEnv, d *rawQuotaDetail) string {
	summary, plan, usedPct, state, resetText, extraText := normalizeQuotaDetail(d)
	if summary == "" {
		return prev.QuotaSummary
	}
	_ = m.st.UpdateAccountQuotaDetail(accountID, summary, plan, usedPct, state, resetText, extraText)
	m.notifyChange()
	return summary
}

func localizePlanLabel(raw string) string {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "free", "free plan", "free tier", "basic":
		return "免费版"
	case "paid", "paid plan", "subscription":
		return "订阅版"
	case "complimentary", "trial":
		return "赠送版"
	default:
		return s
	}
}

func normalizeQuotaDetail(d *rawQuotaDetail) (summary, plan string, usedPct int, state, resetText, extraText string) {
	if d == nil {
		return "", "", -1, store.QuotaStateUnknown, "", ""
	}
	plan = localizePlanLabel(d.PlanLabel)
	extraText = store.LocalizeExtraQuotaText(d.ExtraValue)
	usedPct = d.UsedPercent
	if usedPct < -1 {
		usedPct = -1
	}
	if usedPct > 100 {
		usedPct = 100
	}

	qStatus := strings.ToUpper(strings.TrimSpace(d.QuotaStatus))
	hasTopupLeft := d.TopupTotal > 0 && d.TopupBalance > 0

	switch {
	case qStatus == "UNLIMITED":
		state = store.QuotaStateUnlimited
		usedPct = 0
		summary = "无限额度"
	case qStatus == "DEPLETED" || (usedPct >= 100 && !hasTopupLeft):
		state = store.QuotaStateDepleted
		usedPct = 100
		summary = "已用尽"
	case qStatus == "LOW" || (usedPct >= 80 && usedPct < 100):
		state = store.QuotaStateLow
		if usedPct >= 0 {
			summary = fmt.Sprintf("已用 %d%%", usedPct)
		} else {
			summary = "额度偏低"
		}
	case usedPct >= 0:
		state = store.QuotaStateNormal
		summary = fmt.Sprintf("已用 %d%%", usedPct)
	default:
		state = store.QuotaStateNormal
		val := strings.TrimSpace(d.PlanValue)
		if val != "" {
			summary = val
		} else if plan != "" {
			summary = plan
		} else {
			summary = "额度正常"
		}
	}

	if d.ResetsAtUnix > 1_000_000_000 {
		ts := d.ResetsAtUnix
		if ts > 100_000_000_000 {
			ts = ts / 1000
		}
		resetText = formatResetCountdown(ts)
	}
	if resetText == "" {
		resetText = strings.TrimSpace(d.PlanSubtext)
	}
	return summary, plan, usedPct, state, resetText, extraText
}

func formatResetCountdown(unixSec int64) string {
	target := time.Unix(unixSec, 0).In(cstZone)
	diff := time.Until(target)
	switch {
	case diff <= 0:
		return "即将重置"
	case diff < time.Hour:
		mins := int(diff.Minutes())
		if mins < 1 {
			mins = 1
		}
		return fmt.Sprintf("约 %d 分钟后重置", mins)
	case diff < 48*time.Hour:
		hrs := int((diff + 30*time.Minute) / time.Hour)
		if hrs < 1 {
			hrs = 1
		}
		return fmt.Sprintf("约 %d 小时后重置", hrs)
	default:
		return fmt.Sprintf("%d月%d日 %02d:%02d 重置", int(target.Month()), target.Day(), target.Hour(), target.Minute())
	}
}

const jsInstallQuotaHooks = `(function(){
	function hideProp(obj, prop, val) {
		try {
			Object.defineProperty(obj, prop, {
				value: val,
				writable: true,
				configurable: true,
				enumerable: false
			});
		} catch (_) {
			obj[prop] = val;
		}
	}
	if (window.__stQuotaBooted) return 'already';
	hideProp(window, '__stQuotaBooted', true);
	if (!window.__stQuotaState) {
		hideProp(window, '__stQuotaState', { inflight: false, updatedAt: 0, seq: 0, err: '', detail: null });
	}

	var origFetch = typeof window.fetch === 'function' ? window.fetch.bind(window) : null;

	function saveQuotaDetail(mapped) {
		if (!mapped) return;
		var prev = window.__stQuotaState || { seq: 0 };
		window.__stQuotaState = {
			inflight: false,
			updatedAt: Date.now(),
			seq: (prev.seq || 0) + 1,
			err: '',
			detail: mapped
		};
	}

	function mapMuseOrGenericSub(node) {
		if (!node || typeof node !== 'object') return null;
		// Hark /api/billing/summary 兼容
		if (typeof node.creditsRemaining === 'number' && typeof node.creditsAllocation === 'number' && node.creditsAllocation > 0) {
			var usedH = Math.max(0, Math.min(100, Math.round(((node.creditsAllocation - node.creditsRemaining) / node.creditsAllocation) * 100)));
			var stH = node.creditsRemaining <= 0 ? 'DEPLETED' : (usedH >= 85 ? 'LOW' : 'OK');
			return {
				planLabel: String(node.planName || node.tier || '基础额度'),
				planValue: stH === 'DEPLETED' ? '已用尽' : ('已用 ' + usedH + '%'),
				planSubtext: '',
				usedPercent: usedH,
				quotaStatus: stH,
				resetsAtUnix: 0,
				extraValue: '',
				topupBalance: 0,
				topupTotal: 0
			};
		}

		var s = (node.subscription && typeof node.subscription === 'object' && node.subscription.usage)
			? node.subscription
			: node;
		var u = s && s.usage;
		if (!u || typeof u !== 'object') return null;
		if (!('state' in u) && !('percentUsed' in u) && !('percent_used' in u) && !('quotaStatus' in u) && !('quota_status' in u)) {
			return null;
		}
		var subType = s.subscriptionType || s.subscription_type || '';
		var tierName = (s.tier && typeof s.tier.name === 'string' && s.tier.name.trim()) || '';
		var planLabel = (typeof s.usageRowLabel === 'string' && s.usageRowLabel.trim())
			|| (typeof s.usage_row_label === 'string' && s.usage_row_label.trim())
			|| tierName
			|| (subType === 'PAID' ? '订阅版' : subType === 'COMPLIMENTARY' ? '赠送版' : subType === 'FREE' ? '免费版' : '基础额度');

		var rawPct = typeof u.percentUsed === 'number' ? u.percentUsed : u.percent_used;
		var qStatus = String(u.quotaStatus || u.quota_status || '').toUpperCase();
		var usedPct = -1;
		if (u.state === 'UNLIMITED') {
			qStatus = 'UNLIMITED';
			usedPct = 0;
		} else if (typeof rawPct === 'number' && Number.isFinite(rawPct)) {
			usedPct = Math.max(0, Math.min(100, Math.round(rawPct)));
			if (!qStatus) {
				qStatus = usedPct >= 100 ? 'DEPLETED' : (usedPct >= 85 ? 'LOW' : 'OK');
			}
		} else if (qStatus === 'DEPLETED') {
			usedPct = 100;
		}

		var rawVal = (typeof s.usageRowValueLabel === 'string' && s.usageRowValueLabel.trim())
			|| (typeof s.usage_row_value_label === 'string' && s.usage_row_value_label.trim())
			|| '';
		var planValue = rawVal
			|| (qStatus === 'UNLIMITED' ? '无限额度'
				: qStatus === 'DEPLETED' ? '已用尽'
				: usedPct >= 0 ? ('已用 ' + usedPct + '%')
				: qStatus === 'LOW' ? '额度偏低' : '额度充足');

		var planSubtext = (typeof s.statusSubtitle === 'string' && s.statusSubtitle.trim())
			|| (typeof s.status_subtitle === 'string' && s.status_subtitle.trim())
			|| (typeof s.usageRowFooter === 'string' && s.usageRowFooter.trim())
			|| (typeof s.usage_row_footer === 'string' && s.usage_row_footer.trim())
			|| '';

		var rawReset = (u.resetsAt !== undefined && u.resetsAt !== null) ? u.resetsAt : u.resets_at;
		var resetsUnix = 0;
		if (typeof rawReset === 'number' && rawReset > 1000000000) {
			resetsUnix = rawReset > 100000000000 ? Math.floor(rawReset / 1000) : Math.floor(rawReset);
		} else if (typeof rawReset === 'string' && rawReset.trim()) {
			var parsedMs = Date.parse(rawReset);
			if (!Number.isNaN(parsedMs) && parsedMs > 1000000000000) {
				resetsUnix = Math.floor(parsedMs / 1000);
			}
		}

		var topupVal = (typeof s.topupRowValueLabel === 'string' && s.topupRowValueLabel.trim())
			|| (typeof s.topup_row_value_label === 'string' && s.topup_row_value_label.trim())
			|| '';
		var topupBal = typeof s.topupBalance === 'number' ? s.topupBalance : (typeof s.topup_balance === 'number' ? s.topup_balance : 0);
		var topupTot = typeof s.topupTotal === 'number' ? s.topupTotal : (typeof s.topup_total === 'number' ? s.topup_total : 0);
		var extraValue = '';
		if (topupVal) {
			extraValue = topupVal;
		} else if (topupTot > 0) {
			var exPct = Math.max(0, Math.min(100, Math.round(((topupTot - topupBal) / topupTot) * 100)));
			extraValue = '额外额度 已用 ' + exPct + '%';
		}

		return {
			planLabel: planLabel,
			planValue: planValue,
			planSubtext: planSubtext,
			usedPercent: usedPct,
			quotaStatus: qStatus || 'OK',
			resetsAtUnix: resetsUnix,
			extraValue: extraValue,
			topupBalance: topupBal,
			topupTotal: topupTot
		};
	}

	function deepFindSub(node, depth) {
		if (!node || typeof node !== 'object' || depth > 5) return null;
		var direct = mapMuseOrGenericSub(node);
		if (direct) return direct;
		if (Array.isArray(node)) {
			for (var i = 0; i < node.length && i < 30; i++) {
				var found = deepFindSub(node[i], depth + 1);
				if (found) return found;
			}
			return null;
		}
		var keys = Object.keys(node);
		for (var k = 0; k < keys.length && k < 40; k++) {
			var val = node[keys[k]];
			if (val && typeof val === 'object') {
				var f = deepFindSub(val, depth + 1);
				if (f) return f;
			}
		}
		return null;
	}

	function inspectPayloadText(txt) {
		if (!txt || typeof txt !== 'string' || txt.length > 600000) return null;
		if (txt.indexOf('percentUsed') < 0 && txt.indexOf('percent_used') < 0 &&
		    txt.indexOf('quotaStatus') < 0 && txt.indexOf('quota_status') < 0 &&
		    txt.indexOf('creditsRemaining') < 0 && txt.indexOf('usageRowLabel') < 0) {
			return null;
		}
		try {
			var whole = JSON.parse(txt);
			var foundWhole = deepFindSub(whole, 0);
			if (foundWhole) {
				saveQuotaDetail(foundWhole);
				return foundWhole;
			}
		} catch (_) {}

		var lines = txt.split('\n');
		for (var i = 0; i < lines.length; i++) {
			var line = lines[i].trim();
			if (!line) continue;
			var colon = line.indexOf(':');
			var payload = (colon > 0 && colon <= 8) ? line.slice(colon + 1).trim() : line;
			if (!payload || (payload.charAt(0) !== '{' && payload.charAt(0) !== '[')) continue;
			try {
				var obj = JSON.parse(payload);
				var found = deepFindSub(obj, 0);
				if (found) {
					saveQuotaDetail(found);
					return found;
				}
			} catch (_) {}
		}
		return null;
	}

	// 被动拦截页面自身发起的 fetch（隐藏内部标记并伪装原生 fetch 签名，避免污染非枚举属性或触发反爬检测）
	if (origFetch && !window.__stFetchWrapped) {
		hideProp(window, '__stFetchWrapped', true);
		var wrappedFetch = function fetch() {
			var p = origFetch.apply(this, arguments);
			try {
				p.then(function(res) {
					if (!res) return;
					if (res.status === 429) {
						res.clone().text().then(function(t) {
							if (/limit|quota|rate|exceeded|depleted|上限|用尽|次数/i.test(t || '')) {
								saveQuotaDetail({
									planLabel: '对话限额',
									planValue: '已用尽',
									planSubtext: '触发平台速率/额度上限',
									usedPercent: 100,
									quotaStatus: 'DEPLETED',
									resetsAtUnix: 0,
									extraValue: '',
									topupBalance: 0,
									topupTotal: 0
								});
							}
						}).catch(function(){});
						return;
					}
					var ct = (res.headers && res.headers.get('content-type')) || '';
					if (ct.indexOf('json') >= 0 || ct.indexOf('x-component') >= 0 || ct.indexOf('text/plain') >= 0) {
						res.clone().text().then(inspectPayloadText).catch(function(){});
					}
				}).catch(function(){});
			} catch (_) {}
			return p;
		};
		try {
			Object.defineProperty(wrappedFetch, 'toString', {
				value: function toString() { return 'function fetch() { [native code] }'; },
				enumerable: false,
				configurable: true
			});
		} catch (_) {}
		window.fetch = wrappedFetch;
	}

	function inspectFactoryFn(idCandidate, fn) {
		if (typeof fn !== 'function') return;
		var src = '';
		try { src = Function.prototype.toString.call(fn); } catch (_) { return; }
		if (src.indexOf('fetchSubscriptionAction') >= 0) {
			var mAct = src.match(/createServerReference\)\("([0-9a-f]{32,64})"[^)]*"fetchSubscriptionAction"\)/);
			if (mAct) window.__stSubActionId = mAct[1];
			if (typeof idCandidate === 'number' || (typeof idCandidate === 'string' && /^\d+$/.test(idCandidate))) {
				window.__stSubModId = Number(idCandidate);
			}
		}
		if (src.indexOf('preloadHatchSettingsData') >= 0) {
			var mPre = src.match(/\.A\((\d+)\)\.then\(\(\{preloadHatchSettingsData\b/);
			if (mPre) window.__stPreloadModId = parseInt(mPre[1], 10);
		}
	}

	function scanTpChunk(chunk) {
		if (!Array.isArray(chunk)) return;
		for (var i = 0; i < chunk.length; i++) {
			var item = chunk[i];
			if (Array.isArray(item)) {
				scanTpChunk(item);
				continue;
			}
			if (typeof item === 'function') {
				var prevId = i > 0 ? chunk[i - 1] : null;
				inspectFactoryFn(prevId, item);
			} else if (item && typeof item === 'object') {
				var ks = Object.keys(item);
				for (var k = 0; k < ks.length && k < 200; k++) {
					if (typeof item[ks[k]] === 'function') {
						inspectFactoryFn(ks[k], item[ks[k]]);
					}
				}
			}
		}
	}

	if ((location.hostname || '').toLowerCase().endsWith('muse.ai')) {
		try {
			var tpCur = globalThis.TURBOPACK;
			if (Array.isArray(tpCur)) {
				tpCur.forEach(scanTpChunk);
				var origArrPush = tpCur.push;
				tpCur.push = function() {
					for (var a = 0; a < arguments.length; a++) scanTpChunk(arguments[a]);
					return origArrPush.apply(this, arguments);
				};
			} else if (tpCur && typeof tpCur.push === 'function') {
				var origObjPush = tpCur.push.bind(tpCur);
				tpCur.push = function() {
					for (var a = 0; a < arguments.length; a++) scanTpChunk(arguments[a]);
					return origObjPush.apply(this, arguments);
				};
			}
		} catch (_) {}
	}

	function scanDOMQuotaFallback() {
		if (!document || !document.body) return null;
		var hasLogin = !!document.querySelector('input[inputmode="email"], input[autocomplete="one-time-code"], input[type="password"]');
		if (hasLogin) return null;
		var txt = (document.body.innerText || '').slice(0, 10000);
		if (!txt) return null;

		if (/(You've hit the [^\n.]{0,30}limit|You've reached your [^\n.]{0,30}limit|You are out of [^\n.]{0,25}messages|usage limit reached|message limit reached|额度已用尽|额度已用完|今日对话次数已用完|使用次数已达上限|免费额度已用完)/i.test(txt)) {
			var resetM = txt.match(/(resets?\s+(?:in|at)\s+[^\n.]{2,30}|约?\s*\d+\s*(?:小时|分钟|天)后重置|\d+:\d+\s*重置)/i);
			return {
				planLabel: '',
				planValue: '已用尽',
				planSubtext: resetM ? resetM[1].trim() : '',
				usedPercent: 100,
				quotaStatus: 'DEPLETED',
				resetsAtUnix: 0,
				extraValue: '',
				topupBalance: 0,
				topupTotal: 0
			};
		}

		var pctM = txt.match(/(?:已使用|已用)\s*(\d{1,3})\s*%/) || txt.match(/(\d{1,3})\s*%\s*(?:used|已使用|已用)/i);
		if (pctM) {
			var p = Math.max(0, Math.min(100, parseInt(pctM[1], 10)));
			return {
				planLabel: '',
				planValue: p >= 100 ? '已用尽' : ('已用 ' + p + '%'),
				planSubtext: '',
				usedPercent: p,
				quotaStatus: p >= 100 ? 'DEPLETED' : (p >= 85 ? 'LOW' : 'OK'),
				resetsAtUnix: 0,
				extraValue: '',
				topupBalance: 0,
				topupTotal: 0
			};
		}

		var creditM = txt.match(/(\d[\d,]{0,7})\s*(credits|积分|剩余额度|可用点数)/i);
		if (creditM) {
			var num = parseInt(creditM[1].replace(/,/g, ''), 10);
			return {
				planLabel: '',
				planValue: creditM[1] + ' ' + creditM[2],
				planSubtext: '',
				usedPercent: num <= 0 ? 100 : -1,
				quotaStatus: num <= 0 ? 'DEPLETED' : 'OK',
				resetsAtUnix: 0,
				extraValue: '',
				topupBalance: 0,
				topupTotal: 0
			};
		}
		return null;
	}

	hideProp(window, '__stStartQuotaFetch', function(force) {
		var st = window.__stQuotaState;
		if (st.inflight) return 'inflight';
		if (!force && st.detail && st.updatedAt && (Date.now() - st.updatedAt < 45000)) {
			return 'cached';
		}
		st.inflight = true;
		st.err = '';

		(async function() {
			try {
				var host = (location.hostname || '').toLowerCase();
				var fetchFn = origFetch || window.fetch;

				if (host === 'muse.ai' || host.endsWith('.muse.ai')) {
					var tpGlobal = globalThis.TURBOPACK;
					if (tpGlobal && !Array.isArray(tpGlobal) && typeof tpGlobal.push === 'function') {
						if (!window.__stTp) {
							tpGlobal.push(['__st_init__', 999999992, function(ctx) { window.__stTp = ctx; }]);
							tpGlobal.push(['__st_run__', { otherChunks: [], runtimeModuleIds: [999999992] }]);
						}
						var tp = window.__stTp;
						// 若在钩子注入前模块已注册，直接扫描 Turbopack 模块工厂表
						if (tp && !window.__stSubModId) {
							var facMap = tp.m || tp.modules;
							if (facMap && typeof facMap === 'object') {
								var fKeys = Object.keys(facMap);
								for (var fk = 0; fk < fKeys.length; fk++) {
									inspectFactoryFn(fKeys[fk], facMap[fKeys[fk]]);
								}
							}
						}
						if (!window.__stSubModId && !window.__stPreloadModId && !window.__stScriptsScanned && fetchFn) {
							window.__stScriptsScanned = true;
							var scripts = Array.from(document.querySelectorAll('script[src*="/_next/static/"]'));
							for (var si = 0; si < scripts.length; si++) {
								var srcUrl = scripts[si].src;
								if (!srcUrl) continue;
								try {
									var jsTxt = await fetchFn(srcUrl, { cache: 'force-cache' }).then(function(r) { return r.text(); });
									var mPre = jsTxt.match(/\.A\((\d+)\)\.then\(\(\{preloadHatchSettingsData\b/);
									if (mPre) window.__stPreloadModId = parseInt(mPre[1], 10);
									var mAct = jsTxt.match(/createServerReference\)\("([0-9a-f]{32,64})"[^)]*"fetchSubscriptionAction"\)/);
									if (mAct) window.__stSubActionId = mAct[1];
									if (window.__stPreloadModId && window.__stSubActionId) break;
								} catch (_) {}
							}
						}
						if (tp && !window.__stSubModId && window.__stPreloadModId && typeof tp.A === 'function') {
							await tp.A(window.__stPreloadModId).catch(function(){});
							var facMap2 = tp.m || tp.modules;
							if (!window.__stSubModId && facMap2 && typeof facMap2 === 'object') {
								var fKeys2 = Object.keys(facMap2);
								for (var fk2 = 0; fk2 < fKeys2.length; fk2++) {
									inspectFactoryFn(fKeys2[fk2], facMap2[fKeys2[fk2]]);
								}
							}
						}
						// 通道 1：直接调用 Turbopack 已加载的 fetchSubscriptionAction 模块
						if (tp && window.__stSubModId && typeof tp.i === 'function') {
							try {
								var mod = tp.i(window.__stSubModId);
								var fn = mod && (mod.f || mod.fetchSubscriptionAction || mod.default || Object.values(mod).find(function(x) { return typeof x === 'function'; }));
								if (typeof fn === 'function') {
									var res1 = await fn({ includeAgreement: true });
									var mapped1 = deepFindSub(res1, 0);
									if (mapped1) {
										saveQuotaDetail(mapped1);
										return;
									}
								}
							} catch (_) {}
						}
						// 通道 2：通过 Next.js Turbopack 内部 callServer 执行 Server Action
						var aid = window.__stSubActionId || '40e0249eeae158685b6a8d0c3b203f53dd4f2c7d63';
						if (tp && tp.c && typeof tp.c.values === 'function' && aid) {
							var callServerFn = null;
							for (var cm of tp.c.values()) {
								if (cm && cm.exports && typeof cm.exports.callServer === 'function') {
									callServerFn = cm.exports.callServer;
									break;
								}
							}
							if (callServerFn) {
								try {
									var res2 = await callServerFn(aid, [{ includeAgreement: true }]);
									var mapped2 = deepFindSub(res2, 0);
									if (mapped2) {
										saveQuotaDetail(mapped2);
										return;
									}
								} catch (_) {}
							}
						}
						// 通道 3：同源浏览器环境 RSC Next-Action POST 兜底
						if (fetchFn && aid) {
							try {
								var r3 = await fetchFn('/', {
									method: 'POST',
									credentials: 'same-origin',
									headers: {
										'Accept': 'text/x-component',
										'Content-Type': 'text/plain;charset=UTF-8',
										'Next-Action': aid
									},
									body: '[{"includeAgreement":true}]'
								});
								if (r3 && r3.ok) {
									var t3 = await r3.text();
									var mapped3 = inspectPayloadText(t3);
									if (mapped3) return;
								}
							} catch (_) {}
						}
					}
				} else if (host === 'app.hark.com' || host.endsWith('.hark.com')) {
					if (fetchFn) {
						var rh = await fetchFn('/api/billing/summary', { credentials: 'include', headers: { Accept: 'application/json' } });
						if (rh && rh.ok) {
							var jh = await rh.json();
							var mh = mapMuseOrGenericSub(jh);
							if (mh) {
								saveQuotaDetail(mh);
								return;
							}
						}
					}
				}

				// 通用平台 DOM 额度 / 耗尽横幅兜底识别
				var domMapped = scanDOMQuotaFallback();
				if (domMapped) {
					saveQuotaDetail(domMapped);
					return;
				}
				window.__stQuotaState.err = '未检测到可解析的额度数据';
			} catch (e) {
				window.__stQuotaState.err = String((e && e.message) || e || '采集异常');
			} finally {
				window.__stQuotaState.inflight = false;
			}
		})();
		return 'started';
	};
	return 'ok';
})()`
