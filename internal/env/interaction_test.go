package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fymuse/internal/fingerprint"

	"github.com/egoist/mygo"
)

func TestSessionInteractionRouting(t *testing.T) {
	if !isAllowedSessionPermissionOrigin("https://muse.ai/chat") {
		t.Fatal("https origin should be allowed for session permissions")
	}
	if !isAllowedSessionPermissionOrigin("http://localhost:3000") {
		t.Fatal("localhost should be allowed for session permissions")
	}
	if isAllowedSessionPermissionOrigin("file:///C:/Windows/System32/cmd.exe") {
		t.Fatal("file:// origin must not be allowed for session permissions")
	}

	cookieDoms := []string{"muse.ai", "meta.ai", "auth.meta.com"}
	// 1. OAuth 登录弹窗必须留在当前账号独立隔离环境中
	if !shouldOpenInIsolatedPopup(mygo.WindowOpenRequest{
		URL:           "https://accounts.google.com/o/oauth2/v2/auth?client_id=123",
		UserInitiated: true,
	}, "https://muse.ai/", cookieDoms) {
		t.Fatal("Google OAuth popup must stay inside isolated account session")
	}
	// 2. 显式尺寸连接器弹窗必须留在当前账号独立隔离环境中
	if !shouldOpenInIsolatedPopup(mygo.WindowOpenRequest{
		URL:           "https://example-connector.com/connect",
		Width:         520,
		Height:        680,
		UserInitiated: true,
	}, "https://muse.ai/", cookieDoms) {
		t.Fatal("Sized window.open popup must stay inside isolated account session")
	}
	// 3. about:blank 延迟跳转弹窗必须留在当前账号独立隔离环境中
	if !shouldOpenInIsolatedPopup(mygo.WindowOpenRequest{
		URL:           "about:blank",
		UserInitiated: true,
	}, "https://muse.ai/", cookieDoms) {
		t.Fatal("about:blank popup must stay inside isolated account session")
	}
	// 4. 普通外部参考链接应交由系统外部浏览器打开，不在隔离弹窗中拦截
	if shouldOpenInIsolatedPopup(mygo.WindowOpenRequest{
		URL:           "https://en.wikipedia.org/wiki/Go_(programming_language)",
		UserInitiated: true,
	}, "https://muse.ai/", cookieDoms) {
		t.Fatal("Plain external reference link should open in system browser")
	}

	tmpDir := t.TempDir()
	mp4File := filepath.Join(tmpDir, "clip.mp4")
	if err := os.WriteFile(mp4File, []byte("ftypmp42"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(tmpDir, "folder")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	filesOnly, allValid := filterExistingDropPaths([]string{mp4File, mp4File, subDir, filepath.Join(tmpDir, "missing.mp4")})
	if len(filesOnly) != 1 || filesOnly[0] != mp4File {
		t.Fatalf("unexpected filesOnly: %v", filesOnly)
	}
	if len(allValid) != 2 {
		t.Fatalf("unexpected allValid: %v", allValid)
	}

	preload := fingerprint.BuildPreloadScript(fingerprint.BuildProfileWithSeed("env_test", "seed1", 101, "US", "Los Angeles", "America/Los_Angeles", 34.05, -118.24, true, "proxy_only", ""))
	if !strings.Contains(preload, "__stQueryDropStatus") || !strings.Contains(preload, "pastHostBridge") {
		t.Fatal("preload script missing native drag-and-drop bridge passthrough guard")
	}
}
