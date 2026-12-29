package env

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"fymuse/internal/store"

	"github.com/egoist/mygo"
)

// AccountInputSpec 描述一行待创建账号的解析结果（支持 邮箱----接码API网址 / 纯邮箱 / Cookie / 纯自定义名称）
type AccountInputSpec struct {
	Email      string
	MailAPIURL string
	CookieRaw  string
	CustomName string
}

type MailSnapshot struct {
	MboxID string
	Code   string
}

var (
	reEmailToken  = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,12}`)
	reMboxID      = regexp.MustCompile(`(?i)(?:mbox_id|"mbox_id"|"message_id"|邮件ID)[：:\s"]*([a-zA-Z0-9_\-]+)`)
	reSubjectCode = regexp.MustCompile(`(?i)(?:主题[：:]|"subject"\s*:\s*")[^\r\n"]*(?:code|验证码|安全码)[^\d\r\n"]{0,30}(\d{6})\b`)
	reKeywordCode = regexp.MustCompile(`(?i)(?:Use code|Login code|verification code|security code|one-time code|验证码|安全码)[^\d]{0,50}(\d{6})\b`)
	reTagBoxCode  = regexp.MustCompile(`>\s*(\d{6})\s*<`)
	reStyleBlock  = regexp.MustCompile(`(?is)<(style|script)\b[^>]*>.*?</(style|script)>`)
	reAnySixDigit = regexp.MustCompile(`(?:^|[^0-9a-zA-Z#&=])(\d{6})(?:$|[^0-9a-zA-Z])`)

	// 复用长连接池轮询接码 API，避免 10 并发登录高频创建/销毁 Transport 与重复 DNS/TCP 握手
	mailDirectHTTPClient = &http.Client{
		Timeout: 9 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil,
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 24,
			IdleConnTimeout:     60 * time.Second,
			ForceAttemptHTTP2:   true,
		},
	}
	mailFallbackHTTPClient = &http.Client{
		Timeout: 9 * time.Second,
	}
)

// ParseAccountInputLines 解析单条或批量粘贴的账号文本，兼容「邮箱----接码网址」、纯接码网址、纯邮箱及 Cookie
func ParseAccountInputLines(raw string) []AccountInputSpec {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		return []AccountInputSpec{{CookieRaw: raw}}
	}

	var out []AccountInputSpec
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if spec, ok := parseSingleAccountLine(line); ok {
			out = append(out, spec)
		}
	}
	return out
}

func parseSingleAccountLine(line string) (AccountInputSpec, bool) {
	lower := strings.ToLower(line)
	httpIdx := strings.Index(lower, "http://")
	if httpIdx < 0 {
		httpIdx = strings.Index(lower, "https://")
	}
	if httpIdx >= 0 {
		leftPart := strings.TrimSpace(line[:httpIdx])
		leftPart = strings.TrimRight(leftPart, "-|,\t ;:")
		urlPart := strings.TrimSpace(line[httpIdx:])
		if fields := strings.Fields(urlPart); len(fields) > 0 {
			urlPart = fields[0]
		}
		email := ""
		if m := reEmailToken.FindString(leftPart); m != "" {
			email = m
		} else if u, err := url.Parse(urlPart); err == nil {
			q := u.Query()
			for _, k := range []string{"username", "email", "user", "mail", "address"} {
				if v := strings.TrimSpace(q.Get(k)); reEmailToken.MatchString(v) {
					email = reEmailToken.FindString(v)
					break
				}
			}
		}
		return AccountInputSpec{
			Email:      email,
			MailAPIURL: urlPart,
		}, true
	}

	if (strings.Contains(line, ";") && strings.Contains(line, "=")) || strings.Contains(line, "\t") {
		return AccountInputSpec{CookieRaw: line}, true
	}
	if m := reEmailToken.FindString(line); m != "" {
		return AccountInputSpec{Email: m}, true
	}
	if strings.Contains(line, "=") {
		return AccountInputSpec{CookieRaw: line}, true
	}
	return AccountInputSpec{CustomName: line}, true
}

// FetchMailSnapshot 请求邮箱接码 API，提取当前最新邮件 ID 与 6 位数字验证码
func FetchMailSnapshot(ctx context.Context, apiURL string) (MailSnapshot, error) {
	apiURL = strings.TrimSpace(apiURL)
	if apiURL == "" {
		return MailSnapshot{}, fmt.Errorf("未配置接码网址")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return MailSnapshot{}, fmt.Errorf("接码网址格式错误: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := mailDirectHTTPClient.Do(req)
	if err != nil {
		resp, err = mailFallbackHTTPClient.Do(req)
		if err != nil {
			return MailSnapshot{}, fmt.Errorf("请求接码接口失败: %w", err)
		}
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return MailSnapshot{}, fmt.Errorf("读取接码响应失败: %w", err)
	}
	if resp.StatusCode >= 400 {
		return MailSnapshot{}, fmt.Errorf("接码接口返回 HTTP %d", resp.StatusCode)
	}
	return ExtractMailSnapshotFromBody(string(bodyBytes)), nil
}

// ExtractMailSnapshotFromBody 从接码接口原文中提取 mbox_id 与 6 位验证码（排除 CSS 样式干扰）
func ExtractMailSnapshotFromBody(raw string) MailSnapshot {
	var snap MailSnapshot
	if m := reMboxID.FindStringSubmatch(raw); len(m) >= 2 {
		snap.MboxID = strings.TrimSpace(m[1])
	}
	if m := reSubjectCode.FindStringSubmatch(raw); len(m) >= 2 {
		snap.Code = m[1]
		return snap
	}
	cleaned := reStyleBlock.ReplaceAllString(raw, " ")
	if m := reKeywordCode.FindStringSubmatch(cleaned); len(m) >= 2 {
		snap.Code = m[1]
		return snap
	}
	if m := reTagBoxCode.FindStringSubmatch(cleaned); len(m) >= 2 {
		snap.Code = m[1]
		return snap
	}
	if m := reAnySixDigit.FindStringSubmatch(cleaned); len(m) >= 2 {
		snap.Code = m[1]
	}
	return snap
}

type loginDOMState struct {
	ReadyState    string `json:"readyState"`
	URL           string `json:"url"`
	HasCaptcha    bool   `json:"hasCaptcha"`
	HasComposer   bool   `json:"hasComposer"`
	HasOtpInput   bool   `json:"hasOtpInput"`
	OtpHydrated   bool   `json:"otpHydrated"`
	OtpValue      string `json:"otpValue"`
	HasEmail      bool   `json:"hasEmail"`
	EmailHydrated bool   `json:"emailHydrated"`
	EmailValue    string `json:"emailValue"`
	SubmitBusy    bool   `json:"submitBusy"`
	HasLoginTrig  bool   `json:"hasLoginTrig"`
	HasLoginWall  bool   `json:"hasLoginWall"`
	AlertText     string `json:"alertText"`
	EmailQuota    string `json:"quota"`
}

const emailSelector = `input[inputmode="email"], input[type="email"], input[autocomplete*="username"], input[aria-label*="邮箱"], input[placeholder*="邮箱"], input[aria-label*="email" i], input[placeholder*="email" i], input[placeholder*="Mobile" i]`
const otpSelector = `input[autocomplete="one-time-code"], input[inputmode="numeric"], input[aria-label*="安全码"], input[aria-label*="验证码"], input[placeholder*="验证码"], input[aria-label*="security code" i], input[aria-label*="verification code" i], input[aria-label*="6-digit" i], input[aria-label*="code" i]`

const jsInspectLoginDOM = `(function(){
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
		function firstVis(sel) {
			var list = document.querySelectorAll(sel);
			for (var i = 0; i < list.length; i++) {
				if (vis(list[i])) return list[i];
			}
			return null;
		}
		function hasReact(el) {
			if (!el) return false;
			var keys = Object.keys(el);
			for (var i = 0; i < keys.length; i++) {
				if (keys[i].indexOf('__react') === 0 || keys[i] === '_valueTracker') return true;
			}
			return false;
		}

		var isNext = !!document.querySelector('script[src*="/_next/"]');
		var domInteractive = (document.readyState === 'interactive' || document.readyState === 'complete');
		var pageComplete = (document.readyState === 'complete');
		var longLoaded = (typeof performance !== 'undefined' && performance.now() > 11000);

		var hasCap = !!firstVis('iframe[src*="captcha" i], iframe[src*="turnstile" i], iframe[src*="arkose" i], iframe[src*="hcaptcha" i]');
		var otpEl = firstVis('` + otpSelector + `');
		var singleDigits = document.querySelectorAll('input[maxlength="1"]');
		var visSingleCnt = 0;
		var singleVal = '';
		for (var s = 0; s < singleDigits.length; s++) {
			if (vis(singleDigits[s])) {
				visSingleCnt++;
				singleVal += (singleDigits[s].value || '');
			}
		}
		var hasOtp = !!otpEl || visSingleCnt >= 6;
		var otpHydrated = false;
		var otpVal = '';
		// React/Next.js 一旦在输入框上挂载 __reactProps$ / _valueTracker 即代表表单已水合可交互，无需死等底部大图/字体触发 window.onload
		if (visSingleCnt >= 6) {
			otpHydrated = domInteractive && (hasReact(singleDigits[0]) || (!isNext && pageComplete) || (pageComplete && longLoaded));
			otpVal = singleVal.trim();
		} else if (otpEl) {
			otpHydrated = domInteractive && (hasReact(otpEl) || (!isNext && pageComplete) || (pageComplete && longLoaded));
			otpVal = (otpEl.value || '').trim();
		}

		var emailEl = !hasOtp ? firstVis('` + emailSelector + `') : null;
		var hasEmail = !!emailEl;
		var emailHydrated = hasEmail && domInteractive && (hasReact(emailEl) || (!isNext && pageComplete) || (pageComplete && longLoaded));
		var emailVal = emailEl ? (emailEl.value || '').trim() : '';

		var hasComp = !hasOtp && !hasEmail && !!firstVis('textarea, [contenteditable="true"], [role="textbox"]');

		var submitBtn = firstVis('button[type="submit"]');
		var submitBusy = false;
		if (submitBtn) {
			var bt = (submitBtn.innerText || '').trim().toLowerCase();
			if (submitBtn.getAttribute('aria-busy') === 'true' ||
				bt.indexOf('确认…') >= 0 || bt.indexOf('正在') >= 0 ||
				bt.indexOf('verifying') >= 0 || bt.indexOf('loading') >= 0 || bt.indexOf('sending') >= 0) {
				submitBusy = true;
			} else if (submitBtn.disabled && ((hasEmail && emailVal.length > 3) || (hasOtp && otpVal.length >= 6))) {
				submitBusy = true;
			}
		}

		var hasTrig = false;
		if (!hasOtp && !hasEmail && !hasComp) {
			var btns = document.querySelectorAll('button, a, [role="button"]');
			for (var j = 0; j < btns.length; j++) {
				if (!vis(btns[j])) continue;
				var t = (btns[j].innerText || btns[j].getAttribute('aria-label') || '').trim();
				if (/^(登录|立即登录|使用邮箱继续|邮箱登录|Log\s*in|Sign\s*in|Continue\s*with\s*email)$/i.test(t)) {
					hasTrig = true;
					break;
				}
			}
		}
		var alertEl = firstVis('[role="alert"], [aria-live="assertive"]');
		var alertTxt = alertEl ? (alertEl.innerText || '').trim().slice(0, 80) : '';
		var bodyText = (document.body && document.body.innerText) ? document.body.innerText.slice(0, 4000) : '';
		var hasLoginWall = !hasComp && (hasEmail || hasOtp || hasTrig || /(Log\s+in\s+or\s+create\s+an\s+account|Sign\s+in\s+to\s+your\s+account|Log\s+in\s+to\s+continue|登录或创建账户)/i.test(bodyText));

		return JSON.stringify({
			readyState: document.readyState || '',
			url: location.href || '',
			hasCaptcha: hasCap,
			hasComposer: hasComp,
			hasOtpInput: hasOtp,
			otpHydrated: otpHydrated,
			otpValue: otpVal,
			hasEmail: hasEmail,
			emailHydrated: emailHydrated,
			emailValue: emailVal,
			submitBusy: submitBusy,
			hasLoginTrig: hasTrig,
			hasLoginWall: hasLoginWall,
			alertText: alertTxt,
			quota: ''
		});
	} catch (e) {
		return '';
	}
})()`

// StartAutoLogin 启动单个或批量账号的状态驱动自动填邮与接码登录队列（支持 10 个页面并发登录）
func (m *Manager) StartAutoLogin(accountIDs []int64, priorityID int64) {
	if len(accountIDs) == 0 {
		return
	}
	ordered := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]bool, len(accountIDs))
	if priorityID > 0 {
		for _, id := range accountIDs {
			if id == priorityID && !seen[id] {
				ordered = append(ordered, id)
				seen[id] = true
			}
		}
	}
	for _, id := range accountIDs {
		if !seen[id] {
			ordered = append(ordered, id)
			seen[id] = true
		}
	}

	var targets []int64
	for _, id := range ordered {
		acc, err := m.st.GetAccount(id)
		if err != nil || strings.TrimSpace(acc.LoginEmail) == "" {
			continue
		}
		m.setAutoLoginStatus(id, true, false, "排队等待自动登录…")
		targets = append(targets, id)
	}
	if len(targets) == 0 {
		return
	}
	m.notifyProgress()

	go func() {
		for _, id := range targets {
			accID := id
			ctx, cancel := context.WithCancel(context.Background())
			m.registerLoginCancel(accID, cancel)

			if !m.acquireLoginSlot(ctx) {
				m.unregisterLoginCancel(accID)
				continue
			}

			go func() {
				defer func() {
					m.releaseLoginSlot()
					m.unregisterLoginCancel(accID)
					cfg := m.st.GetGlobalSettings()
					m.enforceWarmLimit(m.lastKeepID(), cfg.MaxWarmViews)
				}()
				m.runSingleAutoLogin(ctx, accID)
			}()
		}
	}()
}

func (m *Manager) runSingleAutoLogin(ctx context.Context, accountID int64) {
	acc, err := m.st.GetAccount(accountID)
	if err != nil || strings.TrimSpace(acc.LoginEmail) == "" {
		m.setAutoLoginStatus(accountID, false, false, "")
		return
	}

	// 并发预取接码邮箱中的旧邮件基准（与浏览器创建和页面加载完全并行，省去串行等待接码 API 往返耗时）
	baselineCh := make(chan MailSnapshot, 1)
	if mailURL := strings.TrimSpace(acc.MailAPIURL); mailURL != "" {
		go func(u string) {
			snap, _ := FetchMailSnapshot(ctx, u)
			baselineCh <- snap
		}(mailURL)
	} else {
		close(baselineCh)
	}

	m.setAutoLoginStatus(accountID, true, false, "正在启动独立浏览器环境…")
	sessHolder, err := m.ensureSessionSync(accountID)
	if err != nil || sessHolder == nil || sessHolder.WebView == nil {
		errMsg := "环境启动失败"
		if err != nil {
			errMsg = err.Error()
		}
		m.setAutoLoginStatus(accountID, false, true, "环境异常: "+errMsg)
		return
	}
	if sessHolder.Bridge != nil {
		sessHolder.Bridge.PrewarmBurst(6)
	}

	plat, _ := m.st.GetPlatform(acc.PlatformID)
	var domains []string
	if plat != nil {
		domains = parseCookieDomainList(plat.CookieDomains, plat.EntryURL)
	} else {
		domains = parseCookieDomainList("", sessHolder.EntryURL)
	}

	// 1. 等待页面加载与 React 水合就绪（一旦输入框挂载 React 事件立即响应，无需苦等装饰图片）
	var dom loginDOMState
	waitStart := time.Now()
	clickedTrig := false
	reloadedLoad := false
	for {
		if ctx.Err() != nil {
			return
		}
		dom = evalLoginDOM(ctx, sessHolder.WebView)
		if dom.HasCaptcha {
			m.setAutoLoginStatus(accountID, false, true, "检测到人机验证，请在右侧窗口完成后自动保存")
			return
		}
		if m.isDefinitelyAuthenticatedDOM(acc.PlatformID, dom, sessHolder, domains) {
			m.finalizeLoggedInEnvironment(accountID, acc.LoginEmail, dom.EmailQuota, sessHolder, domains)
			return
		}
		if (dom.HasEmail && dom.EmailHydrated) || (dom.HasOtpInput && dom.OtpHydrated) {
			break
		}
		if dom.HasEmail && !dom.EmailHydrated {
			m.setAutoLoginStatus(accountID, true, false, "正在等待登录表单就绪…")
		}
		if dom.HasLoginTrig && !clickedTrig && (dom.ReadyState == "interactive" || dom.ReadyState == "complete") {
			clickedTrig = true
			_ = evalQuickJS(ctx, sessHolder.WebView, jsClickLoginTrigger)
		}
		if !reloadedLoad && time.Since(waitStart) > 32*time.Second && !dom.HasEmail && !dom.HasOtpInput {
			reloadedLoad = true
			sessHolder.WebView.Page().Reload()
		}
		if time.Since(waitStart) > 65*time.Second {
			m.setAutoLoginStatus(accountID, false, true, fmt.Sprintf("页面加载超时 (请检查代理连通性 %s)", shortURL(dom.URL)))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(220 * time.Millisecond):
		}
	}

	// 2. 汇合已并行完成的旧邮件基准（若接码接口极慢尚未返回，最多再等 1.5 秒绝不卡死登录主流程）
	var baseline MailSnapshot
	select {
	case bSnap, ok := <-baselineCh:
		if ok {
			baseline = bSnap
		}
	case <-time.After(1500 * time.Millisecond):
	case <-ctx.Done():
		return
	}

	// 3. 闭环自愈式邮箱填入与提交（杜绝未水合丢失输入及后台 setTimeout 节流）
	if dom.HasEmail && !dom.HasOtpInput {
		m.setAutoLoginStatus(accountID, true, false, "正在自动输入邮箱…")
		emailJSON, _ := json.Marshal(acc.LoginEmail)
		fillOnlyScript := fmt.Sprintf(jsFillEmailOnlyFmt, string(emailJSON))
		submitEmailScript := fmt.Sprintf(jsSubmitEmailFormFmt, string(emailJSON))

		doFillAndSubmitEmail := func() {
			_ = evalQuickJS(ctx, sessHolder.WebView, fillOnlyScript)
			select {
			case <-ctx.Done():
				return
			case <-time.After(140 * time.Millisecond):
			}
			_ = evalQuickJS(ctx, sessHolder.WebView, submitEmailScript)
		}

		doFillAndSubmitEmail()
		lastSubmitAt := time.Now()
		otpWait := time.Now()
		reloadedOnce := false

		for {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(260 * time.Millisecond):
			}
			dom = evalLoginDOM(ctx, sessHolder.WebView)
			if dom.HasCaptcha {
				m.setAutoLoginStatus(accountID, false, true, "检测到人机验证，请在右侧窗口手动完成")
				return
			}
			if m.isDefinitelyAuthenticatedDOM(acc.PlatformID, dom, sessHolder, domains) {
				m.finalizeLoggedInEnvironment(accountID, acc.LoginEmail, dom.EmailQuota, sessHolder, domains)
				return
			}
			if dom.HasOtpInput {
				break
			}

			// 若因晚水合或页面软刷新导致邮箱框被清空，立即自动补填并重新提交
			if dom.HasEmail && dom.EmailHydrated {
				if !strings.EqualFold(strings.TrimSpace(dom.EmailValue), acc.LoginEmail) {
					if time.Since(lastSubmitAt) > 1500*time.Millisecond {
						doFillAndSubmitEmail()
						lastSubmitAt = time.Now()
					}
				} else if !dom.SubmitBusy && time.Since(lastSubmitAt) > 9*time.Second {
					doFillAndSubmitEmail()
					lastSubmitAt = time.Now()
				}
			}

			// 若慢代理卡死在邮箱页超过 34 秒仍未跳转，自动刷新页面重走一次
			if !reloadedOnce && time.Since(otpWait) > 34*time.Second {
				reloadedOnce = true
				m.setAutoLoginStatus(accountID, true, false, "代理响应较慢，正在重试提交邮箱…")
				sessHolder.WebView.Page().Reload()
				lastSubmitAt = time.Now().Add(-2 * time.Second)
			}

			if time.Since(otpWait) > 68*time.Second {
				reason := "代理延迟过高或未跳转到验证码页"
				if dom.AlertText != "" {
					reason = dom.AlertText
				}
				m.setAutoLoginStatus(accountID, false, true, fmt.Sprintf("提交邮箱超时 (%s)", reason))
				return
			}
		}
	}

	if strings.TrimSpace(acc.MailAPIURL) == "" {
		m.setAutoLoginStatus(accountID, false, false, "已填入邮箱，请输入验证码")
		return
	}

	// 4. 轮询邮箱接码网址获取新到达的 6 位验证码（首轮 750ms 快速探活，后续 1.1s 长连接轮询）
	m.setAutoLoginStatus(accountID, true, false, "正在接收邮箱验证码…")
	var newCode string
	mailStart := time.Now()
	pollWait := 750 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollWait):
		}
		pollWait = 1100 * time.Millisecond

		curDOM := evalLoginDOM(ctx, sessHolder.WebView)
		if m.isDefinitelyAuthenticatedDOM(acc.PlatformID, curDOM, sessHolder, domains) {
			m.finalizeLoggedInEnvironment(accountID, acc.LoginEmail, curDOM.EmailQuota, sessHolder, domains)
			return
		}

		snap, err := FetchMailSnapshot(ctx, acc.MailAPIURL)
		if err != nil || snap.Code == "" {
			if time.Since(mailStart) > 90*time.Second {
				errReason := "90秒内未收到新验证码邮件"
				if err != nil {
					errReason = err.Error()
				}
				m.setAutoLoginStatus(accountID, false, true, "接码超时: "+errReason)
				return
			}
			continue
		}

		isNewMail := false
		if baseline.MboxID != "" && snap.MboxID != "" {
			isNewMail = snap.MboxID != baseline.MboxID
		} else {
			isNewMail = baseline.Code == "" || snap.Code != baseline.Code
		}
		if isNewMail {
			newCode = snap.Code
			break
		}

		if time.Since(mailStart) > 90*time.Second {
			m.setAutoLoginStatus(accountID, false, true, fmt.Sprintf("接码超时: 未收到新邮件 (当前mbox_id=%s)", snap.MboxID))
			return
		}
	}

	// 5. 等待验证码输入框水合完成，分两步填入 6 位验证码并提交（无 setTimeout）
	m.setAutoLoginStatus(accountID, true, false, fmt.Sprintf("已获验证码 %s，正在确认登录…", newCode))
	codeJSON, _ := json.Marshal(newCode)
	fillOTPScript := fmt.Sprintf(jsFillOTPOnlyFmt, string(codeJSON))
	submitOTPScript := fmt.Sprintf(jsSubmitOTPFormFmt, string(codeJSON))

	for w := 0; w < 15; w++ {
		dom = evalLoginDOM(ctx, sessHolder.WebView)
		if dom.OtpHydrated || !dom.HasOtpInput {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}

	doFillAndSubmitOTP := func() {
		_ = evalQuickJS(ctx, sessHolder.WebView, fillOTPScript)
		select {
		case <-ctx.Done():
			return
		case <-time.After(140 * time.Millisecond):
		}
		_ = evalQuickJS(ctx, sessHolder.WebView, submitOTPScript)
	}
	doFillAndSubmitOTP()
	lastOTPClick := time.Now()

	// 6. 等待页面跳转完成、持久会话 Cookie 全部落盘，并导出保存完整浏览器环境
	verifyStart := time.Now()
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(280 * time.Millisecond):
		}

		dom = evalLoginDOM(ctx, sessHolder.WebView)
		if dom.HasCaptcha {
			m.setAutoLoginStatus(accountID, false, true, "检测到人机验证，请在右侧窗口完成")
			return
		}
		if m.isDefinitelyAuthenticatedDOM(acc.PlatformID, dom, sessHolder, domains) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
			m.finalizeLoggedInEnvironment(accountID, acc.LoginEmail, dom.EmailQuota, sessHolder, domains)
			return
		}
		if dom.HasOtpInput && dom.OtpHydrated && dom.AlertText == "" {
			if dom.OtpValue != newCode && time.Since(lastOTPClick) > 2*time.Second {
				doFillAndSubmitOTP()
				lastOTPClick = time.Now()
			} else if !dom.SubmitBusy && time.Since(lastOTPClick) > 11*time.Second {
				doFillAndSubmitOTP()
				lastOTPClick = time.Now()
			}
		}
		if time.Since(verifyStart) > 55*time.Second {
			reason := "验证码校验超时或代理网络延迟"
			if dom.AlertText != "" {
				reason = dom.AlertText
			}
			m.setAutoLoginStatus(accountID, false, true, "登录确认超时: "+reason)
			return
		}
	}
}

func (m *Manager) isDefinitelyAuthenticatedDOM(platformID string, dom loginDOMState, s *AccountSession, domains []string) bool {
	if (dom.ReadyState != "interactive" && dom.ReadyState != "complete") || !strings.HasPrefix(strings.ToLower(dom.URL), "http") {
		return false
	}
	if dom.HasEmail || dom.HasOtpInput || dom.HasLoginTrig || dom.HasLoginWall {
		return false
	}
	isMuse := strings.EqualFold(platformID, "muse")
	// Muse 必须出现真实聊天输入框才算进入工作台：前置短路可避免页面跳转白屏期间反复阻塞主线程读取 Cookie COM 接口
	if isMuse && !dom.HasComposer {
		return false
	}
	if !isMuse && dom.ReadyState != "complete" && !dom.HasComposer {
		return false
	}
	hasCk := m.hasValidPlatformAuthCookie(platformID, s, domains)
	if isMuse {
		return hasCk
	}
	return hasCk || dom.HasComposer
}

func (m *Manager) finalizeLoggedInEnvironment(accountID int64, email, quota string, s *AccountSession, domains []string) {
	cookieJSON := m.exportPlatformCookiesJSON(s, domains)
	_ = m.st.SaveAccountAuthSnapshot(accountID, store.AuthAuthenticated, email, quota, cookieJSON)
	m.setAutoLoginStatus(accountID, false, false, "")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = m.SyncAccountQuota(ctx, accountID, true)
	}()
}

func (m *Manager) exportPlatformCookiesJSON(s *AccountSession, domains []string) string {
	if s == nil || s.Session == nil {
		return ""
	}
	all, err := s.Session.Cookies.List(mygo.CookieFilter{})
	if err != nil || len(all) == 0 {
		return ""
	}
	var out []CookieEntry
	for _, c := range all {
		if len(domains) > 0 && !domainMatchesList(c.Domain, domains) {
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
		return ""
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(b)
}

func evalLoginDOM(ctx context.Context, wv *mygo.WebView) loginDOMState {
	if wv == nil {
		return loginDOMState{}
	}
	ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	val, err := wv.Page().EvalContext(ectx, jsInspectLoginDOM)
	if err != nil {
		return loginDOMState{}
	}
	raw, _ := val.(string)
	if raw == "" {
		return loginDOMState{}
	}
	var st loginDOMState
	_ = json.Unmarshal([]byte(raw), &st)
	return st
}

func evalQuickJS(ctx context.Context, wv *mygo.WebView, script string) string {
	if wv == nil {
		return ""
	}
	ectx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	val, err := wv.Page().EvalContext(ectx, script)
	if err != nil {
		return ""
	}
	s, _ := val.(string)
	return s
}

func shortURL(u string) string {
	if len(u) > 48 {
		return u[:48] + "…"
	}
	return u
}

const jsClickLoginTrigger = `(function(){
	var btns = document.querySelectorAll('button, a, [role="button"]');
	for (var i = 0; i < btns.length; i++) {
		var st = window.getComputedStyle(btns[i]);
		if (st && (st.display === 'none' || st.visibility === 'hidden')) continue;
		var t = (btns[i].innerText || btns[i].getAttribute('aria-label') || '').trim();
		if (/^(登录|立即登录|使用邮箱继续|邮箱登录|Log\s*in|Sign\s*in|Continue\s*with\s*email)$/i.test(t)) {
			btns[i].click();
			return 'clicked';
		}
	}
	return '';
})()`

const jsReactSetterHelper = `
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
	function setReactVal(el, val) {
		try { el.focus(); } catch (_) {}
		var desc = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value');
		if (desc && desc.set) desc.set.call(el, val);
		else el.value = val;
		if (el._valueTracker && typeof el._valueTracker.setValue === 'function') {
			el._valueTracker.setValue('');
		}
		el.dispatchEvent(new InputEvent('input', { bubbles: true, cancelable: true, data: val, inputType: 'insertText' }));
		el.dispatchEvent(new Event('change', { bubbles: true, cancelable: true }));
	}
`

const jsFillEmailOnlyFmt = `(function(email){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + emailSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_input';
	setReactVal(target, email);
	return target.value || '';
})(%s)`

const jsSubmitEmailFormFmt = `(function(email){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + emailSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_input';
	if ((target.value || '').trim().toLowerCase() !== email.trim().toLowerCase()) {
		setReactVal(target, email);
	}
	var form = target.closest('form');
	var btn = form ? form.querySelector('button[type="submit"]') : document.querySelector('button[type="submit"]');
	if (!btn) {
		var allBtns = document.querySelectorAll('button, [role="button"]');
		for (var j = 0; j < allBtns.length; j++) {
			if (!vis(allBtns[j])) continue;
			var txt = (allBtns[j].innerText || '').trim();
			if (/^(继续|下一步|发送验证码|获取验证码|Continue|Next|Send\s*code)$/i.test(txt)) {
				btn = allBtns[j];
				break;
			}
		}
	}
	if (btn && !btn.disabled) {
		btn.click();
		return 'clicked';
	}
	if (form && typeof form.requestSubmit === 'function') {
		try { form.requestSubmit(); return 'form_submitted'; } catch (_) {}
	}
	target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true }));
	return 'enter_sent';
})(%s)`

const jsFillOTPOnlyFmt = `(function(code){` + jsReactSetterHelper + `
	var cbs = document.querySelectorAll('input[type="checkbox"]');
	for (var c = 0; c < cbs.length; c++) {
		if (vis(cbs[c]) && !cbs[c].checked) cbs[c].click();
	}
	var singleDigits = [];
	var allNum = document.querySelectorAll('input[maxlength="1"]');
	for (var k = 0; k < allNum.length; k++) {
		if (vis(allNum[k])) singleDigits.push(allNum[k]);
	}
	if (singleDigits.length >= 6 && code.length >= 6) {
		for (var d = 0; d < 6; d++) {
			setReactVal(singleDigits[d], code.charAt(d));
		}
		return 'digits_ok';
	}
	var list = document.querySelectorAll('` + otpSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_otp_input';
	setReactVal(target, code);
	return target.value || '';
})(%s)`

const jsSubmitOTPFormFmt = `(function(code){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + otpSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (target && (target.value || '').trim() !== code) {
		setReactVal(target, code);
	}
	var btn = document.querySelector('button[type="submit"]');
	if (btn && !btn.disabled) {
		var t = (btn.innerText || '').trim().toLowerCase();
		if (t.indexOf('确认…') < 0 && t.indexOf('正在') < 0 && t.indexOf('verifying') < 0) {
			btn.click();
			return 'clicked';
		}
	}
	return 'already_submitting';
})(%s)`
