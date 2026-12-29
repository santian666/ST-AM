package fingerprint

import (
	"fmt"
	"strings"
	"testing"
)

func TestBuildProfileRandomPerAccountAndPersistent(t *testing.T) {
	p1a := BuildProfileWithSeed("env_acc_001", "fp_9f81a2c3d4e501", 0, "US", "Los Angeles", "", 0, 0, true, WebRTCModeProxyOnly, "")
	p1b := BuildProfileWithSeed("env_acc_001", "fp_9f81a2c3d4e501", 0, "US", "Los Angeles", "", 0, 0, true, WebRTCModeProxyOnly, "")
	if p1a.Seed != p1b.Seed || p1a.AudioSeed != p1b.AudioSeed || p1a.UserAgent != p1b.UserAgent || p1a.WebGLRenderer != p1b.WebGLRenderer || p1a.Latitude != p1b.Latitude {
		t.Fatalf("same account fpSeed must yield 100%% identical persisted fingerprint across restarts")
	}
	if p1a.Timezone != "America/Los_Angeles" || p1a.Locale != "en-US" {
		t.Fatalf("expected US/Los Angeles to map to America/Los_Angeles + en-US, got tz=%q loc=%q", p1a.Timezone, p1a.Locale)
	}
	if strings.Contains(p1a.UserAgent, "Edg/") {
		t.Fatalf("UserAgent must strip WebView2 Edg/ token: %s", p1a.UserAgent)
	}

	// 验证批量创建 30 个账号的硬件指纹绝不雷同（每个账号拥有独立随机的画布盐、声卡盐、显卡、CPU/内存与 Chrome 版本分布）
	seenCanvas := make(map[uint32]bool)
	seenAudio := make(map[uint32]bool)
	seenGPUs := make(map[string]bool)
	seenChrome := make(map[int]bool)
	seenSummaries := make(map[string]bool)
	for i := 0; i < 30; i++ {
		uid := fmt.Sprintf("env_batch_%03d", i)
		fpSeed := fmt.Sprintf("fp_crypto_rand_%03d_%x", i, (i+1)*0x9E3779B9)
		p := BuildProfileWithSeed(uid, fpSeed, 0, "US", "", "", 0, 0, true, WebRTCModeProxyOnly, "")
		if seenCanvas[p.Seed] {
			t.Fatalf("duplicate Canvas seed across batch accounts at #%d", i)
		}
		if seenAudio[p.AudioSeed] {
			t.Fatalf("duplicate Audio seed across batch accounts at #%d", i)
		}
		seenCanvas[p.Seed] = true
		seenAudio[p.AudioSeed] = true
		seenGPUs[p.GPUShortName] = true
		seenChrome[p.ChromeMajor] = true
		seenSummaries[p.DetailLabel()] = true
	}
	if len(seenGPUs) < 8 || len(seenChrome) < 4 || len(seenSummaries) < 28 {
		t.Fatalf("insufficient hardware diversity across 30 accounts: gpus=%d chromes=%d details=%d",
			len(seenGPUs), len(seenChrome), len(seenSummaries))
	}

	p2 := BuildProfileWithSeed("env_acc_002", "fp_11223344556677", 0, "JP", "Tokyo", "Asia/Tokyo", 35.68, 139.65, true, WebRTCModeDisabled, "")
	scriptDisabled := BuildPreloadScript(p2)
	if !strings.Contains(scriptDisabled, `"rtc":"disabled"`) {
		t.Fatalf("expected disabled WebRTC config in preload script")
	}

	// 未导入代理 / 本机直连且未探测海外地区时，默认跟随中国时区与中文语种
	pDirect := BuildProfileWithSeed("env_direct_01", "fp_direct_seed", 0, "", "", "", 0, 0, true, WebRTCModeProxyOnly, "")
	if pDirect.Timezone != "Asia/Shanghai" || pDirect.Locale != "zh-CN" {
		t.Fatalf("expected direct local network default Asia/Shanghai + zh-CN, got tz=%q loc=%q", pDirect.Timezone, pDirect.Locale)
	}
}
