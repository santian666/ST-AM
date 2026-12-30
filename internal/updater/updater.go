package updater

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"fymuse/internal/proxy"
	"fymuse/internal/store"
)

const (
	DefaultGitHubOwner = "santian666"
	DefaultGitHubRepo  = "ST-AM"
)

// ReleaseAsset 描述 GitHub Release 中的单个可下载产物
type ReleaseAsset struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
	Digest      string `json:"digest"` // 例如 "sha256:8d89fd..."
	IsZip       bool   `json:"-"`
	IsSetup     bool   `json:"-"`
}

// ReleaseInfo 描述检测到的远程最新版本信息
type ReleaseInfo struct {
	TagName     string
	Version     string
	Title       string
	Notes       string
	HTMLURL     string
	PublishedAt string
	BestAsset   ReleaseAsset
	HasUpdate   bool
}

// Status 描述更新器当前对 UI 暴露的响应式状态快照
type Status struct {
	CurrentVersion string
	LatestVersion  string
	ReleaseURL     string
	SummaryNote    string
	Checking       bool
	HasUpdate      bool
	Downloading    bool
	DownloadPct    int
	DownloadedMB   float64
	TotalMB        float64
	ReadyRestart   bool
	ErrText        string
	CheckedAt      int64
}

// Service 管理后台定时/手动 GitHub 版本检测、断点防损流式下载、SHA-256 校验与原地覆盖热重启
type Service struct {
	mu         sync.Mutex
	st         *store.Store
	currentVer string
	owner      string
	repo       string
	apiBaseURL string // 默认 https://api.github.com，支持单测注入模拟服务
	webBaseURL string // 默认 https://github.com

	status   Status
	latest   *ReleaseInfo
	onChange func(Status)
	onQuit   func()
	stopCh   chan struct{}
	stopOnce sync.Once
}

func NewService(st *store.Store, currentVersion string, onChange func(Status), onQuit func()) *Service {
	cleanCur := NormalizeVersion(currentVersion)
	if cleanCur == "" {
		cleanCur = "0.0.1"
	}
	return &Service{
		st:         st,
		currentVer: cleanCur,
		owner:      DefaultGitHubOwner,
		repo:       DefaultGitHubRepo,
		apiBaseURL: "https://api.github.com",
		webBaseURL: "https://github.com",
		status: Status{
			CurrentVersion: cleanCur,
		},
		onChange: onChange,
		onQuit:   onQuit,
		stopCh:   make(chan struct{}),
	}
}

// CleanupOldArtifacts 启动后异步清理上一次原地覆盖更新遗留的 .old / .bak / .new 临时文件
func CleanupOldArtifacts() {
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return
	}
	exePath, _ = filepath.EvalSymlinks(exePath)
	if exePath == "" {
		return
	}
	for _, suffix := range []string{".old", ".bak", ".new"} {
		_ = os.Remove(exePath + suffix)
	}
	dir := filepath.Dir(exePath)
	_ = os.Remove(filepath.Join(dir, "version.json.new"))
}

// StartAutoCheckLoop 启动后延迟静默检测一次新版本，之后每 4 小时后台巡检一次
func (s *Service) StartAutoCheckLoop(onFoundNew func(ReleaseInfo)) {
	go func() {
		CleanupOldArtifacts()
		select {
		case <-s.stopCh:
			return
		case <-time.After(2500 * time.Millisecond):
		}
		notifiedVer := ""
		checkOnce := func() {
			info, err := s.CheckLatest(false)
			if err == nil && info.HasUpdate && info.Version != notifiedVer {
				notifiedVer = info.Version
				if onFoundNew != nil {
					onFoundNew(info)
				}
			}
		}
		checkOnce()

		ticker := time.NewTicker(4 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				checkOnce()
			}
		}
	}()
}

func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
}

func (s *Service) Snapshot() Status {
	s.mu.Lock()
	st := s.status
	s.mu.Unlock()
	return st
}

func (s *Service) emit(mut func(*Status)) {
	s.mu.Lock()
	mut(&s.status)
	snap := s.status
	cb := s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// NormalizeVersion 去除前缀 v/V 与首尾空白
func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return strings.TrimSpace(v)
}

// CompareVersions 语义化比较两个版本号：a > b 返回 1，a < b 返回 -1，相等返回 0
func CompareVersions(a, b string) int {
	na := strings.SplitN(NormalizeVersion(a), "-", 2)[0]
	nb := strings.SplitN(NormalizeVersion(b), "-", 2)[0]
	pa := strings.Split(na, ".")
	pb := strings.Split(nb, ".")
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(strings.TrimSpace(pa[i]))
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(strings.TrimSpace(pb[i]))
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}

func extractFirstSummaryLine(notes string) string {
	for _, rawLine := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		l := strings.TrimSpace(rawLine)
		l = strings.TrimLeft(l, "#-*>` ")
		if l == "" || strings.HasPrefix(l, "ST多账号管理") || strings.HasPrefix(l, "核心功能") || strings.HasPrefix(l, "安装包") {
			continue
		}
		r := []rune(l)
		if len(r) > 42 {
			return string(r[:42]) + "…"
		}
		return l
	}
	return ""
}

// pickBestWindowsAsset 优先挑选免安装 Portable.zip（可直接在进程内流式解包做 Windows 原子重命名无感覆盖），其次回退 Setup.exe 静默覆盖安装
func pickBestWindowsAsset(assets []ReleaseAsset, ver string, webBase, owner, repo string) ReleaseAsset {
	var portableZip *ReleaseAsset
	var directExe *ReleaseAsset
	var setupExe *ReleaseAsset

	for i := range assets {
		a := &assets[i]
		ln := strings.ToLower(strings.TrimSpace(a.Name))
		switch {
		case strings.HasSuffix(ln, ".zip") && (strings.Contains(ln, "portable") || strings.Contains(ln, "windows") || strings.Contains(ln, "st-am")):
			a.IsZip = true
			if portableZip == nil {
				portableZip = a
			}
		case strings.HasSuffix(ln, ".exe") && (strings.Contains(ln, "setup") || strings.Contains(ln, "install")):
			a.IsSetup = true
			if setupExe == nil {
				setupExe = a
			}
		case strings.HasSuffix(ln, ".exe"):
			if directExe == nil {
				directExe = a
			}
		}
	}
	if portableZip != nil {
		return *portableZip
	}
	if directExe != nil {
		return *directExe
	}
	if setupExe != nil {
		return *setupExe
	}
	// 兜底按标准命名构造下载链接（配合 releases/latest 302 重定向免 API 限流场景）
	if ver != "" {
		return ReleaseAsset{
			Name:        fmt.Sprintf("ST-AM-%s-Windows-x64-Portable.zip", ver),
			DownloadURL: fmt.Sprintf("%s/%s/%s/releases/download/v%s/ST-AM-%s-Windows-x64-Portable.zip", strings.TrimRight(webBase, "/"), owner, repo, ver, ver),
			IsZip:       true,
		}
	}
	return ReleaseAsset{}
}

func (s *Service) candidateHTTPClients(timeout time.Duration) []*http.Client {
	clients := []*http.Client{
		{
			Transport: &http.Transport{
				ResponseHeaderTimeout: 12 * time.Second,
			},
			Timeout: timeout,
		},
	}
	if s.st != nil {
		if proxies, err := s.st.ListProxies(store.ProxyFilter{Limit: 30}); err == nil {
			added := 0
			for _, p := range proxies {
				if p.Host == "" || p.Port <= 0 || p.Status == "fail" {
					continue
				}
				if p.Status == "ok" || added == 0 {
					clients = append(clients, proxy.NewUpstreamHTTPClient(p, timeout))
					added++
					if added >= 2 {
						break
					}
				}
			}
		}
	}
	return clients
}

// CheckLatest 检测 GitHub 仓库最新正式版 Release（直连受阻时自动借道代理池可用节点重试）
func (s *Service) CheckLatest(manual bool) (ReleaseInfo, error) {
	s.mu.Lock()
	if s.status.Checking || s.status.Downloading {
		cur := s.latest
		s.mu.Unlock()
		if cur != nil {
			return *cur, nil
		}
		return ReleaseInfo{}, nil
	}
	s.status.Checking = true
	if manual {
		s.status.ErrText = ""
	}
	snap := s.status
	cb := s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}

	var lastErr error
	var info ReleaseInfo
	for _, cli := range s.candidateHTTPClients(15 * time.Second) {
		res, err := s.fetchLatestViaAPI(cli)
		if err != nil {
			res, err = s.fetchLatestViaRedirect(cli)
		}
		if err == nil && res.Version != "" {
			info = res
			lastErr = nil
			break
		}
		if err != nil {
			lastErr = err
		}
	}

	if lastErr != nil {
		s.emit(func(st *Status) {
			st.Checking = false
			st.ErrText = "连接 GitHub 检测更新失败，请检查网络或代理池"
		})
		return ReleaseInfo{}, lastErr
	}

	info.HasUpdate = CompareVersions(info.Version, s.currentVer) > 0
	summary := extractFirstSummaryLine(info.Notes)

	s.mu.Lock()
	cp := info
	s.latest = &cp
	s.mu.Unlock()

	s.emit(func(st *Status) {
		st.Checking = false
		st.ErrText = ""
		st.LatestVersion = info.Version
		st.ReleaseURL = info.HTMLURL
		st.SummaryNote = summary
		st.HasUpdate = info.HasUpdate
		st.CheckedAt = time.Now().Unix()
	})
	return info, nil
}

func (s *Service) fetchLatestViaAPI(cli *http.Client) (ReleaseInfo, error) {
	url := fmt.Sprintf("%s/repos/%s/%s/releases/latest", strings.TrimRight(s.apiBaseURL, "/"), s.owner, s.repo)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return ReleaseInfo{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ST-MultiAccount-Updater/"+s.currentVer)

	resp, err := cli.Do(req)
	if err != nil {
		return ReleaseInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}

	var payload struct {
		TagName     string         `json:"tag_name"`
		Name        string         `json:"name"`
		Body        string         `json:"body"`
		HTMLURL     string         `json:"html_url"`
		PublishedAt string         `json:"published_at"`
		Draft       bool           `json:"draft"`
		Prerelease  bool           `json:"prerelease"`
		Assets      []ReleaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload); err != nil {
		return ReleaseInfo{}, err
	}
	ver := NormalizeVersion(payload.TagName)
	if ver == "" {
		return ReleaseInfo{}, errors.New("未解析到有效版本号")
	}
	best := pickBestWindowsAsset(payload.Assets, ver, s.webBaseURL, s.owner, s.repo)
	return ReleaseInfo{
		TagName:     payload.TagName,
		Version:     ver,
		Title:       payload.Name,
		Notes:       payload.Body,
		HTMLURL:     payload.HTMLURL,
		PublishedAt: payload.PublishedAt,
		BestAsset:   best,
	}, nil
}

func (s *Service) fetchLatestViaRedirect(cli *http.Client) (ReleaseInfo, error) {
	noRedir := *cli
	noRedir.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	latestURL := fmt.Sprintf("%s/%s/%s/releases/latest", strings.TrimRight(s.webBaseURL, "/"), s.owner, s.repo)
	req, err := http.NewRequest(http.MethodGet, latestURL, nil)
	if err != nil {
		return ReleaseInfo{}, err
	}
	req.Header.Set("User-Agent", "ST-MultiAccount-Updater/"+s.currentVer)
	resp, err := noRedir.Do(req)
	if err != nil {
		return ReleaseInfo{}, err
	}
	defer resp.Body.Close()

	loc := resp.Header.Get("Location")
	idx := strings.Index(loc, "/releases/tag/")
	if idx < 0 {
		return ReleaseInfo{}, errors.New("未获取到 Release 重定向标签")
	}
	tag := strings.TrimSpace(strings.Split(loc[idx+len("/releases/tag/"):], "?")[0])
	ver := NormalizeVersion(tag)
	if ver == "" {
		return ReleaseInfo{}, errors.New("重定向标签无有效版本号")
	}
	htmlURL := fmt.Sprintf("%s/%s/%s/releases/tag/%s", strings.TrimRight(s.webBaseURL, "/"), s.owner, s.repo, tag)
	best := pickBestWindowsAsset(nil, ver, s.webBaseURL, s.owner, s.repo)
	return ReleaseInfo{
		TagName:   tag,
		Version:   ver,
		Title:     "ST多账号管理 v" + ver,
		HTMLURL:   htmlURL,
		BestAsset: best,
	}, nil
}

// StartDownloadAndApply 异步下载最新版本安装包/便携包，校验 SHA-256 与 PE 完整性后原地覆盖旧版并自动重启
func (s *Service) StartDownloadAndApply(onResult func(err error)) {
	s.CheckAndApplyLatest(nil, nil, onResult)
}

// CheckAndApplyLatest 仅针对 GitHub 最新正式版（releases/latest）一步完成「检测最新版 → 自动下载 → 校验覆盖 → 自动重启」，省去先检测再点更新两步操作
func (s *Service) CheckAndApplyLatest(
	onAlreadyLatest func(curVer string),
	onStartingDownload func(latestVer string),
	onResult func(err error),
) {
	s.mu.Lock()
	if s.status.Checking || s.status.Downloading {
		s.mu.Unlock()
		return
	}
	info := s.latest
	curVer := s.currentVer
	s.mu.Unlock()

	go func() {
		var rel ReleaseInfo
		if info != nil && info.HasUpdate && info.BestAsset.DownloadURL != "" {
			rel = *info
		} else {
			checked, err := s.CheckLatest(true)
			if err != nil {
				if onResult != nil {
					onResult(err)
				}
				return
			}
			if !checked.HasUpdate {
				if onAlreadyLatest != nil {
					onAlreadyLatest(curVer)
				}
				return
			}
			rel = checked
		}

		if onStartingDownload != nil {
			onStartingDownload(rel.Version)
		}

		exePath, err := os.Executable()
		if err != nil {
			s.emit(func(st *Status) { st.ErrText = "定位当前程序路径失败: " + err.Error() })
			if onResult != nil {
				onResult(err)
			}
			return
		}
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
			exePath = resolved
		}

		if err := s.DownloadAndApplyToExecutable(rel, exePath, true); err != nil {
			s.emit(func(st *Status) {
				st.Downloading = false
				st.ErrText = err.Error()
			})
			if onResult != nil {
				onResult(err)
			}
			return
		}
		if onResult != nil {
			onResult(nil)
		}
	}()
}

// DownloadAndApplyToExecutable 下载指定版本产物，验证 SHA-256 与可执行头后对目标 exePath 执行无损覆盖替换（保留 data/ 目录）
func (s *Service) DownloadAndApplyToExecutable(rel ReleaseInfo, targetExePath string, relaunch bool) error {
	asset := rel.BestAsset
	if asset.DownloadURL == "" {
		return errors.New("新版本未附带可下载的 Windows 安装包")
	}

	s.emit(func(st *Status) {
		st.Downloading = true
		st.DownloadPct = 0
		st.DownloadedMB = 0
		st.TotalMB = float64(asset.Size) / (1024 * 1024)
		st.ErrText = ""
	})

	tmpDownload, err := os.CreateTemp("", "st-am-update-*")
	if err != nil {
		return fmt.Errorf("创建临时更新文件失败: %w", err)
	}
	tmpDownloadPath := tmpDownload.Name()
	_ = tmpDownload.Close()
	defer func() {
		if !asset.IsSetup {
			_ = os.Remove(tmpDownloadPath)
		}
	}()

	var dlErr error
	for _, cli := range s.candidateHTTPClients(8 * time.Minute) {
		dlErr = s.downloadFileWithProgress(cli, asset.DownloadURL, tmpDownloadPath, asset.Size, asset.Digest)
		if dlErr == nil {
			break
		}
	}
	if dlErr != nil {
		_ = os.Remove(tmpDownloadPath)
		return fmt.Errorf("下载更新包失败: %w", dlErr)
	}

	exeDir := filepath.Dir(targetExePath)
	if asset.IsSetup {
		setupPath := tmpDownloadPath + ".exe"
		if err := os.Rename(tmpDownloadPath, setupPath); err != nil {
			return fmt.Errorf("准备安装程序失败: %w", err)
		}
		if err := verifyPEExecutable(setupPath, 256*1024); err != nil {
			_ = os.Remove(setupPath)
			return err
		}
		s.emit(func(st *Status) {
			st.Downloading = false
			st.DownloadPct = 100
			st.ReadyRestart = true
		})
		if relaunch {
			return s.launchExternalSetupAndQuit(setupPath, exeDir, targetExePath)
		}
		return nil
	}

	newExeStage := targetExePath + ".new"
	newVerStage := filepath.Join(exeDir, "version.json.new")
	_ = os.Remove(newExeStage)
	_ = os.Remove(newVerStage)

	if asset.IsZip {
		if err := extractPortableZip(tmpDownloadPath, newExeStage, newVerStage); err != nil {
			_ = os.Remove(newExeStage)
			_ = os.Remove(newVerStage)
			return err
		}
	} else {
		if err := copyFileAtomic(tmpDownloadPath, newExeStage); err != nil {
			return fmt.Errorf("写入新版本主程序失败: %w", err)
		}
	}

	if err := verifyPEExecutable(newExeStage, 512); err != nil {
		_ = os.Remove(newExeStage)
		_ = os.Remove(newVerStage)
		return err
	}

	// Windows NTFS 支持直接将正在运行的 .exe 重命名为 .exe.old，再将校验通过的 .exe.new 原子替换为正式 .exe
	oldBackup := targetExePath + ".old"
	_ = os.Remove(oldBackup)
	inPlaceOK := false
	if _, statErr := os.Stat(targetExePath); statErr == nil {
		if err := os.Rename(targetExePath, oldBackup); err == nil {
			if err2 := os.Rename(newExeStage, targetExePath); err2 == nil {
				inPlaceOK = true
			} else {
				// 秒级回滚旧版，严防半成品导致无法启动
				_ = os.Rename(oldBackup, targetExePath)
				_ = os.Remove(newExeStage)
				return fmt.Errorf("覆盖新版本失败（已自动回滚旧版）: %w", err2)
			}
		}
	} else if err := os.Rename(newExeStage, targetExePath); err == nil {
		inPlaceOK = true
	}

	if _, err := os.Stat(newVerStage); err == nil {
		_ = os.Rename(newVerStage, filepath.Join(exeDir, "version.json"))
	}

	s.emit(func(st *Status) {
		st.Downloading = false
		st.DownloadPct = 100
		st.ReadyRestart = true
	})

	if !relaunch {
		if !inPlaceOK {
			return errors.New("目标文件被锁定，无法直接覆盖")
		}
		_ = os.Remove(oldBackup)
		return nil
	}

	if inPlaceOK {
		return s.relaunchReplacedExeAndQuit(targetExePath, oldBackup)
	}
	return s.launchDeferredSwapAndQuit(newExeStage, targetExePath)
}

func (s *Service) downloadFileWithProgress(cli *http.Client, downloadURL, destPath string, expectedSize int64, expectedDigest string) error {
	req, err := http.NewRequest(http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ST-MultiAccount-Updater/"+s.currentVer)

	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	hasher := sha256.New()
	mw := io.MultiWriter(out, hasher)
	buf := make([]byte, 64*1024)
	var written int64
	lastEmit := time.Now()

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := mw.Write(buf[:n]); wErr != nil {
				_ = out.Close()
				return wErr
			}
			written += int64(n)
			if time.Since(lastEmit) >= 90*time.Millisecond {
				lastEmit = time.Now()
				pct := 0
				if total > 0 {
					pct = int(written * 100 / total)
					if pct > 99 {
						pct = 99
					}
				}
				dlMB := float64(written) / (1024 * 1024)
				totMB := float64(total) / (1024 * 1024)
				s.emit(func(st *Status) {
					st.DownloadPct = pct
					st.DownloadedMB = dlMB
					if totMB > 0 {
						st.TotalMB = totMB
					}
				})
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = out.Close()
			return rErr
		}
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}

	if expectedSize > 0 && written != expectedSize {
		return fmt.Errorf("下载文件大小不完整 (%d / %d 字节)", written, expectedSize)
	}
	wantSHA := strings.TrimSpace(expectedDigest)
	if strings.HasPrefix(strings.ToLower(wantSHA), "sha256:") {
		wantHex := strings.ToLower(strings.TrimSpace(wantSHA[len("sha256:"):]))
		gotHex := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
		if wantHex != "" && gotHex != wantHex {
			return fmt.Errorf("更新包 SHA-256 校验未通过 (期望 %s，实际 %s)", wantHex[:12], gotHex[:12])
		}
	}
	return nil
}

func extractPortableZip(zipPath, destExePath, destVerPath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("解析更新压缩包失败: %w", err)
	}
	defer zr.Close()

	foundExe := false
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(f.Name))
		if strings.HasSuffix(base, ".exe") && !strings.Contains(base, "uninstall") {
			if err := extractZipEntry(f, destExePath, 150*1024*1024); err != nil {
				return fmt.Errorf("解压新版主程序失败: %w", err)
			}
			foundExe = true
		} else if base == "version.json" && destVerPath != "" {
			_ = extractZipEntry(f, destVerPath, 64*1024)
		}
	}
	if !foundExe {
		return errors.New("更新压缩包内未找到可执行主程序 (.exe)")
	}
	return nil
}

func extractZipEntry(zf *zip.File, destPath string, maxBytes int64) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, maxBytes)); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func verifyPEExecutable(path string, minBytes int64) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取新版本文件失败: %w", err)
	}
	if fi.Size() < minBytes {
		return fmt.Errorf("下载的更新包文件体积异常 (%d 字节)", fi.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var magic [2]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return errors.New("读取可执行文件头失败")
	}
	if magic[0] != 'M' || magic[1] != 'Z' {
		return errors.New("更新包不是有效的 Windows 可执行程序")
	}
	return nil
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// relaunchReplacedExeAndQuit 在已完成原地原子重命名替换后，启动后台守护脚本等待当前旧进程释放单实例锁并自动拉起新版主程序
func (s *Service) relaunchReplacedExeAndQuit(targetExePath, oldBackupPath string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	pid := os.Getpid()
	psCmd := fmt.Sprintf(
		"$ErrorActionPreference='SilentlyContinue'; Wait-Process -Id %d -Timeout 12; Start-Sleep -Milliseconds 350; Remove-Item -Force %s; Start-Process -FilePath %s",
		pid, psQuote(oldBackupPath), psQuote(targetExePath),
	)
	if err := startHiddenPowerShell(psCmd); err != nil {
		return fmt.Errorf("启动更新重启助手失败: %w", err)
	}
	if s.onQuit != nil {
		s.onQuit()
	}
	return nil
}

func (s *Service) launchDeferredSwapAndQuit(newExeStage, targetExePath string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	pid := os.Getpid()
	bakPath := targetExePath + ".bak"
	psCmd := fmt.Sprintf(
		"$ErrorActionPreference='Stop'; "+
			"try { Wait-Process -Id %d -Timeout 15 } catch {}; "+
			"Start-Sleep -Milliseconds 400; "+
			"if (Test-Path %s) { Move-Item -Force %s %s }; "+
			"try { Move-Item -Force %s %s } catch { if (Test-Path %s) { Move-Item -Force %s %s }; exit 1 }; "+
			"Remove-Item -Force %s -ErrorAction SilentlyContinue; "+
			"Start-Process -FilePath %s",
		pid,
		psQuote(targetExePath), psQuote(targetExePath), psQuote(bakPath),
		psQuote(newExeStage), psQuote(targetExePath),
		psQuote(bakPath), psQuote(bakPath), psQuote(targetExePath),
		psQuote(bakPath),
		psQuote(targetExePath),
	)
	if err := startHiddenPowerShell(psCmd); err != nil {
		return fmt.Errorf("启动离线替换助手失败: %w", err)
	}
	if s.onQuit != nil {
		s.onQuit()
	}
	return nil
}

func (s *Service) launchExternalSetupAndQuit(setupPath, installDir, targetExePath string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	pid := os.Getpid()
	// NSIS 静默覆盖安装参数：/S 静默升级（保留 data/），/D=指定当前程序所在目录（必须置于最末且不加引号）
	psCmd := fmt.Sprintf(
		"$ErrorActionPreference='SilentlyContinue'; "+
			"Wait-Process -Id %d -Timeout 15; "+
			"Start-Sleep -Milliseconds 400; "+
			"$p = Start-Process -FilePath %s -ArgumentList '/S', ('/D=' + %s) -Wait -PassThru; "+
			"Remove-Item -Force %s; "+
			"Start-Process -FilePath %s",
		pid, psQuote(setupPath), psQuote(installDir), psQuote(setupPath), psQuote(targetExePath),
	)
	if err := startHiddenPowerShell(psCmd); err != nil {
		return fmt.Errorf("启动静默升级安装包失败: %w", err)
	}
	if s.onQuit != nil {
		s.onQuit()
	}
	return nil
}
