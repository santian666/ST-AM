package proxy

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"fymuse/internal/store"
)

var dynamicSessionPattern = regexp.MustCompile(`(?i)(\{session\}|\{account\}|\{rand\}|[-_]session[-_][a-z0-9]+|[-_]sess[-_][a-z0-9]+|sessid[-_][a-z0-9]+)`)
var inlineSessionReplaceRe = regexp.MustCompile(`(?i)([-_](?:session|sess)[-_])[a-z0-9]+`)
var nonAlphaNumRe = regexp.MustCompile(`[^a-zA-Z0-9]`)

// ParseProxyLines 批量解析多行代理文本，支持 URL、host:port:user:pass、user:pass@host:port、host:port
// forceKind 为 "" 时自动识别静态/动态；为 "static" 或 "dynamic" 时强制指定类型
func ParseProxyLines(rawText string, forceKind string, defaultProto string) ([]store.ProxyItem, []string) {
	if defaultProto == "" {
		defaultProto = "socks5"
	}
	lines := strings.Split(strings.ReplaceAll(rawText, "\r\n", "\n"), "\n")
	var items []store.ProxyItem
	var errs []string

	for idx, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") {
			continue
		}
		item, err := ParseSingleProxy(line, forceKind, defaultProto)
		if err != nil {
			errs = append(errs, fmt.Sprintf("第 %d 行 [%s]: %v", idx+1, truncateStr(line, 36), err))
			continue
		}
		items = append(items, item)
	}
	return items, errs
}

func ParseSingleProxy(raw string, forceKind string, defaultProto string) (store.ProxyItem, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return store.ProxyItem{}, fmt.Errorf("代理内容为空")
	}

	var remark string
	if hashIdx := strings.Index(raw, "#"); hashIdx > 0 {
		remark = strings.TrimSpace(raw[hashIdx+1:])
		if u, err := url.QueryUnescape(remark); err == nil {
			remark = u
		}
		raw = strings.TrimSpace(raw[:hashIdx])
	}
	// 支持空格或制表符后跟备注
	if fields := strings.Fields(raw); len(fields) >= 2 {
		raw = fields[0]
		if remark == "" {
			remark = strings.Join(fields[1:], " ")
		}
	}

	proto := strings.ToLower(strings.TrimSpace(defaultProto))
	if proto == "" {
		proto = "http"
	}
	body := raw
	if strings.Contains(body, "://") {
		parts := strings.SplitN(body, "://", 2)
		p := strings.ToLower(strings.TrimSpace(parts[0]))
		switch p {
		case "http", "https":
			proto = p
		case "socks5", "socks5h", "socks":
			proto = "socks5"
		default:
			return store.ProxyItem{}, fmt.Errorf("不支持的代理协议: %s", p)
		}
		body = strings.TrimSpace(parts[1])
	}
	body = strings.TrimRight(body, "/")

	var host, user, pass string
	var port int

	if strings.Contains(body, "@") {
		// user:pass@host:port
		atIdx := strings.LastIndex(body, "@")
		userinfo := body[:atIdx]
		hostport := body[atIdx+1:]
		if colon := strings.Index(userinfo, ":"); colon >= 0 {
			user, _ = url.QueryUnescape(userinfo[:colon])
			pass, _ = url.QueryUnescape(userinfo[colon+1:])
		} else {
			user, _ = url.QueryUnescape(userinfo)
		}
		h, pStr, err := net.SplitHostPort(hostport)
		if err != nil {
			return store.ProxyItem{}, fmt.Errorf("地址端口格式错误: %s", hostport)
		}
		pNum, err := strconv.Atoi(pStr)
		if err != nil || pNum <= 0 || pNum > 65535 {
			return store.ProxyItem{}, fmt.Errorf("端口号无效: %s", pStr)
		}
		host = h
		port = pNum
	} else {
		// host:port 或 host:port:user:pass
		segs := strings.Split(body, ":")
		switch {
		case len(segs) == 2:
			pNum, err := strconv.Atoi(segs[1])
			if err != nil || pNum <= 0 || pNum > 65535 {
				return store.ProxyItem{}, fmt.Errorf("端口号无效: %s", segs[1])
			}
			host = segs[0]
			port = pNum
		case len(segs) >= 4:
			pNum, err := strconv.Atoi(segs[1])
			if err != nil || pNum <= 0 || pNum > 65535 {
				return store.ProxyItem{}, fmt.Errorf("端口号无效: %s", segs[1])
			}
			host = segs[0]
			port = pNum
			user = segs[2]
			pass = strings.Join(segs[3:], ":")
		default:
			return store.ProxyItem{}, fmt.Errorf("无法识别的代理格式")
		}
	}

	host = strings.TrimSpace(host)
	if host == "" {
		return store.ProxyItem{}, fmt.Errorf("代理主机为空")
	}

	kind := forceKind
	if kind != store.ProxyKindStatic && kind != store.ProxyKindDynamic {
		if IsDynamicTemplate(user) || IsDynamicTemplate(pass) || IsDynamicTemplate(host) {
			kind = store.ProxyKindDynamic
		} else {
			kind = store.ProxyKindStatic
		}
	}

	return store.ProxyItem{
		Kind:     kind,
		Protocol: proto,
		Host:     host,
		Port:     port,
		Username: user,
		Password: pass,
		RawURI:   FormatProxyURI(proto, host, port, user, pass),
		Remark:   remark,
		Status:   "untested",
	}, nil
}

func IsDynamicTemplate(s string) bool {
	return dynamicSessionPattern.MatchString(s)
}

func FormatProxyURI(proto, host string, port int, user, pass string) string {
	hp := net.JoinHostPort(host, strconv.Itoa(port))
	if user == "" && pass == "" {
		return fmt.Sprintf("%s://%s", proto, hp)
	}
	return fmt.Sprintf("%s://%s:%s@%s", proto, user, pass, hp)
}

func MaskProxyDisplay(p store.ProxyItem) string {
	hp := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	if p.Username == "" {
		return fmt.Sprintf("%s://%s", p.Protocol, hp)
	}
	u := p.Username
	if len(u) > 22 {
		u = u[:10] + "…" + u[len(u)-8:]
	}
	return fmt.Sprintf("%s://%s:***@%s", p.Protocol, u, hp)
}

// ResolveCredentials 为指定环境解析最终上游账号密码（动态代理自动注入专属粘性会话 ID）
func ResolveCredentials(p store.ProxyItem, envUID, sessionSeed string) (user string, pass string) {
	cleanAcc := nonAlphaNumRe.ReplaceAllString(envUID, "")
	if cleanAcc == "" {
		cleanAcc = "env01"
	}
	cleanSeed := nonAlphaNumRe.ReplaceAllString(sessionSeed, "")
	if cleanSeed == "" {
		cleanSeed = "s01"
	}
	sessToken := cleanAcc
	if len(sessToken) > 6 {
		sessToken = sessToken[len(sessToken)-6:]
	}
	if len(cleanSeed) > 6 {
		cleanSeed = cleanSeed[:6]
	}
	stickyID := sessToken + cleanSeed

	replaceFn := func(raw string) string {
		if raw == "" {
			return ""
		}
		out := strings.ReplaceAll(raw, "{session}", stickyID)
		out = strings.ReplaceAll(out, "{SESSION}", stickyID)
		out = strings.ReplaceAll(out, "{account}", cleanAcc)
		out = strings.ReplaceAll(out, "{ACCOUNT}", cleanAcc)
		out = strings.ReplaceAll(out, "{rand}", cleanSeed)
		out = strings.ReplaceAll(out, "{RAND}", cleanSeed)
		if out == raw && p.Kind == store.ProxyKindDynamic && inlineSessionReplaceRe.MatchString(out) {
			out = inlineSessionReplaceRe.ReplaceAllString(out, "${1}"+stickyID)
		}
		return out
	}

	return replaceFn(p.Username), replaceFn(p.Password)
}

func truncateStr(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}
