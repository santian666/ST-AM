package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fymuse/internal/store"
)

type ProbeResult struct {
	ExitIP    string
	Region    string
	City      string
	Timezone  string
	Latitude  float64
	Longitude float64
	LatencyMs int
}

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

// 纯第三方广告追踪像素域名：本地毫秒级短路拦截，避免在 2000ms+ 跨国代理上建立十余条无意义 TLS 隧道拖慢核心会话加载
var blockedAdTrackerDomains = []string{
	"doubleclick.net",
	"googlesyndication.com",
	"googleadservices.com",
	"google-analytics.com",
	"googletagmanager.com",
	"tiktok.com",
	"byteoversea.com",
	"snapchat.com",
	"sc-static.net",
	"tapad.com",
	"bat.bing.com",
	"ads.linkedin.com",
	"px.ads.linkedin.com",
	"alb.reddit.com",
	"redditstatic.com",
	"ads-twitter.com",
	"analytics.twitter.com",
	"fbthirdpartypixel.com",
}

func isBlockedAdHost(hostPort string) bool {
	h := hostPort
	if sh, _, err := net.SplitHostPort(hostPort); err == nil {
		h = sh
	}
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "" {
		return false
	}
	for _, ad := range blockedAdTrackerDomains {
		if h == ad || strings.HasSuffix(h, "."+ad) {
			return true
		}
	}
	return false
}

type warmSocksConn struct {
	conn      net.Conn
	proxyKey  string
	createdAt time.Time
}

// EnvBridge 为单个独立环境提供本地免认证高速代理网桥 (127.0.0.1:<port>)
// 内置 SOCKS5 预握手连接池（省去 3 个跨洋 RTT）、绑代理严禁回退本机直连防泄漏、第三方广告像素本地短路与零分配 64KB 转发缓冲池
type EnvBridge struct {
	mu           sync.RWMutex
	proxyItem    store.ProxyItem
	envUID       string
	sessionSeed  string
	requireProxy bool
	plainTr      *http.Transport

	warmCh    chan warmSocksConn
	warming   atomic.Int32
	lowSpec   atomic.Bool
	closedFlg atomic.Bool

	listener net.Listener
	server   *http.Server
	port     int
}

func StartEnvBridge(p store.ProxyItem, envUID, sessionSeed string) (*EnvBridge, error) {
	reqProxy := p.Host != "" && p.Port > 0
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动本地环境代理网桥失败: %w", err)
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	b := &EnvBridge{
		proxyItem:    p,
		envUID:       envUID,
		sessionSeed:  sessionSeed,
		requireProxy: reqProxy,
		plainTr:      buildPooledTransport(p, envUID, sessionSeed, reqProxy),
		warmCh:       make(chan warmSocksConn, 8),
		listener:     ln,
		port:         tcpAddr.Port,
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(b.serveHTTP),
		ReadHeaderTimeout: 15 * time.Second,
	}
	b.server = srv
	go func() {
		_ = srv.Serve(ln)
	}()
	b.triggerWarmRefill()
	return b, nil
}

func (b *EnvBridge) Port() int {
	return b.port
}

func (b *EnvBridge) LocalProxyURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", b.port)
}

func (b *EnvBridge) UpdateUpstream(p store.ProxyItem, sessionSeed string) {
	b.UpdateUpstreamWithPolicy(p, sessionSeed, p.Host != "" && p.Port > 0)
}

// UpdateUpstreamWithPolicy 更新上游代理及防泄漏策略：
// 当 requireProxy=false（未导入代理或显式选择本机直连）时自动走本地网络；
// 当 requireProxy=true（账号已绑定静态/动态代理）时严格锁定代理隧道，代理异常时直接阻断请求，绝不静默回退本机直连防真实 IP 泄漏。
func (b *EnvBridge) UpdateUpstreamWithPolicy(p store.ProxyItem, sessionSeed string, requireProxy bool) {
	b.mu.Lock()
	b.proxyItem = p
	b.requireProxy = requireProxy
	if sessionSeed != "" {
		b.sessionSeed = sessionSeed
	}
	oldTr := b.plainTr
	b.plainTr = buildPooledTransport(b.proxyItem, b.envUID, b.sessionSeed, b.requireProxy)
	b.mu.Unlock()

	if oldTr != nil {
		oldTr.CloseIdleConnections()
	}
	b.drainWarmPool()
	b.triggerWarmRefill()
}

func (b *EnvBridge) Close() error {
	if b == nil || b.server == nil {
		return nil
	}
	b.closedFlg.Store(true)
	b.drainWarmPool()
	b.mu.RLock()
	tr := b.plainTr
	b.mu.RUnlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_ = b.server.Shutdown(ctx)
	return b.listener.Close()
}

func (b *EnvBridge) drainWarmPool() {
	for {
		select {
		case wc := <-b.warmCh:
			if wc.conn != nil {
				_ = wc.conn.Close()
			}
		default:
			return
		}
	}
}

func proxyPoolKey(p store.ProxyItem, uid, seed string) string {
	if p.Host == "" || p.Port <= 0 {
		return ""
	}
	u, pw := ResolveCredentials(p, uid, seed)
	return fmt.Sprintf("%s|%s:%d|%s|%s", strings.ToLower(p.Protocol), p.Host, p.Port, u, pw)
}

// SetLowSpec 动态切换低配省内存模式：低配机下将常驻预热套接字缩减至 1 条，减少空闲后台内存与句柄开销
func (b *EnvBridge) SetLowSpec(low bool) {
	if b == nil {
		return
	}
	b.lowSpec.Store(low)
}

func (b *EnvBridge) triggerWarmRefill() {
	if b.lowSpec.Load() {
		b.refillWarmTarget(1)
		return
	}
	b.refillWarmTarget(3)
}

// PrewarmBurst 在账号即将打开或开始自动登录时并发预热多条已通过 SOCKS5 认证的上游隧道，省去首屏并发资源的跨洋握手 RTT
func (b *EnvBridge) PrewarmBurst(target int) {
	if b == nil {
		return
	}
	if b.lowSpec.Load() {
		if target > 2 {
			target = 2
		}
		b.refillWarmTarget(target)
		return
	}
	if target < 4 {
		target = 4
	} else if target > 6 {
		target = 6
	}
	b.refillWarmTarget(target)
}

func (b *EnvBridge) refillWarmTarget(target int) {
	if b == nil || b.closedFlg.Load() {
		return
	}
	p, uid, seed, _ := b.snapshot()
	if p.Host == "" || p.Port <= 0 || !strings.EqualFold(p.Protocol, "socks5") {
		return
	}
	for len(b.warmCh)+int(b.warming.Load()) < target {
		if int(b.warming.Add(1)) > target {
			b.warming.Add(-1)
			return
		}
		go func(item store.ProxyItem, uStr, sStr string) {
			defer b.warming.Add(-1)
			if b.closedFlg.Load() {
				return
			}
			key := proxyPoolKey(item, uStr, sStr)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			user, pass := ResolveCredentials(item, uStr, sStr)
			proxyAddr := net.JoinHostPort(item.Host, strconv.Itoa(item.Port))
			conn, err := dialSocks5PreAuth(ctx, proxyAddr, user, pass)
			if err != nil {
				return
			}
			tuneTCPConn(conn)
			if b.closedFlg.Load() {
				_ = conn.Close()
				return
			}
			curP, curU, curS, _ := b.snapshot()
			if proxyPoolKey(curP, curU, curS) != key {
				_ = conn.Close()
				return
			}
			select {
			case b.warmCh <- warmSocksConn{conn: conn, proxyKey: key, createdAt: time.Now()}:
			default:
				_ = conn.Close()
			}
		}(p, uid, seed)
	}
}

func (b *EnvBridge) snapshot() (store.ProxyItem, string, string, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.proxyItem, b.envUID, b.sessionSeed, b.requireProxy
}

func (b *EnvBridge) serveHTTP(w http.ResponseWriter, req *http.Request) {
	if isBlockedAdHost(req.Host) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	p, uid, seed, reqProxy := b.snapshot()
	if reqProxy && (p.Host == "" || p.Port <= 0) {
		http.Error(w, "当前账号绑定的代理节点缺失或已失效，已阻断本机直连防真实 IP 泄漏", http.StatusBadGateway)
		return
	}
	if req.Method == http.MethodConnect {
		b.handleConnect(w, req, p, uid, seed, reqProxy)
		return
	}
	b.handlePlainHTTP(w, req)
}

func tuneTCPConn(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
}

func (b *EnvBridge) handleConnect(w http.ResponseWriter, req *http.Request, p store.ProxyItem, uid, seed string, reqProxy bool) {
	target := req.Host
	if !strings.Contains(target, ":") {
		target = net.JoinHostPort(target, "443")
	}
	ctx, cancel := context.WithTimeout(req.Context(), 18*time.Second)
	defer cancel()

	upConn, err := b.dialConnectUpstream(ctx, p, uid, seed, target, reqProxy)
	if err != nil {
		http.Error(w, "代理连接失败: "+err.Error(), http.StatusBadGateway)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upConn.Close()
		http.Error(w, "不支持 Hijack", http.StatusInternalServerError)
		return
	}
	clientConn, clientBuf, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	tuneTCPConn(clientConn)
	tuneTCPConn(upConn)

	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	if clientBuf != nil && clientBuf.Reader.Buffered() > 0 {
		buffered := make([]byte, clientBuf.Reader.Buffered())
		n, _ := clientBuf.Read(buffered)
		if n > 0 {
			_, _ = upConn.Write(buffered[:n])
		}
	}

	go pipeHalfClose(upConn, clientConn)
	pipeHalfClose(clientConn, upConn)
}

func (b *EnvBridge) dialConnectUpstream(ctx context.Context, p store.ProxyItem, uid, seed, target string, reqProxy bool) (net.Conn, error) {
	if reqProxy && (p.Host == "" || p.Port <= 0) {
		return nil, errors.New("账号已绑定代理，严禁回退本机直连防真实 IP 泄漏")
	}
	if p.Host != "" && p.Port > 0 && strings.EqualFold(p.Protocol, "socks5") {
		wantKey := proxyPoolKey(p, uid, seed)
		for {
			select {
			case wc := <-b.warmCh:
				b.triggerWarmRefill()
				if wc.proxyKey != wantKey || time.Since(wc.createdAt) > 25*time.Second {
					_ = wc.conn.Close()
					continue
				}
				if conn, err := finishSocks5Connect(ctx, wc.conn, target); err == nil {
					return conn, nil
				}
				// 若预热空闲套接字已被上游断开，自动无感回退全新上游代理拨号（绝不走本机直连）
			default:
				b.triggerWarmRefill()
				return dialViaUpstream(ctx, p, uid, seed, target)
			}
		}
	}
	return dialViaUpstream(ctx, p, uid, seed, target)
}

func pipeHalfClose(dst, src net.Conn) {
	bufPtr := copyBufPool.Get().(*[]byte)
	_, _ = io.CopyBuffer(dst, src, *bufPtr)
	copyBufPool.Put(bufPtr)

	if tc, ok := dst.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	} else {
		_ = dst.Close()
	}
}

func (b *EnvBridge) handlePlainHTTP(w http.ResponseWriter, req *http.Request) {
	b.mu.RLock()
	tr := b.plainTr
	b.mu.RUnlock()
	if tr == nil {
		http.Error(w, "代理未就绪", http.StatusServiceUnavailable)
		return
	}

	outReq := req.Clone(req.Context())
	outReq.RequestURI = ""
	removeHopHeaders(outReq.Header)

	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		http.Error(w, "代理请求失败: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	removeHopHeaders(resp.Header)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	bufPtr := copyBufPool.Get().(*[]byte)
	_, _ = io.CopyBuffer(w, resp.Body, *bufPtr)
	copyBufPool.Put(bufPtr)
}

func removeHopHeaders(h http.Header) {
	for _, k := range []string{
		"Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization",
		"Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		h.Del(k)
	}
}

func dialViaUpstream(ctx context.Context, p store.ProxyItem, uid, seed, targetAddr string) (net.Conn, error) {
	if p.Host == "" || p.Port <= 0 {
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", targetAddr)
		if err == nil {
			tuneTCPConn(c)
		}
		return c, err
	}
	user, pass := ResolveCredentials(p, uid, seed)
	proxyAddr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))

	switch strings.ToLower(p.Protocol) {
	case "socks5":
		return dialSocks5(ctx, proxyAddr, user, pass, targetAddr)
	case "https":
		return dialHTTPConnect(ctx, proxyAddr, true, p.Host, user, pass, targetAddr)
	default:
		return dialHTTPConnect(ctx, proxyAddr, false, p.Host, user, pass, targetAddr)
	}
}

func dialHTTPConnect(ctx context.Context, proxyAddr string, useTLS bool, sniHost, user, pass, targetAddr string) (net.Conn, error) {
	var d net.Dialer
	rawConn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	tuneTCPConn(rawConn)
	conn := rawConn
	if useTLS {
		tlsConn := tls.Client(rawConn, &tls.Config{ServerName: sniHost})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		conn = tlsConn
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	var req strings.Builder
	fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", targetAddr, targetAddr)
	if user != "" || pass != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		fmt.Fprintf(&req, "Proxy-Authorization: Basic %s\r\n", auth)
	}
	req.WriteString("\r\n")

	if _, err := io.WriteString(conn, req.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("上游代理返回 HTTP %d (%s)", resp.StatusCode, resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// dialSocks5PreAuth 完成 TCP 建连 + SOCKS5 握手 + 账密认证（供预热池与实时拨号共用）
func dialSocks5PreAuth(ctx context.Context, proxyAddr, user, pass string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	tuneTCPConn(conn)
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	if user != "" || pass != "" {
		if _, err := conn.Write([]byte{0x05, 0x02, 0x00, 0x02}); err != nil {
			_ = conn.Close()
			return nil, err
		}
	} else {
		if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	var methodResp [2]byte
	if _, err := io.ReadFull(conn, methodResp[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if methodResp[0] != 0x05 {
		_ = conn.Close()
		return nil, errors.New("非标准 SOCKS5 响应")
	}
	switch methodResp[1] {
	case 0x00:
	case 0x02:
		if len(user) > 255 || len(pass) > 255 {
			_ = conn.Close()
			return nil, errors.New("SOCKS5 账号或密码超长")
		}
		authBuf := make([]byte, 0, 3+len(user)+len(pass))
		authBuf = append(authBuf, 0x01, byte(len(user)))
		authBuf = append(authBuf, user...)
		authBuf = append(authBuf, byte(len(pass)))
		authBuf = append(authBuf, pass...)
		if _, err := conn.Write(authBuf); err != nil {
			_ = conn.Close()
			return nil, err
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			_ = conn.Close()
			return nil, err
		}
		if authResp[1] != 0x00 {
			_ = conn.Close()
			return nil, errors.New("SOCKS5 代理账号或密码认证失败")
		}
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("SOCKS5 认证方式不支持 (0x%02x)", methodResp[1])
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// finishSocks5Connect 在已完成认证的 SOCKS5 连接上发送目标域名 CONNECT 请求（远端 DNS 防泄露）
func finishSocks5Connect(ctx context.Context, conn net.Conn, targetAddr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum <= 0 || portNum > 65535 {
		_ = conn.Close()
		return nil, fmt.Errorf("目标端口无效: %s", portStr)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			_ = conn.Close()
			return nil, errors.New("目标域名超长")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], uint16(portNum))
	req = append(req, portBytes[:]...)

	if _, err := conn.Write(req); err != nil {
		_ = conn.Close()
		return nil, err
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if head[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("SOCKS5 连接目标失败 (code=0x%02x)", head[1])
	}

	var skipLen int
	switch head[3] {
	case 0x01:
		skipLen = 4 + 2
	case 0x04:
		skipLen = 16 + 2
	case 0x03:
		var dLen [1]byte
		if _, err := io.ReadFull(conn, dLen[:]); err != nil {
			_ = conn.Close()
			return nil, err
		}
		skipLen = int(dLen[0]) + 2
	default:
		_ = conn.Close()
		return nil, errors.New("SOCKS5 地址类型未知")
	}
	skipBuf := make([]byte, skipLen)
	if _, err := io.ReadFull(conn, skipBuf); err != nil {
		_ = conn.Close()
		return nil, err
	}

	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func dialSocks5(ctx context.Context, proxyAddr, user, pass, targetAddr string) (net.Conn, error) {
	conn, err := dialSocks5PreAuth(ctx, proxyAddr, user, pass)
	if err != nil {
		return nil, err
	}
	return finishSocks5Connect(ctx, conn, targetAddr)
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func buildPooledTransport(p store.ProxyItem, uid, seed string, reqProxy bool) *http.Transport {
	if p.Host == "" || p.Port <= 0 {
		if reqProxy {
			return &http.Transport{
				DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
					return nil, errors.New("账号已绑定代理，严禁回退本机直连防真实 IP 泄漏")
				},
			}
		}
		return &http.Transport{
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
		}
	}
	if strings.EqualFold(p.Protocol, "http") || strings.EqualFold(p.Protocol, "https") {
		user, pass := ResolveCredentials(p, uid, seed)
		u := &url.URL{
			Scheme: strings.ToLower(p.Protocol),
			Host:   net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
		}
		if user != "" || pass != "" {
			u.User = url.UserPassword(user, pass)
		}
		return &http.Transport{
			Proxy:                 http.ProxyURL(u),
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
		}
	}
	return &http.Transport{
		DialContext: func(ctx context.Context, _ string, addr string) (net.Conn, error) {
			return dialViaUpstream(ctx, p, uid, seed, addr)
		},
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
}

func buildUpstreamTransport(p store.ProxyItem, uid, seed string, timeout time.Duration) *http.Transport {
	tr := buildPooledTransport(p, uid, seed, p.Host != "" && p.Port > 0)
	tr.ResponseHeaderTimeout = timeout
	tr.DisableKeepAlives = true
	return tr
}

// NewUpstreamHTTPClient 创建经由指定代理节点（或直连）访问外网的独立 HTTP 客户端，供自动更新器在直连受阻时复用代理池下载
func NewUpstreamHTTPClient(p store.ProxyItem, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	tr := buildPooledTransport(p, "updater", "upd01", p.Host != "" && p.Port > 0)
	tr.ResponseHeaderTimeout = 15 * time.Second
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

// ProbeExitIP 检测代理或环境当前的真实出口 IP、国家、城市、IANA 时区、经纬度坐标及连通延迟
func ProbeExitIP(ctx context.Context, p store.ProxyItem, envUID, sessionSeed string) (ProbeResult, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	tr := buildUpstreamTransport(p, envUID, sessionSeed, 7*time.Second)
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 8 * time.Second}

	// 优先查询 ipinfo.io 一次拿全真实出口 IP + 国家码 + 城市 + 精确 IANA 时区 + 经纬度；若遇限流则秒回退 Cloudflare Trace
	ipInfoCtx, cancelInfo := context.WithTimeout(cctx, 5500*time.Millisecond)
	start := time.Now()
	res, err := fetchIPInfo(ipInfoCtx, client, start)
	cancelInfo()
	if err == nil && res.ExitIP != "" {
		return res, nil
	}

	start2 := time.Now()
	if res2, err2 := fetchCloudflareTrace(cctx, client, start2); err2 == nil && res2.ExitIP != "" {
		return res2, nil
	}
	return ProbeResult{}, errors.New("代理超时或无法访问外网")
}

func fetchCloudflareTrace(ctx context.Context, client *http.Client, start time.Time) (ProbeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.cloudflare.com/cdn-cgi/trace", nil)
	if err != nil {
		return ProbeResult{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/133.0.0.0")
	resp, err := client.Do(req)
	if err != nil {
		return ProbeResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return ProbeResult{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return ProbeResult{}, err
	}
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	var ip, loc string
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ip=") {
			ip = strings.TrimSpace(strings.TrimPrefix(line, "ip="))
		} else if strings.HasPrefix(line, "loc=") {
			loc = strings.TrimSpace(strings.TrimPrefix(line, "loc="))
		}
	}
	if ip == "" {
		return ProbeResult{}, errors.New("未解析到出口 IP")
	}
	return ProbeResult{ExitIP: ip, Region: loc, LatencyMs: ms}, nil
}

func fetchIPInfo(ctx context.Context, client *http.Client, start time.Time) (ProbeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://ipinfo.io/json", nil)
	if err != nil {
		return ProbeResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return ProbeResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return ProbeResult{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var data struct {
		IP       string `json:"ip"`
		Country  string `json:"country"`
		City     string `json:"city"`
		Timezone string `json:"timezone"`
		Loc      string `json:"loc"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&data); err != nil {
		return ProbeResult{}, err
	}
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	var lat, lng float64
	if parts := strings.Split(strings.TrimSpace(data.Loc), ","); len(parts) == 2 {
		lat, _ = strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		lng, _ = strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	}
	return ProbeResult{
		ExitIP:    strings.TrimSpace(data.IP),
		Region:    strings.TrimSpace(data.Country),
		City:      strings.TrimSpace(data.City),
		Timezone:  strings.TrimSpace(data.Timezone),
		Latitude:  lat,
		Longitude: lng,
		LatencyMs: ms,
	}, nil
}
