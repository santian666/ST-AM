package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fymuse/internal/fingerprint"
	"fymuse/internal/store"

	"github.com/egoist/mygo"
)

// SetNoticeCallback 注册面向主界面的轻提示回调（如会话内下载进度、完成提醒与异常提示）
func (m *Manager) SetNoticeCallback(fn func(msg string)) {
	m.mu.Lock()
	m.onNotice = fn
	m.mu.Unlock()
}

func (m *Manager) notifyNotice(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	m.mu.RLock()
	fn := m.onNotice
	m.mu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

// wireSessionInteractions 为每个独立账号会话挂载完整的真实浏览器交互能力：
// 1. 麦克风语音输入 / 语音通话 / 摄像头 / 桌面通知 / 代理匹配定位权限放行；
// 2. OAuth 第三方登录弹窗（Google / Apple / GitHub 等）与平台连接器授权弹窗在当前独立代理环境中内聚打开，普通外链分流系统浏览器；
// 3. 会话内生成的图片、视频、文档与压缩包真实下载状态通知；
// 4. 渲染进程意外退出的无感自愈重载。
func (m *Manager) wireSessionInteractions(
	accountID int64,
	acc store.AccountEnv,
	entryURL string,
	cookieDomains []string,
	fp fingerprint.Profile,
	preloadJS string,
	hostWin *mygo.Window,
	wv *mygo.WebView,
) {
	if wv == nil {
		return
	}
	pg := wv.Page()

	pg.SetPermissionHandler(func(req mygo.PermissionRequest) bool {
		return isAllowedSessionPermissionOrigin(req.Origin)
	})

	pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if shouldOpenInIsolatedPopup(req, entryURL, cookieDomains) {
			w, h := normalizePopupSize(req.Width, req.Height)
			title := acc.Name
			if title == "" {
				title = "授权与验证窗口"
			} else {
				title = "独立环境窗口 · " + title
			}
			return &mygo.WindowOptions{
				Title:           title,
				Width:           w,
				Height:          h,
				MinWidth:        360,
				MinHeight:       420,
				Parent:          hostWin,
				AutoHideMenuBar: true,
				Page: mygo.PageOptions{
					ZoomControl:          true,
					UserAgent:            fp.UserAgent,
					PreloadScript:        preloadJS,
					PreloadAllFrames:     true,
					BackgroundThrottling: mygo.ThrottlingOff,
				},
			}
		}
		if req.UserInitiated && isHTTPOrHTTPS(req.URL) {
			targetURL := req.URL
			go func() {
				_ = mygo.Shell.OpenExternal(targetURL)
			}()
		}
		return nil
	})

	pg.OnWillDownload(func(e *mygo.DownloadEvent) {
		name := strings.TrimSpace(e.SuggestedName)
		if name == "" {
			name = filepath.Base(e.Path)
		}
		if name != "" {
			m.notifyNotice("开始下载: " + name)
		}
	})

	pg.OnDownloadDone(func(d *mygo.Download) {
		if d.Err != nil {
			if errors.Is(d.Err, mygo.ErrDownloadCanceled) {
				return
			}
			m.notifyNotice("下载失败: " + d.Err.Error())
			return
		}
		name := filepath.Base(d.Path)
		if name == "" || name == "." {
			name = "文件"
		}
		m.notifyNotice(fmt.Sprintf("已下载至系统下载目录: %s", name))
	})

	pg.OnRenderProcessGone(func(_ string) {
		go func(id int64) {
			time.Sleep(350 * time.Millisecond)
			s := m.GetSession(id)
			if s == nil || s.Suspended || s.WebView == nil || s.WebView.IsDestroyed() {
				return
			}
			s.WebView.Page().Reload()
		}(accountID)
	})
}

func isAllowedSessionPermissionOrigin(rawOrigin string) bool {
	u, err := url.Parse(strings.TrimSpace(rawOrigin))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return u.Hostname() != ""
	}
	if scheme == "http" {
		h := strings.ToLower(u.Hostname())
		return h == "localhost" || h == "127.0.0.1"
	}
	return false
}

func isHTTPOrHTTPS(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	sc := strings.ToLower(u.Scheme)
	return sc == "https" || sc == "http"
}

func normalizePopupSize(w, h int) (int, int) {
	if w <= 0 {
		w = 540
	} else if w < 380 {
		w = 380
	} else if w > 1240 {
		w = 1240
	}
	if h <= 0 {
		h = 700
	} else if h < 460 {
		h = 460
	} else if h > 920 {
		h = 920
	}
	return w, h
}

// shouldOpenInIsolatedPopup 判断 window.open 请求是否应在当前账号的独立隔离环境中打开：
// OAuth 第三方登录、连接器授权、显式尺寸弹窗及同平台子窗口均保留在当前隔离代理与 Cookie 会话内，普通外链交由系统默认浏览器打开。
func shouldOpenInIsolatedPopup(req mygo.WindowOpenRequest, entryURL string, cookieDomains []string) bool {
	raw := strings.TrimSpace(req.URL)
	low := strings.ToLower(raw)
	if raw == "" || low == "about:blank" || strings.HasPrefix(low, "about:blank#") || strings.HasPrefix(low, "about:blank?") {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return false
	}
	// 页面显式指定弹窗宽高（标准 OAuth / SSO / 连接器授权 / 支付验证弹窗特征）
	if req.Width > 0 || req.Height > 0 {
		return true
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if domainMatchesList(host, parseCookieDomainList(strings.Join(cookieDomains, ","), entryURL)) {
		return true
	}
	oauthHosts := []string{
		"accounts.google.com",
		"appleid.apple.com",
		"github.com",
		"login.microsoftonline.com",
		"login.live.com",
		"account.live.com",
		"meta.com",
		"facebook.com",
		"auth0.com",
		"clerk.accounts.dev",
		"discord.com",
		"slack.com",
		"notion.so",
	}
	for _, oh := range oauthHosts {
		if host == oh || strings.HasSuffix(host, "."+oh) {
			return true
		}
	}
	if strings.HasPrefix(host, "auth.") || strings.HasPrefix(host, "login.") || strings.HasPrefix(host, "sso.") || strings.HasPrefix(host, "id.") {
		return true
	}
	pathAndQuery := strings.ToLower(u.Path + "?" + u.RawQuery)
	for _, kw := range []string{"/oauth", "/authorize", "/auth/", "/login", "/signin", "/sign-in", "/sso", "/connect", "client_id=", "redirect_uri=", "response_type="} {
		if strings.Contains(pathAndQuery, kw) {
			return true
		}
	}
	return false
}

// HandleStageFileDrop 当用户将本地视频、图片或文档拖入右侧对话视图时：
// 优先由网页原生拖拽处理器直接响应（如 Muse / ChatGPT / Claude 等自带拖拽浮层与上传逻辑，绝不二次重复挂载）；
// 若目标自定义站点未实现 JS 拖拽监听但存在 <input type="file">，自动通过 Chromium 零拷贝磁盘流注入文件选择器兜底上传。
func (m *Manager) HandleStageFileDrop(accountID int64, rawPaths []string) {
	if accountID <= 0 || len(rawPaths) == 0 {
		return
	}
	validFiles, validAll := filterExistingDropPaths(rawPaths)
	if len(validAll) == 0 {
		return
	}

	go func() {
		// 留出 130ms 让网页自身 drop 冒泡与 React 状态挂载先完成
		time.Sleep(130 * time.Millisecond)

		s := m.GetSession(accountID)
		if s == nil || s.WebView == nil || s.WebView.IsDestroyed() {
			return
		}
		wv := s.WebView

		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		val, err := wv.Page().EvalContext(ctx, `typeof window.__stQueryDropStatus === 'function' ? window.__stQueryDropStatus() : ""`)
		cancel()
		if err != nil {
			return
		}
		rawStatus, _ := val.(string)
		if rawStatus != "" {
			var st struct {
				Handled    bool `json:"handled"`
				FileInputs int  `json:"fileInputs"`
			}
			if json.Unmarshal([]byte(rawStatus), &st) == nil {
				// 网页自身已原生接收并处理该次拖拽（如 Muse 原生拖入视频/图片/文件），直接收口，绝不二次触发
				if st.Handled || st.FileInputs <= 0 {
					return
				}
			}
		} else {
			return
		}

		if len(validFiles) == 0 {
			return
		}

		// 目标页面未实现 JS drop 处理但存在可用 <input type="file">：启用一次性原生 FileChooser 磁盘直传兜底
		var unsubOnce sync.Once
		var unsub func()
		doneCh := make(chan struct{})
		closeUnsub := func() {
			unsubOnce.Do(func() {
				if unsub != nil {
					unsub()
				}
				close(doneCh)
			})
		}

		unsub = wv.Page().OnFileChooser(func(fc *mygo.FileChooser) {
			defer func() {
				go closeUnsub()
			}()
			candidates := validFiles
			if fc.AllowsDirectories() {
				candidates = validAll
			}
			if len(candidates) == 0 {
				fc.Cancel()
				return
			}
			if !fc.IsMultiple() && len(candidates) > 1 {
				candidates = candidates[:1]
			}
			if err := fc.SetFiles(candidates...); err != nil {
				fc.Cancel()
			}
		})

		fingerprint.EvalWithUserGesture(wv, `(function(){
			var list = Array.from(document.querySelectorAll('input[type="file"]:not([disabled])'));
			if (list.length === 0) return false;
			var best = list.find(function(el){ return el.multiple; }) || list[0];
			best.click();
			return true;
		})()`)

		select {
		case <-doneCh:
		case <-time.After(1500 * time.Millisecond):
			closeUnsub()
		}
	}()
}

func filterExistingDropPaths(rawPaths []string) (filesOnly []string, allValid []string) {
	seen := make(map[string]bool, len(rawPaths))
	for _, p := range rawPaths {
		cleaned := filepath.Clean(strings.TrimSpace(p))
		if cleaned == "" || !filepath.IsAbs(cleaned) || seen[cleaned] {
			continue
		}
		info, err := os.Stat(cleaned)
		if err != nil {
			continue
		}
		seen[cleaned] = true
		allValid = append(allValid, cleaned)
		if !info.IsDir() {
			filesOnly = append(filesOnly, cleaned)
		}
	}
	return filesOnly, allValid
}
