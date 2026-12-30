package env

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"fymuse/internal/store"

	"github.com/egoist/mygo"
)

// StartAutoLogin 启动单个或批量账号的状态驱动自动登录队列（带密码优先密码登录，失败自动邮箱接码兜底，支持 10 页面并发）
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
	loginPassword := strings.TrimSpace(acc.LoginPassword)
	hasPassword := loginPassword != ""
	hasMailOTP := canAccountReceiveOTP(acc)

	// 并发预取接码邮箱中的旧邮件基准（即使优先走密码登录也零阻塞后台预取，一旦密码失败切换接码可秒级识别刚才下发的新验证码）
	baselineCh := make(chan MailSnapshot, 1)
	if hasMailOTP {
		go func(u, em string) {
			snap, _ := FetchMailSnapshotForAccount(ctx, u, em)
			baselineCh <- snap
		}(acc.MailAPIURL, acc.LoginEmail)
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

	// 1. 等待页面加载与 React 水合就绪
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
		if (dom.HasEmail && dom.EmailHydrated) || (dom.HasPasswordInput && dom.PasswordHydrated) || (dom.HasOtpInput && dom.OtpHydrated) {
			break
		}
		if dom.HasEmail && !dom.EmailHydrated {
			m.setAutoLoginStatus(accountID, true, false, "正在等待登录表单就绪…")
		}
		if dom.HasLoginTrig && !clickedTrig && (dom.ReadyState == "interactive" || dom.ReadyState == "complete") {
			clickedTrig = true
			_ = evalQuickJS(ctx, sessHolder.WebView, jsClickLoginTrigger)
		}
		if !reloadedLoad && time.Since(waitStart) > 32*time.Second && !dom.HasEmail && !dom.HasOtpInput && !dom.HasPasswordInput {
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

	// 2. 汇合已并行完成的旧邮件基准（最多等 1.5 秒绝不卡主流程）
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

	// 3. 闭环自愈式邮箱填入与提交
	if dom.HasEmail && !dom.HasOtpInput && !dom.HasPasswordInput {
		m.setAutoLoginStatus(accountID, true, false, "正在自动输入邮箱…")
		doFillAndSubmitEmail()
		lastSubmitAt := time.Now()
		stepWait := time.Now()
		reloadedOnce := false

		for {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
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
			if dom.HasPasswordInput || dom.HasOtpInput {
				break
			}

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

			if !reloadedOnce && time.Since(stepWait) > 34*time.Second {
				reloadedOnce = true
				m.setAutoLoginStatus(accountID, true, false, "代理响应较慢，正在重试提交邮箱…")
				sessHolder.WebView.Page().Reload()
				lastSubmitAt = time.Now().Add(-2 * time.Second)
			}

			if time.Since(stepWait) > 68*time.Second {
				reason := "代理延迟过高或未跳转到验证页"
				if dom.AlertText != "" {
					reason = dom.AlertText
				}
				m.setAutoLoginStatus(accountID, false, true, fmt.Sprintf("提交邮箱超时 (%s)", reason))
				return
			}
		}
	}

	// 4. 带密码账号优先走密码登录；若无密码选项、密码错误、超时或平台追加二次验证码，自动无缝回退到邮箱接码兜底
	if hasPassword {
		if !dom.HasPasswordInput {
			for probe := 0; probe < 11; probe++ {
				dom = evalLoginDOM(ctx, sessHolder.WebView)
				if dom.HasPasswordInput || dom.HasUsePasswordBtn {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(240 * time.Millisecond):
				}
			}
			if dom.HasUsePasswordBtn && !dom.HasPasswordInput {
				m.setAutoLoginStatus(accountID, true, false, "正在切换为密码优先登录…")
				_ = evalQuickJS(ctx, sessHolder.WebView, jsClickUsePasswordInstead)
				lastClickSwitch := time.Now()
				switchStart := time.Now()
				for time.Since(switchStart) < 6*time.Second {
					select {
					case <-ctx.Done():
						return
					case <-time.After(220 * time.Millisecond):
					}
					dom = evalLoginDOM(ctx, sessHolder.WebView)
					if dom.HasPasswordInput {
						break
					}
					if dom.HasUsePasswordBtn && time.Since(lastClickSwitch) > 1800*time.Millisecond {
						_ = evalQuickJS(ctx, sessHolder.WebView, jsClickUsePasswordInstead)
						lastClickSwitch = time.Now()
					}
				}
			}
		}

		if dom.HasPasswordInput {
			m.setAutoLoginStatus(accountID, true, false, "正在使用密码自动登录…")
			for w := 0; w < 14; w++ {
				dom = evalLoginDOM(ctx, sessHolder.WebView)
				if dom.PasswordHydrated || !dom.HasPasswordInput {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(200 * time.Millisecond):
				}
			}

			pwJSON, _ := json.Marshal(loginPassword)
			fillPwScript := fmt.Sprintf(jsFillPasswordOnlyFmt, string(pwJSON))
			submitPwScript := fmt.Sprintf(jsSubmitPasswordFormFmt, string(pwJSON))
			doFillAndSubmitPassword := func() {
				_ = evalQuickJS(ctx, sessHolder.WebView, fillPwScript)
				select {
				case <-ctx.Done():
					return
				case <-time.After(140 * time.Millisecond):
				}
				_ = evalQuickJS(ctx, sessHolder.WebView, submitPwScript)
			}

			doFillAndSubmitPassword()
			lastPwSubmit := time.Now()
			pwWaitStart := time.Now()
			pwFailedReason := ""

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
					select {
					case <-ctx.Done():
						return
					case <-time.After(250 * time.Millisecond):
					}
					m.finalizeLoggedInEnvironment(accountID, acc.LoginEmail, dom.EmailQuota, sessHolder, domains)
					return
				}
				if dom.HasOtpInput && !dom.HasPasswordInput {
					if hasMailOTP {
						m.setAutoLoginStatus(accountID, true, false, "密码已提交，正在自动完成邮箱二次接码验证…")
						break
					}
					m.setAutoLoginStatus(accountID, false, false, "密码已通过，请在右侧输入邮箱验证码")
					return
				}
				if dom.HasPasswordInput {
					if dom.AlertText != "" {
						pwFailedReason = dom.AlertText
						break
					}
					if dom.PasswordHydrated && dom.PasswordValueLen == 0 && time.Since(lastPwSubmit) > 1500*time.Millisecond {
						doFillAndSubmitPassword()
						lastPwSubmit = time.Now()
					} else if !dom.SubmitBusy && time.Since(lastPwSubmit) > 8500*time.Millisecond && time.Since(pwWaitStart) < 14*time.Second {
						doFillAndSubmitPassword()
						lastPwSubmit = time.Now()
					}
				}
				if time.Since(pwWaitStart) > 18*time.Second {
					pwFailedReason = "密码响应超时"
					if dom.AlertText != "" {
						pwFailedReason = dom.AlertText
					}
					break
				}
			}

			dom = evalLoginDOM(ctx, sessHolder.WebView)
			if !dom.HasOtpInput {
				if !hasMailOTP {
					if pwFailedReason == "" {
						pwFailedReason = "密码验证未通过且未配置接码网址"
					}
					m.setAutoLoginStatus(accountID, false, true, "密码登录失败: "+pwFailedReason)
					return
				}
				m.setAutoLoginStatus(accountID, true, false, "密码登录未通过，正在自动切换邮箱接码验证…")
				_ = evalQuickJS(ctx, sessHolder.WebView, jsSwitchPasswordToOTP)
				backStart := time.Now()
				resubmittedEmail := false
				for time.Since(backStart) < 10*time.Second {
					select {
					case <-ctx.Done():
						return
					case <-time.After(250 * time.Millisecond):
					}
					dom = evalLoginDOM(ctx, sessHolder.WebView)
					if m.isDefinitelyAuthenticatedDOM(acc.PlatformID, dom, sessHolder, domains) {
						m.finalizeLoggedInEnvironment(accountID, acc.LoginEmail, dom.EmailQuota, sessHolder, domains)
						return
					}
					if dom.HasOtpInput {
						break
					}
					if dom.HasEmail && dom.EmailHydrated && !resubmittedEmail {
						resubmittedEmail = true
						doFillAndSubmitEmail()
					}
				}
				if !dom.HasOtpInput {
					m.setAutoLoginStatus(accountID, false, true, "密码登录失败且未能切回验证码页: "+pwFailedReason)
					return
				}
			}
		} else if !hasMailOTP {
			m.setAutoLoginStatus(accountID, false, true, "该账号不支持密码登录，且未配置接码网址")
			return
		} else {
			m.setAutoLoginStatus(accountID, true, false, "未检测到密码输入框，正在自动使用邮箱接码…")
		}
	}

	if !hasMailOTP {
		m.setAutoLoginStatus(accountID, false, false, "已填入邮箱，请输入验证码")
		return
	}

	// 5. 轮询邮箱接码接口获取新到达的 6 位验证码
	m.setAutoLoginStatus(accountID, true, false, "正在接收邮箱验证码…")
	var newCode string
	var matchedSnap MailSnapshot
	mailStart := time.Now()
	pollWait := 650 * time.Millisecond
	clickedResend := false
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

		snap, err := FetchMailSnapshotForAccount(ctx, acc.MailAPIURL, acc.LoginEmail)
		if err == nil && isNewMailSnapshot(baseline, snap) {
			newCode = snap.Code
			matchedSnap = snap
			break
		}

		if !clickedResend && time.Since(mailStart) > 22*time.Second {
			clickedResend = true
			_ = evalQuickJS(ctx, sessHolder.WebView, jsClickResendOTP)
		}

		if time.Since(mailStart) > 90*time.Second {
			errReason := "90秒内未收到新验证码邮件"
			if err != nil {
				errReason = err.Error()
			} else if snap.MboxID != "" {
				errReason = fmt.Sprintf("未收到新邮件 (当前ID=%s)", snap.MboxID)
			}
			m.setAutoLoginStatus(accountID, false, true, "接码超时: "+errReason)
			return
		}
	}

	// 6. 等待验证码输入框水合完成，填入 6 位验证码并提交
	m.setAutoLoginStatus(accountID, true, false, fmt.Sprintf("已获验证码 %s，正在确认登录…", newCode))
	buildOTPScripts := func(code string) (string, string) {
		cJSON, _ := json.Marshal(code)
		return fmt.Sprintf(jsFillOTPOnlyFmt, string(cJSON)), fmt.Sprintf(jsSubmitOTPFormFmt, string(cJSON))
	}
	fillOTPScript, submitOTPScript := buildOTPScripts(newCode)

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
	retriedNewerCode := false

	// 7. 等待跳转完成、持久会话 Cookie 落盘并导出保存完整浏览器环境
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
		if dom.HasOtpInput && dom.AlertText != "" && !retriedNewerCode && time.Since(lastOTPClick) > 1800*time.Millisecond {
			if latestSnap, sErr := FetchMailSnapshotForAccount(ctx, acc.MailAPIURL, acc.LoginEmail); sErr == nil && isNewMailSnapshot(matchedSnap, latestSnap) {
				retriedNewerCode = true
				newCode = latestSnap.Code
				matchedSnap = latestSnap
				fillOTPScript, submitOTPScript = buildOTPScripts(newCode)
				m.setAutoLoginStatus(accountID, true, false, fmt.Sprintf("检测到更新验证码 %s，正在重试确认…", newCode))
				doFillAndSubmitOTP()
				lastOTPClick = time.Now()
				continue
			}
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
	if dom.HasEmail || dom.HasOtpInput || dom.HasPasswordInput || dom.HasLoginTrig || dom.HasLoginWall {
		return false
	}
	isMuse := strings.EqualFold(platformID, "muse")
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
