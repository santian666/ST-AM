package env

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"fymuse/internal/store"
)

// AccountInputSpec 描述一行待创建账号的解析结果（自动识别 邮箱----密码----接码网址 / 邮箱----密码 / 邮箱----接码网址 / 纯邮箱 / Cookie / 自定义名称）
type AccountInputSpec struct {
	Email      string
	Password   string
	MailAPIURL string
	CookieRaw  string
	CustomName string
}

type MailSnapshot struct {
	Source    string
	MboxID    string
	Code      string
	Timestamp int64
}

var (
	reEmailToken  = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,12}`)
	reMboxID      = regexp.MustCompile(`(?i)(?:mbox_id|"mbox_id"|"message_id"|邮件ID)[：:\s"]*([a-zA-Z0-9_\-]+)`)
	reSubjectCode = regexp.MustCompile(`(?i)(?:主题[：:]|"subject"\s*:\s*")[^\r\n"]*(?:code|验证码|驗證碼|安全码|安全碼|代码|代碼|确认码|確認碼)[^\d\r\n"]{0,30}(\d{6})\b`)
	reKeywordCode = regexp.MustCompile(`(?i)(?:Use code|Login code|verification code|security code|one-time code|confirmation code|验证码|驗證碼|安全码|安全碼|代码|代碼|确认码|確認碼)[^\d]{0,50}(\d{6})\b`)
	reTagBoxCode  = regexp.MustCompile(`>\s*(\d{6})\s*<`)
	reStyleBlock  = regexp.MustCompile(`(?is)<(style|script)\b[^>]*>.*?</(style|script)>`)
	reHTMLTag     = regexp.MustCompile(`<[^>]+>`)
	reAnySixDigit = regexp.MustCompile(`(?:^|[^0-9a-zA-Z#&=])(\d{6})(?:$|[^0-9a-zA-Z])`)
	rePureSixCode = regexp.MustCompile(`(?:^|\D)(\d{6})(?:$|\D)`)

	// 允许单测覆盖 InboxKitten API 基址，生产环境默认直连官方接口
	inboxKittenAPIBase = "https://inboxkitten.com"

	// 复用长连接池轮询接码 API，避免 10 并发登录高频创建/销毁 Transport 与重复 DNS/TCP 握手
	mailDirectHTTPClient = &http.Client{
		Timeout: 18 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil,
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 24,
			IdleConnTimeout:     60 * time.Second,
			ForceAttemptHTTP2:   true,
		},
	}
	mailFallbackHTTPClient = &http.Client{
		Timeout: 18 * time.Second,
	}
)

// ParseAccountInputLines 解析单条或批量粘贴的账号文本，自动识别：
// 1) 邮箱----密码----接码网址
// 2) 邮箱----密码
// 3) 邮箱----接码网址
// 4) 纯接码网址 / 纯邮箱 / Cookie / 自定义名称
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

func stripTrailingMailLabelAndSep(s string) string {
	s = strings.TrimSpace(s)
	for _, lbl := range []string{"接码网址：", "接码网址:", "接码地址：", "接码地址:", "接码链接：", "接码链接:", "接码：", "接码:", "验证码网址：", "验证码网址:", "验证码：", "验证码:", "链接：", "链接:", "url:", "URL:"} {
		if strings.HasSuffix(s, lbl) {
			s = strings.TrimSpace(strings.TrimSuffix(s, lbl))
			break
		}
	}
	for _, sep := range []string{"----", "---", "--", "\t", "|", "｜", ","} {
		if strings.HasSuffix(s, sep) {
			return strings.TrimSpace(strings.TrimSuffix(s, sep))
		}
	}
	return strings.TrimRight(s, " \t")
}

func cleanPasswordSegment(s string) string {
	s = strings.TrimSpace(s)
	for _, prefix := range []string{"登录密码：", "登录密码:", "密码：", "密码:", "Password:", "password:", "pwd:", "PWD:", "pass:"} {
		if strings.HasPrefix(s, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	return s
}

func splitEmailAndPassword(credPart string) (email, password string, matched bool) {
	credPart = strings.TrimSpace(credPart)
	if credPart == "" {
		return "", "", false
	}
	for _, sep := range []string{"----", "---", "--", "\t", "|", "｜"} {
		idx := strings.Index(credPart, sep)
		if idx <= 0 {
			continue
		}
		left := strings.TrimSpace(credPart[:idx])
		right := strings.TrimSpace(credPart[idx+len(sep):])
		for _, nextSep := range []string{"----", "---", "--", "\t", "|", "｜"} {
			if nIdx := strings.Index(right, nextSep); nIdx > 0 {
				right = strings.TrimSpace(right[:nIdx])
			}
		}
		if em := reEmailToken.FindString(left); em != "" {
			return em, cleanPasswordSegment(right), true
		}
	}
	if em := reEmailToken.FindString(credPart); em != "" {
		loc := reEmailToken.FindStringIndex(credPart)
		if loc != nil {
			afterEmail := strings.TrimSpace(credPart[loc[1]:])
			if strings.HasPrefix(afterEmail, ":") || strings.HasPrefix(afterEmail, "：") {
				pw := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(afterEmail, ":"), "："))
				if pw != "" {
					return em, cleanPasswordSegment(pw), true
				}
			}
		}
		return em, "", true
	}
	return "", "", false
}

func extractEmailFromMailURL(urlPart string) string {
	u, err := url.Parse(urlPart)
	if err != nil {
		return ""
	}
	q := u.Query()
	for _, k := range []string{"username", "email", "user", "mail", "address", "token", "id", "u"} {
		if v := strings.TrimSpace(q.Get(k)); reEmailToken.MatchString(v) {
			return reEmailToken.FindString(v)
		}
	}
	decodedPath, err := url.PathUnescape(u.Path)
	if err != nil {
		decodedPath = u.Path
	}
	if em := reEmailToken.FindString(decodedPath); em != "" {
		return em
	}
	return ""
}

func parseSingleAccountLine(line string) (AccountInputSpec, bool) {
	lower := strings.ToLower(line)
	httpIdx := strings.Index(lower, "http://")
	if httpIdx < 0 {
		httpIdx = strings.Index(lower, "https://")
	}
	if httpIdx >= 0 {
		credPart := stripTrailingMailLabelAndSep(line[:httpIdx])
		urlPart := strings.TrimSpace(line[httpIdx:])
		if fields := strings.Fields(urlPart); len(fields) > 0 {
			urlPart = fields[0]
		}
		email, password, _ := splitEmailAndPassword(credPart)
		if email == "" {
			email = extractEmailFromMailURL(urlPart)
		}
		return AccountInputSpec{
			Email:      email,
			Password:   password,
			MailAPIURL: urlPart,
		}, true
	}

	if strings.Count(line, "\t") >= 5 {
		return AccountInputSpec{CookieRaw: line}, true
	}
	if strings.Contains(line, ";") && strings.Contains(line, "=") && !strings.Contains(line, "----") && !strings.Contains(line, "---") {
		firstSemi := line[:strings.Index(line, ";")]
		if !reEmailToken.MatchString(firstSemi) {
			return AccountInputSpec{CookieRaw: line}, true
		}
	}

	if email, password, ok := splitEmailAndPassword(line); ok && email != "" {
		return AccountInputSpec{
			Email:    email,
			Password: password,
		}, true
	}
	if strings.Contains(line, "\t") || strings.Contains(line, "=") {
		return AccountInputSpec{CookieRaw: line}, true
	}
	return AccountInputSpec{CustomName: line}, true
}

func canAccountReceiveOTP(acc *store.AccountEnv) bool {
	if acc == nil {
		return false
	}
	if strings.TrimSpace(acc.MailAPIURL) != "" {
		return true
	}
	_, isIK := inboxKittenRecipient(acc.LoginEmail)
	return isIK
}

func isNewMailSnapshot(baseline, current MailSnapshot) bool {
	if current.Code == "" {
		return false
	}
	if baseline.Code == "" && baseline.MboxID == "" {
		return true
	}
	if baseline.Source != "" && current.Source != "" && baseline.Source == current.Source {
		if baseline.MboxID != "" && current.MboxID != "" {
			return current.MboxID != baseline.MboxID
		}
	}
	if baseline.Timestamp > 0 && current.Timestamp > baseline.Timestamp+1 {
		return true
	}
	if baseline.MboxID != "" && current.MboxID != "" && baseline.Source == current.Source {
		return current.MboxID != baseline.MboxID
	}
	return baseline.Code == "" || current.Code != baseline.Code
}

// FetchMailSnapshot 请求邮箱接码网址，自动识别传统 controller.php、新式 /a/<邮箱或Token> 网关及 InboxKitten 邮箱
func FetchMailSnapshot(ctx context.Context, apiURL string) (MailSnapshot, error) {
	return FetchMailSnapshotForAccount(ctx, apiURL, "")
}

// FetchMailSnapshotForAccount 根据账号接码网址与绑定邮箱提取最新验证码快照
func FetchMailSnapshotForAccount(ctx context.Context, apiURL, hintEmail string) (MailSnapshot, error) {
	apiURL = strings.TrimSpace(apiURL)
	hintEmail = strings.TrimSpace(hintEmail)
	if apiURL == "" {
		if localPart, ok := inboxKittenRecipient(hintEmail); ok {
			return fetchInboxKittenSnapshot(ctx, inboxKittenAPIBase, localPart)
		}
		return MailSnapshot{}, fmt.Errorf("未配置接码网址")
	}

	u, err := url.Parse(apiURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return MailSnapshot{}, fmt.Errorf("接码网址格式错误")
	}

	// 1. 识别直接粘贴的 inboxkitten.com 网址
	if strings.Contains(strings.ToLower(u.Host), "inboxkitten.com") {
		targetEmail := extractEmailFromMailURL(apiURL)
		if targetEmail == "" {
			targetEmail = hintEmail
		}
		if localPart, ok := inboxKittenRecipient(targetEmail); ok {
			base := u.Scheme + "://" + u.Host
			return fetchInboxKittenSnapshot(ctx, base, localPart)
		}
	}

	// 2. 识别新式 /a/<token> 或 /api/v1/code/<token> 专属接码网关（如 https://mail-gateway.example.com/a/<邮箱或Token>）
	if codeToken, ok := extractWebmailCodeToken(u); ok {
		resolvedEmail := ""
		if reEmailToken.MatchString(codeToken) {
			resolvedEmail = reEmailToken.FindString(codeToken)
		} else if reEmailToken.MatchString(hintEmail) {
			resolvedEmail = reEmailToken.FindString(hintEmail)
		}
		isLoopback := isLoopbackHost(u.Host)

		// 对于 @inboxkitten.com 邮箱，非本地测试环境下优先直连 InboxKitten 官方存储接口（~400ms 极速返回，彻底规避中转站 502 上游超时）
		if !isLoopback {
			if localPart, isIK := inboxKittenRecipient(resolvedEmail); isIK {
				if snap, ikErr := fetchInboxKittenSnapshot(ctx, inboxKittenAPIBase, localPart); ikErr == nil {
					return snap, nil
				}
			}
		}

		snap, resolvedAccount, apiErr := fetchXingXuanCodeAPI(ctx, u.Scheme+"://"+u.Host, codeToken)
		if apiErr == nil && snap.Code != "" {
			return snap, nil
		}
		if !isLoopback {
			candidate := resolvedAccount
			if candidate == "" {
				candidate = resolvedEmail
			}
			if localPart, isIK := inboxKittenRecipient(candidate); isIK {
				if ikSnap, ikErr := fetchInboxKittenSnapshot(ctx, inboxKittenAPIBase, localPart); ikErr == nil {
					return ikSnap, nil
				}
			}
		}
		return snap, apiErr
	}

	// 3. 兼容传统 controller.php 及任意返回文本 / HTML / 通用 JSON 的接码 API
	bodyBytes, statusCode, reqErr := doMailGET(ctx, apiURL, 11*time.Second, "")
	if reqErr != nil {
		return MailSnapshot{}, fmt.Errorf("请求接码接口失败: %w", reqErr)
	}
	if statusCode >= 400 {
		return MailSnapshot{}, fmt.Errorf("接码接口返回 HTTP %d", statusCode)
	}
	rawBody := string(bodyBytes)
	if snap, _, ok := tryParseCodeGatewayJSON(rawBody); ok {
		return snap, nil
	}
	snap := ExtractMailSnapshotFromBody(rawBody)
	snap.Source = "raw"
	return snap, nil
}

func isLoopbackHost(hostPort string) bool {
	h := hostPort
	if parsedHost, _, err := net.SplitHostPort(hostPort); err == nil {
		h = parsedHost
	}
	h = strings.Trim(strings.ToLower(strings.TrimSpace(h)), "[]")
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func inboxKittenRecipient(email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	const suffix = "@inboxkitten.com"
	if !strings.HasSuffix(email, suffix) {
		return "", false
	}
	local := strings.TrimSpace(strings.TrimSuffix(email, suffix))
	if local == "" {
		return "", false
	}
	return local, true
}

func extractWebmailCodeToken(u *url.URL) (string, bool) {
	if u == nil {
		return "", false
	}
	p := strings.TrimSpace(u.Path)
	var rawSeg string
	switch {
	case strings.HasPrefix(p, "/a/"):
		rawSeg = strings.TrimPrefix(p, "/a/")
	case strings.HasPrefix(p, "/api/v1/code/"):
		rawSeg = strings.TrimPrefix(p, "/api/v1/code/")
	case p == "/a" || p == "/a/":
		q := u.Query()
		for _, k := range []string{"id", "token", "u", "email"} {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				rawSeg = v
				break
			}
		}
	default:
		return "", false
	}
	rawSeg = strings.Trim(rawSeg, "/")
	if rawSeg == "" || rawSeg == "__ip_inspect" || strings.HasSuffix(strings.ToLower(rawSeg), ".html") {
		return "", false
	}
	if unescaped, err := url.PathUnescape(rawSeg); err == nil && strings.TrimSpace(unescaped) != "" {
		rawSeg = strings.TrimSpace(unescaped)
	}
	return rawSeg, true
}

type xingXuanCodeResp struct {
	StatusCode int `json:"status_code"`
	Data       *struct {
		Status     string `json:"status"`
		Reason     string `json:"reason"`
		Account    string `json:"account"`
		Code       string `json:"code"`
		Message    string `json:"message"`
		SentAt     string `json:"sent_at"`
		ReceivedAt string `json:"received_at"`
	} `json:"data"`
}

func tryParseCodeGatewayJSON(raw string) (snap MailSnapshot, account string, matched bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return MailSnapshot{}, "", false
	}
	var resp xingXuanCodeResp
	if err := json.Unmarshal([]byte(trimmed), &resp); err != nil || resp.Data == nil || resp.Data.Status == "" {
		return MailSnapshot{}, "", false
	}
	d := resp.Data
	account = strings.TrimSpace(d.Account)
	snap.Source = "xx"
	code := strings.TrimSpace(d.Code)
	if d.Status == "ok" && code != "" {
		snap.Code = code
		tsStr := strings.TrimSpace(d.ReceivedAt)
		if tsStr == "" {
			tsStr = strings.TrimSpace(d.SentAt)
		}
		if t, err := time.Parse(time.RFC3339Nano, tsStr); err == nil {
			snap.Timestamp = t.Unix()
		}
		snap.MboxID = fmt.Sprintf("%s|%s|%s", code, strings.TrimSpace(d.SentAt), strings.TrimSpace(d.ReceivedAt))
	}
	return snap, account, true
}

func fetchXingXuanCodeAPI(ctx context.Context, origin, token string) (MailSnapshot, string, error) {
	endpoint := strings.TrimRight(origin, "/") + "/api/v1/code/" + url.PathEscape(token) + "?format=json"
	var lastErr error
	var resolvedAccount string

	for attempt := 0; attempt < 2; attempt++ {
		bodyBytes, statusCode, err := doMailGET(ctx, endpoint, 16*time.Second, "application/json")
		if err != nil {
			lastErr = fmt.Errorf("请求接码接口失败: %w", err)
		} else {
			var resp xingXuanCodeResp
			if jErr := json.Unmarshal(bodyBytes, &resp); jErr == nil && resp.Data != nil {
				d := resp.Data
				if strings.TrimSpace(d.Account) != "" {
					resolvedAccount = strings.TrimSpace(d.Account)
				}
				switch d.Status {
				case "ok":
					snap, _, _ := tryParseCodeGatewayJSON(string(bodyBytes))
					return snap, resolvedAccount, nil
				case "waiting":
					return MailSnapshot{Source: "xx"}, resolvedAccount, nil
				case "invalid":
					msg := strings.TrimSpace(d.Message)
					if msg == "" {
						msg = "接码链接不可用"
					}
					return MailSnapshot{Source: "xx"}, resolvedAccount, fmt.Errorf("接码链接无效: %s", msg)
				case "error":
					msg := strings.TrimSpace(d.Message)
					if msg == "" {
						msg = "接码上游繁忙"
					}
					lastErr = fmt.Errorf("%s", msg)
				default:
					if statusCode >= 400 {
						lastErr = fmt.Errorf("接码接口返回 HTTP %d", statusCode)
					}
				}
			} else if statusCode >= 400 {
				lastErr = fmt.Errorf("接码接口返回 HTTP %d", statusCode)
			} else {
				snap := ExtractMailSnapshotFromBody(string(bodyBytes))
				snap.Source = "xx"
				return snap, resolvedAccount, nil
			}
		}

		if attempt == 0 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return MailSnapshot{Source: "xx"}, resolvedAccount, ctx.Err()
			case <-time.After(320 * time.Millisecond):
			}
		}
	}
	return MailSnapshot{Source: "xx"}, resolvedAccount, lastErr
}

type inboxKittenItem struct {
	ID        string  `json:"id"`
	Timestamp float64 `json:"timestamp"`
	Storage   struct {
		Region string `json:"region"`
		Key    string `json:"key"`
	} `json:"storage"`
	Message struct {
		Headers struct {
			From      string `json:"from"`
			Subject   string `json:"subject"`
			MessageID string `json:"message-id"`
		} `json:"headers"`
	} `json:"message"`
}

func fetchInboxKittenSnapshot(ctx context.Context, baseOrigin, recipientLocal string) (MailSnapshot, error) {
	listURL := strings.TrimRight(baseOrigin, "/") + "/api/v1/mail/list?recipient=" + url.QueryEscape(recipientLocal)
	bodyBytes, statusCode, err := doMailGET(ctx, listURL, 11*time.Second, "application/json")
	if err != nil {
		return MailSnapshot{}, fmt.Errorf("请求 InboxKitten 列表失败: %w", err)
	}
	if statusCode >= 400 {
		return MailSnapshot{}, fmt.Errorf("InboxKitten 返回 HTTP %d", statusCode)
	}
	var items []inboxKittenItem
	if err := json.Unmarshal(bodyBytes, &items); err != nil {
		return MailSnapshot{}, fmt.Errorf("解析 InboxKitten 邮件列表失败: %w", err)
	}
	if len(items) == 0 {
		return MailSnapshot{Source: "ik"}, nil
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].Timestamp > items[j].Timestamp
	})

	newest := items[0]
	mboxID := strings.TrimSpace(newest.ID)
	if mboxID == "" {
		mboxID = strings.TrimSpace(newest.Storage.Key)
	}
	ts := int64(newest.Timestamp)

	subj := strings.TrimSpace(newest.Message.Headers.Subject)
	if m := rePureSixCode.FindStringSubmatch(subj); len(m) >= 2 {
		return MailSnapshot{
			Source:    "ik",
			MboxID:    mboxID,
			Code:      m[1],
			Timestamp: ts,
		}, nil
	}

	lowerSubj := strings.ToLower(subj)
	isNonOTPSetupMail := strings.Contains(subj, "設定密碼") || strings.Contains(subj, "设置密码") || strings.Contains(lowerSubj, "set a password") || strings.Contains(lowerSubj, "create a password")
	if !isNonOTPSetupMail && newest.Storage.Key != "" {
		q := url.Values{}
		if newest.Storage.Region != "" {
			q.Set("region", newest.Storage.Region)
		}
		q.Set("key", newest.Storage.Key)
		q.Set("mailKey", newest.Storage.Key)
		detailURL := strings.TrimRight(baseOrigin, "/") + "/api/v1/mail/getHtml?" + q.Encode()
		if htmlBytes, stCode, hErr := doMailGET(ctx, detailURL, 11*time.Second, ""); hErr == nil && stCode < 400 {
			extracted := ExtractMailSnapshotFromBody(string(htmlBytes))
			if extracted.Code != "" {
				return MailSnapshot{
					Source:    "ik",
					MboxID:    mboxID,
					Code:      extracted.Code,
					Timestamp: ts,
				}, nil
			}
		}
	}

	return MailSnapshot{
		Source:    "ik",
		MboxID:    mboxID,
		Timestamp: ts,
	}, nil
}

func doMailGET(ctx context.Context, targetURL string, timeout time.Duration, accept string) ([]byte, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/133.0.0.0 Safari/537.36")
	req.Header.Set("Cache-Control", "no-cache")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := mailDirectHTTPClient.Do(req)
	if err != nil {
		resp, err = mailFallbackHTTPClient.Do(req)
		if err != nil {
			return nil, 0, err
		}
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return bodyBytes, resp.StatusCode, nil
}

// ExtractMailSnapshotFromBody 从接码接口原文中提取 mbox_id 与 6 位验证码（自动剔除 CSS/JS 与 HTML 标签属性干扰）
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
	plainText := reHTMLTag.ReplaceAllString(cleaned, " ")
	if m := reAnySixDigit.FindStringSubmatch(plainText); len(m) >= 2 {
		snap.Code = m[1]
	}
	return snap
}
