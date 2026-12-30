package updater

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func buildMockPortableZip(t *testing.T, fakeExePayload []byte, ver string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	ew, err := zw.Create("ST多账号管理.exe")
	if err != nil {
		t.Fatalf("create exe zip entry: %v", err)
	}
	if _, err := ew.Write(fakeExePayload); err != nil {
		t.Fatalf("write exe entry: %v", err)
	}

	vw, err := zw.Create("version.json")
	if err != nil {
		t.Fatalf("create version.json entry: %v", err)
	}
	_, _ = vw.Write([]byte(`{"name":"ST多账号管理","version":"` + ver + `"}`))

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, "sha256:" + hex.EncodeToString(sum[:])
}

func TestCompareVersions(t *testing.T) {
	if CompareVersions("0.0.2", "0.0.1") <= 0 {
		t.Fatalf("expected 0.0.2 > 0.0.1")
	}
	if CompareVersions("v0.0.10", "v0.0.2") <= 0 {
		t.Fatalf("expected v0.0.10 > v0.0.2")
	}
	if CompareVersions("v0.0.2", "0.0.2") != 0 {
		t.Fatalf("expected v0.0.2 == 0.0.2")
	}
	if CompareVersions("0.0.1", "0.1.0") >= 0 {
		t.Fatalf("expected 0.0.1 < 0.1.0")
	}
}

func TestCheckDownloadVerifyAndAtomicOverwritePreservingData(t *testing.T) {
	// 构造带合法 Windows PE "MZ" 头且 >= 512 字节的新版二进制模拟载荷
	newExeBytes := append([]byte{'M', 'Z'}, bytes.Repeat([]byte("NEW_RELEASE_V009_PAYLOAD_"), 40)...)
	zipBytes, digest := buildMockPortableZip(t, newExeBytes, "0.0.9")

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/santian666/ST-AM/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.0.9",
				"name":     "ST多账号管理 v0.0.9",
				"body":     "## 更新内容\n- 新增 GitHub 自动检测更新与一键覆盖升级",
				"html_url": srvURL + "/releases/v0.0.9",
				"assets": []map[string]any{
					{
						"name":                 "ST-AM-0.0.9-Windows-x64-Portable.zip",
						"browser_download_url": srvURL + "/download/ST-AM-0.0.9-Windows-x64-Portable.zip",
						"size":                 len(zipBytes),
						"digest":               digest,
					},
				},
			})
		case "/download/ST-AM-0.0.9-Windows-x64-Portable.zip":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	// 准备模拟安装目录：包含旧版主程序与必须无损保留的 data/st_accounts.db
	appDir := t.TempDir()
	oldExePath := filepath.Join(appDir, "ST多账号管理.exe")
	oldBytes := append([]byte{'M', 'Z'}, bytes.Repeat([]byte("OLD_V002_"), 64)...)
	if err := os.WriteFile(oldExePath, oldBytes, 0o755); err != nil {
		t.Fatalf("write old exe: %v", err)
	}
	dataDir := filepath.Join(appDir, "data")
	_ = os.MkdirAll(dataDir, 0o755)
	userDBPath := filepath.Join(dataDir, "st_accounts.db")
	if err := os.WriteFile(userDBPath, []byte("PRECIOUS_USER_ACCOUNTS_AND_PROXIES"), 0o644); err != nil {
		t.Fatalf("write user db: %v", err)
	}

	svc := NewService(nil, "0.0.2", nil, nil)
	svc.apiBaseURL = srv.URL
	svc.webBaseURL = srv.URL

	rel, err := svc.CheckLatest(true)
	if err != nil {
		t.Fatalf("CheckLatest failed: %v", err)
	}
	if !rel.HasUpdate || rel.Version != "0.0.9" {
		t.Fatalf("expected HasUpdate=true and version 0.0.9, got %+v", rel)
	}
	snap := svc.Snapshot()
	if !snap.HasUpdate || snap.LatestVersion != "0.0.9" {
		t.Fatalf("unexpected service status snapshot: %+v", snap)
	}

	// 执行流式下载、SHA-256 校验、ZIP 解包与原地原子覆盖
	if err := svc.DownloadAndApplyToExecutable(rel, oldExePath, false); err != nil {
		t.Fatalf("DownloadAndApplyToExecutable failed: %v", err)
	}

	replacedBytes, err := os.ReadFile(oldExePath)
	if err != nil {
		t.Fatalf("read replaced exe: %v", err)
	}
	if !bytes.Equal(replacedBytes, newExeBytes) {
		t.Fatalf("executable was not overwritten with new v0.0.9 payload")
	}

	// 确认用户 data/st_accounts.db 100% 完好无损
	preservedDB, err := os.ReadFile(userDBPath)
	if err != nil || string(preservedDB) != "PRECIOUS_USER_ACCOUNTS_AND_PROXIES" {
		t.Fatalf("user data/st_accounts.db must remain 100%% intact during in-place update!")
	}

	// 验证篡改 SHA-256 时严格拦截，绝不覆盖损坏旧版程序
	badRel := rel
	badRel.BestAsset.Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if err := svc.DownloadAndApplyToExecutable(badRel, oldExePath, false); err == nil {
		t.Fatalf("expected tampered SHA-256 digest to be rejected!")
	}
	stillClean, _ := os.ReadFile(oldExePath)
	if !bytes.Equal(stillClean, newExeBytes) {
		t.Fatalf("failed update must NEVER corrupt existing executable!")
	}

	// 验证一步式 CheckAndApplyLatest：当本地已是最新版 (0.0.9 == v0.0.9) 时，直接回调 onAlreadyLatest 提示，不重复下载
	svcLatest := NewService(nil, "0.0.9", nil, nil)
	svcLatest.apiBaseURL = srv.URL
	svcLatest.webBaseURL = srv.URL
	alreadyCh := make(chan string, 1)
	svcLatest.CheckAndApplyLatest(
		func(curVer string) { alreadyCh <- curVer },
		func(latestVer string) { t.Errorf("unexpected download start for already-latest version %s", latestVer) },
		func(err error) { t.Errorf("unexpected error: %v", err) },
	)
	if gotVer := <-alreadyCh; gotVer != "0.0.9" {
		t.Fatalf("expected already-latest callback with 0.0.9, got %q", gotVer)
	}
}
