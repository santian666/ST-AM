package fingerprint

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

const (
	WebRTCModeProxyOnly = "proxy_only" // 禁用非代理 UDP + 剔除局域网私有 ICE 候选（防真实 IP 泄漏且保留网页语音通话）
	WebRTCModeDisabled  = "disabled"   // 彻底封禁 RTCPeerConnection / RTCDataChannel
)

// GeoLocale 描述根据出口 IP 国家/城市解析出的时区、语言与地理坐标
type GeoLocale struct {
	CountryCode    string
	City           string
	Timezone       string
	Locale         string
	AcceptLanguage string
	Latitude       float64
	Longitude      float64
}

// BrandVersion 描述 Sec-CH-UA 客户端提示中的品牌版本项
type BrandVersion struct {
	Brand   string `json:"brand"`
	Version string `json:"version"`
}

// Profile 描述单个账号随机生成并独立持久化的真实浏览器多维硬件与地理指纹快照
type Profile struct {
	EnvUID              string
	FingerprintID       string // 6位十六进制指纹特征码（如 #A93F1C）
	Seed                uint32 // Canvas 2D 独立随机盐
	AudioSeed           uint32 // AudioContext 声卡独立随机盐
	MediaSeed           uint32 // 音视频设备枚举 GUID 与数量独立随机盐
	RectSeed            uint32 // DOMRect 亚像素字体排版独立随机盐
	ChromeMajor         int
	ChromeFullVersion   string
	UserAgent           string
	Platform            string // Win32
	PlatformName        string // Windows
	PlatformVersion     string // Win10 / Win11 真实 Client Hints 版本号
	Brands              []BrandVersion
	FullVersionList     []BrandVersion
	HardwareConcurrency int
	DeviceMemoryGB      int
	ScreenWidth         int
	ScreenHeight        int
	AvailWidth          int
	AvailHeight         int
	ColorDepth          int
	GPUShortName        string
	WebGLVendor         string
	WebGLRenderer       string
	MediaMicCount       int
	MediaSpeakerCount   int
	MediaCamCount       int
	Timezone            string
	Locale              string
	AcceptLanguage      string
	Languages           []string
	Latitude            float64
	Longitude           float64
	AccuracyMeters      float64
	WebRTCMode          string
	HardwareIsolated    bool
}

// HardwareSummaryLabel 返回用于悬浮卡片展示的紧凑随机硬件指纹摘要（<= 38 字符，一眼区分不同账号硬件）
func (p Profile) HardwareSummaryLabel() string {
	if !p.HardwareIsolated {
		return fmt.Sprintf("Chrome%d · 本机原生硬件", p.ChromeMajor)
	}
	return fmt.Sprintf("Chrome%d · %s · %d核/%dG", p.ChromeMajor, p.GPUShortName, p.HardwareConcurrency, p.DeviceMemoryGB)
}

// GeoSummaryLabel 返回用于悬浮卡片展示的出口定位与 WebRTC 防护状态摘要
func (p Profile) GeoSummaryLabel() string {
	rtcLbl := "RTC防漏"
	if p.WebRTCMode == WebRTCModeDisabled {
		rtcLbl = "RTC已关"
	}
	return fmt.Sprintf("%s · %s", p.Timezone, rtcLbl)
}

// DetailLabel 返回用于「编辑账号」弹窗展示的完整随机硬件指纹详情
func (p Profile) DetailLabel() string {
	if !p.HardwareIsolated {
		return fmt.Sprintf("Chrome %d · 本机原生硬件 · %s", p.ChromeMajor, p.Timezone)
	}
	return fmt.Sprintf("Chrome %d · %s · %d核/%dG · %d×%d (%s)",
		p.ChromeMajor, p.GPUShortName, p.HardwareConcurrency, p.DeviceMemoryGB, p.ScreenWidth, p.ScreenHeight, p.FingerprintID)
}

// SummaryLabel 兼容单行环境摘要调用
func (p Profile) SummaryLabel() string {
	return p.HardwareSummaryLabel()
}

type chromeBuildSpec struct {
	major int
	full  string
}

var chromeBuilds = []chromeBuildSpec{
	{129, "129.0.6668.101"},
	{130, "130.0.6723.117"},
	{131, "131.0.6778.140"},
	{131, "131.0.6778.205"},
	{132, "132.0.6834.111"},
	{132, "132.0.6834.160"},
	{133, "133.0.6943.99"},
	{133, "133.0.6943.142"},
	{134, "134.0.6998.89"},
	{134, "134.0.6998.166"},
	{135, "135.0.7049.85"},
	{136, "136.0.7103.93"},
}

var winPlatformVersions = []string{
	"10.0.0", // Windows 10 22H2
	"13.0.0", // Windows 11 21H2
	"14.0.0", // Windows 11 22H2
	"15.0.0", // Windows 11 23H2
	"16.0.0", // Windows 11 24H2
	"19.0.0", // Windows 11 24H2 Retail
}

type gpuSpec struct {
	short    string
	vendor   string
	renderer string
}

// 28 款真实桌面/笔记本 Windows Direct3D11 ANGLE 显卡特征库（含真实 PCI Device ID）
var realisticWinGPUs = []gpuSpec{
	{"RTX 4090", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4090 (0x00002684) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 4080", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4080 (0x00002704) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 4070Ti", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4070 Ti (0x00002782) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 4070", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4070 (0x00002786) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 4060Ti", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4060 Ti (0x00002803) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 4060", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4060 (0x00002882) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 4060M", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4060 Laptop GPU (0x000028E0) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 3080", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3080 (0x00002206) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 3070Ti", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3070 Ti (0x00002482) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 3070", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3070 (0x00002484) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 3060Ti", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Ti (0x00002489) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 3060", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 (0x00002504) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 3050", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3050 (0x00002507) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 2070S", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 2070 SUPER (0x00001E84) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RTX 2060", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 2060 (0x00001F08) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"GTX 1660S", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1660 SUPER (0x000021C4) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"GTX 1650", "Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1650 (0x00001F82) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RX 7800XT", "Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 7800 XT (0x0000747E) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RX 7700XT", "Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 7700 XT (0x0000747F) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RX 7600", "Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 7600 (0x00007480) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RX 6750XT", "Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 6750 XT (0x000073DF) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"RX 6600", "Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 6600 (0x000073FF) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"Radeon 780M", "Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon 780M Graphics (0x000015BF) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"Arc A770", "Google Inc. (Intel)", "ANGLE (Intel, Intel(R) Arc(TM) A770 Graphics (0x000056A0) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"Arc A750", "Google Inc. (Intel)", "ANGLE (Intel, Intel(R) Arc(TM) A750 Graphics (0x000056A1) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"Iris Xe", "Google Inc. (Intel)", "ANGLE (Intel, Intel(R) Iris(R) Xe Graphics (0x00009A49) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"UHD 770", "Google Inc. (Intel)", "ANGLE (Intel, Intel(R) UHD Graphics 770 (0x00004680) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
	{"UHD 630", "Google Inc. (Intel)", "ANGLE (Intel, Intel(R) UHD Graphics 630 (0x00003E9B) Direct3D11 vs_5_0 ps_5_0, D3D11)"},
}

type cpuMemSpec struct {
	cores int
	memGB int
}

var realisticCPUMem = []cpuMemSpec{
	{4, 8}, {6, 8}, {6, 16},
	{8, 8}, {8, 16}, {8, 32},
	{12, 16}, {12, 32},
	{14, 16}, {14, 32},
	{16, 16}, {16, 32},
	{20, 32}, {24, 32},
}

type screenSpec struct {
	w int
	h int
}

var realisticScreens = []screenSpec{
	{1920, 1080},
	{2560, 1440},
	{1920, 1200},
	{2560, 1600},
	{1536, 864},
	{1680, 1050},
	{3440, 1440},
	{3840, 2160},
}

var countryGeoDefaults = map[string]GeoLocale{
	"US": {CountryCode: "US", Timezone: "America/New_York", Locale: "en-US", AcceptLanguage: "en-US,en;q=0.9", Latitude: 40.7128, Longitude: -74.0060},
	"CA": {CountryCode: "CA", Timezone: "America/Toronto", Locale: "en-CA", AcceptLanguage: "en-CA,en-US;q=0.9,en;q=0.8", Latitude: 43.6532, Longitude: -79.3832},
	"GB": {CountryCode: "GB", Timezone: "Europe/London", Locale: "en-GB", AcceptLanguage: "en-GB,en;q=0.9", Latitude: 51.5074, Longitude: -0.1278},
	"UK": {CountryCode: "GB", Timezone: "Europe/London", Locale: "en-GB", AcceptLanguage: "en-GB,en;q=0.9", Latitude: 51.5074, Longitude: -0.1278},
	"AU": {CountryCode: "AU", Timezone: "Australia/Sydney", Locale: "en-AU", AcceptLanguage: "en-AU,en;q=0.9", Latitude: -33.8688, Longitude: 151.2093},
	"NZ": {CountryCode: "NZ", Timezone: "Pacific/Auckland", Locale: "en-NZ", AcceptLanguage: "en-NZ,en;q=0.9", Latitude: -36.8485, Longitude: 174.7633},
	"SG": {CountryCode: "SG", Timezone: "Asia/Singapore", Locale: "en-SG", AcceptLanguage: "en-SG,en;q=0.9,zh-CN;q=0.8", Latitude: 1.3521, Longitude: 103.8198},
	"JP": {CountryCode: "JP", Timezone: "Asia/Tokyo", Locale: "ja-JP", AcceptLanguage: "ja-JP,ja;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 35.6762, Longitude: 139.6503},
	"KR": {CountryCode: "KR", Timezone: "Asia/Seoul", Locale: "ko-KR", AcceptLanguage: "ko-KR,ko;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 37.5665, Longitude: 126.9780},
	"HK": {CountryCode: "HK", Timezone: "Asia/Hong_Kong", Locale: "zh-HK", AcceptLanguage: "zh-HK,zh-TW;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 22.3193, Longitude: 114.1694},
	"TW": {CountryCode: "TW", Timezone: "Asia/Taipei", Locale: "zh-TW", AcceptLanguage: "zh-TW,zh;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 25.0330, Longitude: 121.5654},
	"MO": {CountryCode: "MO", Timezone: "Asia/Macau", Locale: "zh-MO", AcceptLanguage: "zh-MO,zh-HK;q=0.9,en;q=0.8", Latitude: 22.1987, Longitude: 113.5439},
	"CN": {CountryCode: "CN", Timezone: "Asia/Shanghai", Locale: "zh-CN", AcceptLanguage: "zh-CN,zh;q=0.9,en;q=0.8", Latitude: 31.2304, Longitude: 121.4737},
	"DE": {CountryCode: "DE", Timezone: "Europe/Berlin", Locale: "de-DE", AcceptLanguage: "de-DE,de;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 52.5200, Longitude: 13.4050},
	"FR": {CountryCode: "FR", Timezone: "Europe/Paris", Locale: "fr-FR", AcceptLanguage: "fr-FR,fr;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 48.8566, Longitude: 2.3522},
	"NL": {CountryCode: "NL", Timezone: "Europe/Amsterdam", Locale: "nl-NL", AcceptLanguage: "nl-NL,nl;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 52.3676, Longitude: 4.9041},
	"ES": {CountryCode: "ES", Timezone: "Europe/Madrid", Locale: "es-ES", AcceptLanguage: "es-ES,es;q=0.9,en;q=0.8", Latitude: 40.4168, Longitude: -3.7038},
	"IT": {CountryCode: "IT", Timezone: "Europe/Rome", Locale: "it-IT", AcceptLanguage: "it-IT,it;q=0.9,en;q=0.8", Latitude: 41.9028, Longitude: 12.4964},
	"CH": {CountryCode: "CH", Timezone: "Europe/Zurich", Locale: "de-CH", AcceptLanguage: "de-CH,de;q=0.9,en;q=0.8", Latitude: 47.3769, Longitude: 8.5417},
	"SE": {CountryCode: "SE", Timezone: "Europe/Stockholm", Locale: "sv-SE", AcceptLanguage: "sv-SE,sv;q=0.9,en;q=0.8", Latitude: 59.3293, Longitude: 18.0686},
	"PL": {CountryCode: "PL", Timezone: "Europe/Warsaw", Locale: "pl-PL", AcceptLanguage: "pl-PL,pl;q=0.9,en;q=0.8", Latitude: 52.2297, Longitude: 21.0122},
	"RU": {CountryCode: "RU", Timezone: "Europe/Moscow", Locale: "ru-RU", AcceptLanguage: "ru-RU,ru;q=0.9,en;q=0.8", Latitude: 55.7558, Longitude: 37.6173},
	"IN": {CountryCode: "IN", Timezone: "Asia/Kolkata", Locale: "en-IN", AcceptLanguage: "en-IN,en;q=0.9", Latitude: 19.0760, Longitude: 72.8777},
	"MY": {CountryCode: "MY", Timezone: "Asia/Kuala_Lumpur", Locale: "en-MY", AcceptLanguage: "en-MY,en;q=0.9", Latitude: 3.1390, Longitude: 101.6869},
	"TH": {CountryCode: "TH", Timezone: "Asia/Bangkok", Locale: "th-TH", AcceptLanguage: "th-TH,th;q=0.9,en;q=0.8", Latitude: 13.7563, Longitude: 100.5018},
	"VN": {CountryCode: "VN", Timezone: "Asia/Ho_Chi_Minh", Locale: "vi-VN", AcceptLanguage: "vi-VN,vi;q=0.9,en;q=0.8", Latitude: 10.8231, Longitude: 106.6297},
	"ID": {CountryCode: "ID", Timezone: "Asia/Jakarta", Locale: "id-ID", AcceptLanguage: "id-ID,id;q=0.9,en;q=0.8", Latitude: -6.2088, Longitude: 106.8456},
	"PH": {CountryCode: "PH", Timezone: "Asia/Manila", Locale: "en-PH", AcceptLanguage: "en-PH,en;q=0.9", Latitude: 14.5995, Longitude: 120.9842},
	"AE": {CountryCode: "AE", Timezone: "Asia/Dubai", Locale: "en-AE", AcceptLanguage: "en-AE,en;q=0.9,ar;q=0.8", Latitude: 25.2048, Longitude: 55.2708},
	"TR": {CountryCode: "TR", Timezone: "Europe/Istanbul", Locale: "tr-TR", AcceptLanguage: "tr-TR,tr;q=0.9,en;q=0.8", Latitude: 41.0082, Longitude: 28.9784},
	"BR": {CountryCode: "BR", Timezone: "America/Sao_Paulo", Locale: "pt-BR", AcceptLanguage: "pt-BR,pt;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: -23.5505, Longitude: -46.6333},
	"MX": {CountryCode: "MX", Timezone: "America/Mexico_City", Locale: "es-MX", AcceptLanguage: "es-MX,es;q=0.9,en-US;q=0.8,en;q=0.7", Latitude: 19.4326, Longitude: -99.1332},
}

type cityOverride struct {
	timezone string
	lat      float64
	lng      float64
}

var cityGeoOverrides = map[string]cityOverride{
	"US|los angeles":   {"America/Los_Angeles", 34.0522, -118.2437},
	"US|san jose":      {"America/Los_Angeles", 37.3382, -121.8863},
	"US|san francisco": {"America/Los_Angeles", 37.7749, -122.4194},
	"US|seattle":       {"America/Los_Angeles", 47.6062, -122.3321},
	"US|chicago":       {"America/Chicago", 41.8781, -87.6298},
	"US|dallas":        {"America/Chicago", 32.7767, -96.7970},
	"US|houston":       {"America/Chicago", 29.7604, -95.3698},
	"US|denver":        {"America/Denver", 39.7392, -104.9903},
	"US|phoenix":       {"America/Phoenix", 33.4484, -112.0740},
	"US|miami":         {"America/New_York", 25.7617, -80.1918},
	"US|ashburn":       {"America/New_York", 39.0438, -77.4874},
	"US|new york":      {"America/New_York", 40.7128, -74.0060},
	"CA|vancouver":     {"America/Vancouver", 49.2827, -123.1207},
	"AU|melbourne":     {"Australia/Melbourne", -37.8136, 144.9631},
	"AU|perth":         {"Australia/Perth", -31.9505, 115.8605},
}

// ResolveGeoLocale 根据出口 IP 测得的国家码、城市、时区与经纬度返回完整环境定位参数
func ResolveGeoLocale(countryCode, city, explicitTZ string, lat, lng float64, followIP bool) GeoLocale {
	if !followIP {
		return countryGeoDefaults["CN"]
	}
	cc := strings.ToUpper(strings.TrimSpace(countryCode))
	base, ok := countryGeoDefaults[cc]
	if !ok {
		if cc == "" {
			base = countryGeoDefaults["CN"]
		} else {
			base = GeoLocale{
				CountryCode:    cc,
				Timezone:       "UTC",
				Locale:         "en-US",
				AcceptLanguage: "en-US,en;q=0.9",
				Latitude:       37.7749,
				Longitude:      -122.4194,
			}
		}
	}
	cleanCity := strings.ToLower(strings.TrimSpace(city))
	if cleanCity != "" {
		base.City = strings.TrimSpace(city)
		if ov, hasCity := cityGeoOverrides[cc+"|"+cleanCity]; hasCity {
			base.Timezone = ov.timezone
			base.Latitude = ov.lat
			base.Longitude = ov.lng
		}
	}
	if tz := strings.TrimSpace(explicitTZ); tz != "" && strings.Contains(tz, "/") {
		base.Timezone = tz
	}
	if (lat != 0 || lng != 0) && math.Abs(lat) <= 90 && math.Abs(lng) <= 180 {
		base.Latitude = lat
		base.Longitude = lng
	}
	return base
}

// deriveMultiAxisSeeds 利用 SHA-256 从每账号独立的加密随机种子派生 8 个正交独立的 32 位随机分量，杜绝各硬件维度联动雷同
func deriveMultiAxisSeeds(seedMaterial string) [8]uint32 {
	sum := sha256.Sum256([]byte("st-rand-fp-v2|" + seedMaterial))
	var axes [8]uint32
	for i := 0; i < 8; i++ {
		v := binary.LittleEndian.Uint32(sum[i*4 : (i+1)*4])
		if v == 0 {
			v = 0x9E3779B9 + uint32(i*97)
		}
		axes[i] = v
	}
	return axes
}

func parseLanguagesFromAccept(acceptLang, primaryLocale string) []string {
	var out []string
	seen := map[string]bool{}
	for _, seg := range strings.Split(acceptLang, ",") {
		tag := strings.TrimSpace(strings.Split(seg, ";")[0])
		if tag != "" && !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	if len(out) == 0 && primaryLocale != "" {
		out = []string{primaryLocale}
	}
	if len(out) == 0 {
		out = []string{"en-US", "en"}
	}
	return out
}

// BuildProfile 兼容未显式传入随机 fpSeed 的调用点
func BuildProfile(envUID string, uaSeed int, countryCode, city, timezone string, lat, lng float64, followIP bool, webrtcMode, customUA string) Profile {
	return BuildProfileWithSeed(envUID, "", uaSeed, countryCode, city, timezone, lat, lng, followIP, webrtcMode, customUA)
}

// BuildProfileWithSeed 基于每账号独立生成的加密级随机种子 fpSeed 派生全维度差异化的真实硬件与地理指纹
func BuildProfileWithSeed(envUID, fpSeed string, uaSeed int, countryCode, city, timezone string, lat, lng float64, followIP bool, webrtcMode, customUA string) Profile {
	if strings.TrimSpace(envUID) == "" {
		envUID = "default-env"
	}
	material := strings.TrimSpace(fpSeed)
	if material == "" {
		material = envUID
	}
	axes := deriveMultiAxisSeeds(material + "|" + envUID)

	// 维度 0: Chrome 内核主版本与补丁号
	cbIdx := int(axes[0] % uint32(len(chromeBuilds)))
	if uaSeed > 0 && strings.TrimSpace(fpSeed) == "" {
		for i, b := range chromeBuilds {
			if b.major == uaSeed {
				cbIdx = i
				break
			}
		}
	}
	cb := chromeBuilds[cbIdx]
	majorStr := fmt.Sprintf("%d", cb.major)

	ua := strings.TrimSpace(customUA)
	if ua == "" {
		ua = fmt.Sprintf("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.0.0 Safari/537.36", cb.major)
	}

	// 维度 1: Windows 系统小版本 (Win10 / Win11 21H2~24H2)
	platVer := winPlatformVersions[int(axes[1]%uint32(len(winPlatformVersions)))]

	// 维度 2: 独立显卡型号 (28 款真实桌面显卡)
	gpu := realisticWinGPUs[int(axes[2]%uint32(len(realisticWinGPUs)))]

	// 维度 3: 独立 CPU 线程数与物理内存组合
	cm := realisticCPUMem[int(axes[3]%uint32(len(realisticCPUMem)))]

	// 维度 4: 独立屏幕物理分辨率与任务栏高度
	scr := realisticScreens[int(axes[4]%uint32(len(realisticScreens)))]
	taskbarH := 48
	if platVer == "10.0.0" || (axes[4]&0x100) != 0 {
		taskbarH = 40
	}

	// 维度 5/6/7: Canvas 2D、AudioContext 声卡、媒体设备拓扑与 DOMRect 亚像素独立随机盐
	canvasSeed := axes[5]
	audioSeed := axes[6]
	mediaSeed := axes[7]
	rectSeed := axes[1] ^ (axes[5] >> 3) ^ (axes[6] << 5)
	if rectSeed == 0 {
		rectSeed = 0x517CC1B7
	}

	micCnt := 1 + int(mediaSeed%2)
	spkCnt := 1 + int((mediaSeed>>4)%2)
	camCnt := int((mediaSeed >> 8) % 2)
	fpID := fmt.Sprintf("#%06X", canvasSeed&0xFFFFFF)

	geo := ResolveGeoLocale(countryCode, city, timezone, lat, lng, followIP)
	latJitter := (float64((axes[6]>>8)&0x7FF)/2047.0 - 0.5) * 0.028
	lngJitter := (float64((axes[7]>>8)&0x7FF)/2047.0 - 0.5) * 0.028
	finalLat := math.Round((geo.Latitude+latJitter)*100000) / 100000
	finalLng := math.Round((geo.Longitude+lngJitter)*100000) / 100000
	accMeters := 18.0 + float64(axes[5]%42)

	rtcMode := WebRTCModeProxyOnly
	if strings.EqualFold(strings.TrimSpace(webrtcMode), WebRTCModeDisabled) {
		rtcMode = WebRTCModeDisabled
	}

	return Profile{
		EnvUID:            envUID,
		FingerprintID:     fpID,
		Seed:              canvasSeed,
		AudioSeed:         audioSeed,
		MediaSeed:         mediaSeed,
		RectSeed:          rectSeed,
		ChromeMajor:       cb.major,
		ChromeFullVersion: cb.full,
		UserAgent:         ua,
		Platform:          "Win32",
		PlatformName:      "Windows",
		PlatformVersion:   platVer,
		Brands: []BrandVersion{
			{Brand: "Not(A:Brand", Version: "99"},
			{Brand: "Google Chrome", Version: majorStr},
			{Brand: "Chromium", Version: majorStr},
		},
		FullVersionList: []BrandVersion{
			{Brand: "Not(A:Brand", Version: "99.0.0.0"},
			{Brand: "Google Chrome", Version: cb.full},
			{Brand: "Chromium", Version: cb.full},
		},
		HardwareConcurrency: cm.cores,
		DeviceMemoryGB:      cm.memGB,
		ScreenWidth:         scr.w,
		ScreenHeight:        scr.h,
		AvailWidth:          scr.w,
		AvailHeight:         scr.h - taskbarH,
		ColorDepth:          24,
		GPUShortName:        gpu.short,
		WebGLVendor:         gpu.vendor,
		WebGLRenderer:       gpu.renderer,
		MediaMicCount:       micCnt,
		MediaSpeakerCount:   spkCnt,
		MediaCamCount:       camCnt,
		Timezone:            geo.Timezone,
		Locale:              geo.Locale,
		AcceptLanguage:      geo.AcceptLanguage,
		Languages:           parseLanguagesFromAccept(geo.AcceptLanguage, geo.Locale),
		Latitude:            finalLat,
		Longitude:           finalLng,
		AccuracyMeters:      accMeters,
		WebRTCMode:          rtcMode,
		HardwareIsolated:    true,
	}
}
