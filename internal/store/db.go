package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	ProxyKindStatic  = "static"
	ProxyKindDynamic = "dynamic"

	ProxyModeDirect  = "direct"
	ProxyModeStatic  = "static"
	ProxyModeDynamic = "dynamic"

	AuthUnauthenticated = "unauthenticated"
	AuthAuthenticated   = "authenticated"

	QuotaStateUnknown   = ""
	QuotaStateNormal    = "normal"
	QuotaStateLow       = "low"
	QuotaStateDepleted  = "depleted"
	QuotaStateUnlimited = "unlimited"

	ArchiveFilterActive   = "active"
	ArchiveFilterArchived = "archived"
	ArchiveFilterAll      = "all"

	DefaultOwner    = "default"
	DefaultGroup    = "默认分组"
	DefaultPlatform = "muse"
)

type Platform struct {
	ID            string
	Name          string
	ShortName     string
	EntryURL      string
	CookieDomains string // 逗号分隔域名
	BadgeColor    string // Hex 品牌色
	Enabled       bool
	IsBuiltin     bool
	SortOrder     int
	AccountCount  int
	AuthedCount   int
}

const (
	PageZoomModeAuto              = "auto"
	PageZoomModeFixed             = "fixed"
	TargetDesktopViewportCSSWidth = 1140.0
)

type GlobalSettings struct {
	Theme                 string `json:"theme"`                 // dark | light | system
	AutoAssignOnCreate    bool   `json:"autoAssignOnCreate"`    // 新建账号自动分配代理
	DefaultAssignStrategy string `json:"defaultAssignStrategy"` // 默认分配策略
	AutoProbeOnBind       bool   `json:"autoProbeOnBind"`       // 绑定或换IP后自动检测出口IP
	SharedIPWarning       bool   `json:"sharedIpWarning"`       // 同平台共用静态IP风险提示
	AutoSyncAccountInfo   bool   `json:"autoSyncAccountInfo"`   // 登录后自动识别状态与账号邮箱/标识
	AutoLoginConcurrency  int    `json:"autoLoginConcurrency"`  // 批量自动登录最大并发页面数 (1~20)
	MaxWarmViews          int    `json:"maxWarmViews"`          // 最大后台保活对话视图数 (1~30)
	PageZoomMode          string `json:"pageZoomMode"`          // auto: 按分栏宽度自适应等比缩放 | fixed: 固定百分比
	DefaultPageZoom       int    `json:"defaultPageZoom"`       // 对话网页固定缩放百分比 (75~150)
	HardwareFingerprint   string `json:"hardwareFingerprint"`   // isolated: 按号独立真实硬件指纹 | native: 本机原生硬件特征
	WebRTCMode            string `json:"webrtcMode"`            // proxy_only: 禁用非代理UDP防漏 | disabled: 彻底关闭WebRTC
	GeoManualLock         bool   `json:"geoManualLock"`         // false(默认): 时区/语言/定位自动跟随出口IP | true: 固定中国时区
	StrictProxyAntiLeak   bool   `json:"strictProxyAntiLeak"`   // true(默认): 已绑代理失效时严禁回退本机直连防真实IP泄漏
	LowSpecMode           bool   `json:"lowSpecMode"`           // 低配电脑省内存流畅模式（自动压缩后台WebView内存与空闲休眠）
	CustomUserAgent       string `json:"customUserAgent"`       // 全局自定义 UA
	MinimizeToTray        bool   `json:"minimizeToTray"`        // 关闭窗口最小化到托盘
	PreventSleep          bool   `json:"preventSleep"`          // 运行期间阻止系统休眠
}

func DefaultGlobalSettings() GlobalSettings {
	return GlobalSettings{
		Theme:                 "light",
		AutoAssignOnCreate:    true,
		DefaultAssignStrategy: "智能分配（独享静态优先）",
		AutoProbeOnBind:       true,
		SharedIPWarning:       true,
		AutoSyncAccountInfo:   true,
		AutoLoginConcurrency:  10,
		MaxWarmViews:          10,
		PageZoomMode:          PageZoomModeAuto,
		DefaultPageZoom:       100,
		HardwareFingerprint:   "isolated",
		WebRTCMode:            "proxy_only",
		GeoManualLock:         false,
		StrictProxyAntiLeak:   true,
		LowSpecMode:           false,
		CustomUserAgent:       "",
		MinimizeToTray:        false,
		PreventSleep:          false,
	}
}

func normalizeAssignStrategyText(raw string) string {
	s := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(s, "仅分配静态") || strings.HasPrefix(s, "仅静态"):
		return "仅静态 IP（一对一独享优先）"
	case strings.HasPrefix(s, "仅分配动态") || strings.HasPrefix(s, "仅动态"):
		return "仅动态 IP（独立粘性会话）"
	default:
		return "智能分配（独享静态优先）"
	}
}

// ComputeEffectivePageZoom 根据全局配置、右侧分栏 DIP 宽度与显示器 DPI 倍率计算无失真网页缩放因子
// 自适应模式下严格令 (显示器 DPI 倍率 × 网页 ZoomFactor) 对齐 1.00 / 1.25 / 1.50 / 2.00 硬件像素网格，
// 彻底杜绝 1.25 × 0.84 = 1.05x 等小数倍率导致的字体笔画粗细不均、图标线条虚实失真与小字孔洞粘连。
func ComputeEffectivePageZoom(cfg GlobalSettings, rightPaneWidthDIP, monitorScale float64) float64 {
	if cfg.PageZoomMode == PageZoomModeFixed && cfg.DefaultPageZoom >= 75 && cfg.DefaultPageZoom <= 150 {
		return float64(cfg.DefaultPageZoom) / 100.0
	}
	if monitorScale < 1.0 {
		monitorScale = 1.0
	}
	if rightPaneWidthDIP <= 0 {
		rightPaneWidthDIP = 956
	}
	if rightPaneWidthDIP >= 1160 {
		return 1.0
	}
	switch {
	case monitorScale >= 1.95:
		return 1.50 / monitorScale // 200% 屏 -> 0.75 (有效 DPR = 1.50)
	case monitorScale >= 1.65:
		return 1.50 / monitorScale // 175% 屏 -> 6/7  (有效 DPR = 1.50)
	case monitorScale >= 1.40:
		return 1.25 / monitorScale // 150% 屏 -> 5/6  (有效 DPR = 1.25)
	case monitorScale >= 1.15:
		return 1.00 / monitorScale // 125% 屏 -> 0.80 (有效 DPR = 1.000 严格 1:1 物理整数像素！)
	default:
		if rightPaneWidthDIP < 820 {
			return 0.80
		}
		return 1.0
	}
}

// ComputeEffectivePageZoomPct 返回当前生效的网页缩放整数百分比（用于界面展示）
func ComputeEffectivePageZoomPct(cfg GlobalSettings, rightPaneWidthDIP, monitorScale float64) int {
	z := ComputeEffectivePageZoom(cfg, rightPaneWidthDIP, monitorScale)
	return int(z*100.0 + 0.5)
}

type ProxyItem struct {
	ID            int64
	Kind          string // static | dynamic
	Protocol      string // http | https | socks5
	Host          string
	Port          int
	Username      string
	Password      string
	RawURI        string
	Remark        string
	Status        string // untested | ok | fail
	ExitIP        string
	Region        string
	City          string
	Timezone      string
	Latitude      float64
	Longitude     float64
	LatencyMs     int
	CheckedAt     int64
	AssignedCount int
	CreatedAt     int64
}

type AccountEnv struct {
	ID             int64
	EnvUID         string
	PlatformID     string
	Name           string
	GroupName      string
	AuthState      string // unauthenticated | authenticated
	LoginIdentity  string // 登录成功后同步的邮箱/用户名
	LoginEmail     string // 自动登录绑定邮箱
	LoginPassword  string // 自动登录密码（优先使用密码登录，失败再走接码兜底）
	MailAPIURL     string // 自动接收验证码的邮箱 API 链接
	QuotaSummary   string // 套餐/额度简述（如 "已用 42%" / "已用尽"）
	QuotaPlan      string // 套餐名称（如 "免费版" / "订阅版"）
	QuotaUsedPct   int    // 已使用百分比 (-1: 未采集, 0~100: 已用比例)
	QuotaState     string // "" | normal | low | depleted | unlimited
	QuotaResetText string // 重置时间提示（如 "约 4 小时后重置"）
	QuotaExtraText string // 额外充值额度说明
	QuotaUpdatedAt int64  // 最近一次额度刷新时间戳
	Archived       bool   // 是否已归档（隐藏出对话工作台，可随时恢复）
	ArchivedAt     int64  // 归档时间戳
	ProxyMode      string // direct | static | dynamic
	ProxyID        int64
	SessionSeed    string
	CookieRaw      string
	CookieSynced   bool
	ExitIP         string
	ExitRegion     string
	ExitCity       string
	ExitTimezone   string
	ExitLatitude   float64
	ExitLongitude  float64
	LatencyMs      int
	Remark         string
	UASeed         int
	FpSeed         string
	LastOpenedAt   int64
	CreatedAt      int64

	// 关联字段
	ProxyProtocol   string
	ProxyHost       string
	ProxyPort       int
	ProxyRemark     string
	SamePlatformIPs int // 同平台共用同一静态代理节点的使用中账号数
}

func (a AccountEnv) IsQuotaDepleted() bool {
	return a.QuotaState == QuotaStateDepleted || (a.QuotaUsedPct >= 100 && a.QuotaState != QuotaStateUnlimited)
}

// LocalizeExtraQuotaText 将平台返回的英文加赠/充值额度文本（如 "0% used (18 tokens left)"）清洗为简洁纯中文
func LocalizeExtraQuotaText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch lower {
	case "none", "n/a", "-", "0", "no extra credits", "no top-up":
		return ""
	}
	extractDigitsBefore := func(src, marker string) string {
		idx := strings.Index(strings.ToLower(src), marker)
		if idx <= 0 {
			return ""
		}
		sub := strings.TrimSpace(src[:idx])
		end := len(sub)
		start := end
		for start > 0 && ((sub[start-1] >= '0' && sub[start-1] <= '9') || sub[start-1] == '.') {
			start--
		}
		if start == end {
			return ""
		}
		return sub[start:end]
	}

	var leftCount string
	for _, mk := range []string{"tokens left", "token left", "credits left", "credit left", "credits remaining", "tokens remaining"} {
		if n := extractDigitsBefore(s, mk); n != "" {
			leftCount = n
			break
		}
	}
	usedPct := extractDigitsBefore(s, "% used")

	if leftCount != "" {
		if usedPct != "" && usedPct != "0" {
			return "剩余 " + leftCount + " 点（已用 " + usedPct + "%）"
		}
		return "剩余 " + leftCount + " 点"
	}
	if usedPct != "" {
		return "已用 " + usedPct + "%"
	}
	s = strings.TrimPrefix(s, "额外额度 ")
	return s
}

type AccountFilter struct {
	AccountID   int64
	PlatformID  string
	Query       string
	GroupName   string
	ArchiveMode string // ""/"active": 使用中 | "archived": 已归档 | "all": 全部
	QuotaOnly   string // "" | "depleted" | "low"
	SortBy      string
	SortDesc    bool
	Limit       int
	Offset      int
}

type AccountCategoryCounts struct {
	ActiveCount   int
	ArchivedCount int
	DepletedCount int
}

type ProxyFilter struct {
	Query    string
	Kind     string
	SortBy   string
	SortDesc bool
	Limit    int
	Offset   int
}

type SummaryStats struct {
	TotalAccounts   int
	AuthedAccounts  int
	StaticProxies   int
	DynamicProxies  int
	UnassignedCount int
}

type Store struct {
	db      *sql.DB
	dataDir string

	cacheMu     sync.RWMutex
	cachedStats *SummaryStats
	statsExp    time.Time
	cachedCfg   *GlobalSettings
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	dbPath := filepath.Join(dataDir, "st_accounts.db")
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=cache_size(-4000)&_pragma=temp_store(MEMORY)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)

	s := &Store{db: db, dataDir: dataDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) DataDir() string {
	return s.dataDir
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS platforms (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	short_name TEXT NOT NULL,
	entry_url TEXT NOT NULL,
	cookie_domains TEXT NOT NULL DEFAULT '',
	badge_color TEXT NOT NULL DEFAULT '#2563EB',
	enabled INTEGER NOT NULL DEFAULT 1,
	is_builtin INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS proxies (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	owner_id TEXT NOT NULL DEFAULT 'default',
	kind TEXT NOT NULL DEFAULT 'static',
	protocol TEXT NOT NULL DEFAULT 'http',
	host TEXT NOT NULL,
	port INTEGER NOT NULL,
	username TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	raw_uri TEXT NOT NULL DEFAULT '',
	remark TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'untested',
	exit_ip TEXT NOT NULL DEFAULT '',
	region TEXT NOT NULL DEFAULT '',
	city TEXT NOT NULL DEFAULT '',
	timezone TEXT NOT NULL DEFAULT '',
	lat REAL NOT NULL DEFAULT 0,
	lng REAL NOT NULL DEFAULT 0,
	latency_ms INTEGER NOT NULL DEFAULT 0,
	checked_at INTEGER NOT NULL DEFAULT 0,
	ext_json TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_proxies_owner_kind_status ON proxies(owner_id, kind, status, id DESC);

CREATE TABLE IF NOT EXISTS accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	owner_id TEXT NOT NULL DEFAULT 'default',
	env_uid TEXT NOT NULL UNIQUE,
	platform_id TEXT NOT NULL DEFAULT 'muse',
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '默认分组',
	auth_state TEXT NOT NULL DEFAULT 'unauthenticated',
	login_identity TEXT NOT NULL DEFAULT '',
	login_email TEXT NOT NULL DEFAULT '',
	login_password TEXT NOT NULL DEFAULT '',
	mail_api_url TEXT NOT NULL DEFAULT '',
	quota_summary TEXT NOT NULL DEFAULT '',
	quota_plan TEXT NOT NULL DEFAULT '',
	quota_used_pct INTEGER NOT NULL DEFAULT -1,
	quota_state TEXT NOT NULL DEFAULT '',
	quota_reset_text TEXT NOT NULL DEFAULT '',
	quota_extra_text TEXT NOT NULL DEFAULT '',
	quota_updated_at INTEGER NOT NULL DEFAULT 0,
	archived INTEGER NOT NULL DEFAULT 0,
	archived_at INTEGER NOT NULL DEFAULT 0,
	proxy_mode TEXT NOT NULL DEFAULT 'direct',
	proxy_id INTEGER NOT NULL DEFAULT 0,
	session_seed TEXT NOT NULL DEFAULT '',
	cookie_raw TEXT NOT NULL DEFAULT '',
	cookie_synced INTEGER NOT NULL DEFAULT 0,
	exit_ip TEXT NOT NULL DEFAULT '',
	exit_region TEXT NOT NULL DEFAULT '',
	exit_city TEXT NOT NULL DEFAULT '',
	exit_timezone TEXT NOT NULL DEFAULT '',
	exit_lat REAL NOT NULL DEFAULT 0,
	exit_lng REAL NOT NULL DEFAULT 0,
	latency_ms INTEGER NOT NULL DEFAULT 0,
	remark TEXT NOT NULL DEFAULT '',
	ua_seed INTEGER NOT NULL DEFAULT 0,
	fp_seed TEXT NOT NULL DEFAULT '',
	last_opened_at INTEGER NOT NULL DEFAULT 0,
	ext_json TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_accounts_proxy_id ON accounts(proxy_id);

CREATE TABLE IF NOT EXISTS account_tags (
	account_id INTEGER NOT NULL,
	tag TEXT NOT NULL,
	PRIMARY KEY (account_id, tag),
	FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("初始化数据库表结构失败: %w", err)
	}

	// 兼容旧表无损自动补列
	alterCols := []string{
		`ALTER TABLE accounts ADD COLUMN platform_id TEXT NOT NULL DEFAULT 'muse'`,
		`ALTER TABLE accounts ADD COLUMN auth_state TEXT NOT NULL DEFAULT 'unauthenticated'`,
		`ALTER TABLE accounts ADD COLUMN login_identity TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN login_email TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN login_password TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN mail_api_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN quota_summary TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN quota_plan TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN quota_used_pct INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE accounts ADD COLUMN quota_state TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN quota_reset_text TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN quota_extra_text TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN quota_updated_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE accounts ADD COLUMN archived INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE accounts ADD COLUMN archived_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE accounts ADD COLUMN exit_city TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN exit_timezone TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE accounts ADD COLUMN exit_lat REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE accounts ADD COLUMN exit_lng REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE accounts ADD COLUMN fp_seed TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE proxies ADD COLUMN city TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE proxies ADD COLUMN timezone TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE proxies ADD COLUMN lat REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE proxies ADD COLUMN lng REAL NOT NULL DEFAULT 0`,
	}
	for _, sqlStmt := range alterCols {
		_, _ = s.db.Exec(sqlStmt)
	}
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_accounts_platform_group ON accounts(owner_id, platform_id, group_name, id DESC)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_accounts_owner_arch_plat ON accounts(owner_id, archived, platform_id, group_name, id DESC)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_accounts_owner_quota ON accounts(owner_id, archived, quota_state)`)
	_, _ = s.db.Exec(`UPDATE platforms SET cookie_domains = 'muse.ai,meta.ai,metaaivm.com,auth.meta.com' WHERE id = 'muse' AND cookie_domains NOT LIKE '%auth.meta.com%'`)
	// 自动修正此前因登录页临时 hatch_native_auth_* Cookie 被误判为已登录、实际无 hatch_sess 会话的 Muse 账号
	_, _ = s.db.Exec(`
		UPDATE accounts
		SET auth_state = 'unauthenticated',
		    cookie_raw = '',
		    cookie_synced = 0,
		    quota_summary = '',
		    quota_plan = '',
		    quota_used_pct = -1,
		    quota_state = '',
		    quota_reset_text = '',
		    quota_extra_text = '',
		    quota_updated_at = 0
		WHERE platform_id = 'muse'
		  AND auth_state = 'authenticated'
		  AND cookie_raw NOT LIKE '%"hatch_sess"%'`)

	return s.seedBuiltinPlatforms()
}

func (s *Store) seedBuiltinPlatforms() error {
	builtins := []Platform{
		{ID: "muse", Name: "Muse · Meta", ShortName: "Muse", EntryURL: "https://muse.ai/", CookieDomains: "muse.ai,meta.ai,metaaivm.com,auth.meta.com", BadgeColor: "#2563EB", Enabled: true, IsBuiltin: true, SortOrder: 10},
		{ID: "chatgpt", Name: "ChatGPT", ShortName: "GPT", EntryURL: "https://chatgpt.com/", CookieDomains: "chatgpt.com,openai.com", BadgeColor: "#10A37F", Enabled: false, IsBuiltin: true, SortOrder: 20},
		{ID: "claude", Name: "Claude", ShortName: "Claude", EntryURL: "https://claude.ai/", CookieDomains: "claude.ai", BadgeColor: "#D97757", Enabled: false, IsBuiltin: true, SortOrder: 30},
		{ID: "gemini", Name: "Gemini", ShortName: "Gemini", EntryURL: "https://gemini.google.com/", CookieDomains: "google.com,gemini.google.com", BadgeColor: "#4F46E5", Enabled: false, IsBuiltin: true, SortOrder: 40},
		{ID: "grok", Name: "Grok", ShortName: "Grok", EntryURL: "https://grok.com/", CookieDomains: "grok.com,x.ai,x.com", BadgeColor: "#0EA5E9", Enabled: false, IsBuiltin: true, SortOrder: 50},
		{ID: "deepseek", Name: "DeepSeek", ShortName: "DS", EntryURL: "https://chat.deepseek.com/", CookieDomains: "deepseek.com", BadgeColor: "#0284C7", Enabled: false, IsBuiltin: true, SortOrder: 60},
		{ID: "doubao", Name: "豆包", ShortName: "豆包", EntryURL: "https://www.doubao.com/chat/", CookieDomains: "doubao.com", BadgeColor: "#06B6D4", Enabled: false, IsBuiltin: true, SortOrder: 70},
		{ID: "manus", Name: "Manus · Cue", ShortName: "Manus", EntryURL: "https://manus.im/", CookieDomains: "manus.im,cue.im", BadgeColor: "#7C3AED", Enabled: false, IsBuiltin: true, SortOrder: 80},
	}
	now := time.Now().Unix()
	for _, p := range builtins {
		en := 0
		if p.Enabled {
			en = 1
		}
		_, err := s.db.Exec(`
			INSERT INTO platforms(id, name, short_name, entry_url, cookie_domains, badge_color, enabled, is_builtin, sort_order, created_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(id) DO NOTHING`,
			p.ID, p.Name, p.ShortName, p.EntryURL, p.CookieDomains, p.BadgeColor, en, p.SortOrder, now,
		)
		if err != nil {
			return err
		}
	}
	// 默认切换为浅色主题（一次性迁移已有库中的旧版默认深色配置）
	if s.GetSetting("default_light_migrated", "") == "" {
		cfg := s.GetGlobalSettings()
		cfg.Theme = "light"
		_ = s.SaveGlobalSettings(cfg)
		_ = s.SetSetting("default_light_migrated", "1")
	}
	if s.GetSetting("default_warm10_migrated", "") == "" {
		cfg := s.GetGlobalSettings()
		if cfg.MaxWarmViews < 10 {
			cfg.MaxWarmViews = 10
			_ = s.SaveGlobalSettings(cfg)
		}
		_ = s.SetSetting("default_warm10_migrated", "1")
	}
	// 为所有历史存量账号补齐独立加密级真随机硬件指纹种子（彻底消除旧版同秒批量创建导致的 ua_seed 雷同问题）
	if s.GetSetting("fp_random_seed_v1_migrated", "") == "" {
		rows, err := s.db.Query(`SELECT id FROM accounts`)
		if err == nil {
			var ids []int64
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
			for _, id := range ids {
				_, _ = s.db.Exec(`UPDATE accounts SET fp_seed = ?, ua_seed = 0 WHERE id = ?`, NewToken("fp", 12), id)
			}
		}
		_ = s.SetSetting("fp_random_seed_v1_migrated", "1")
	} else {
		rows, err := s.db.Query(`SELECT id FROM accounts WHERE fp_seed = ''`)
		if err == nil {
			var ids []int64
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
			for _, id := range ids {
				_, _ = s.db.Exec(`UPDATE accounts SET fp_seed = ?, ua_seed = 0 WHERE id = ?`, NewToken("fp", 12), id)
			}
		}
	}
	return nil
}

func (s *Store) InvalidateCache() {
	s.cacheMu.Lock()
	s.cachedStats = nil
	s.cachedCfg = nil
	s.cacheMu.Unlock()
}

func NewToken(prefix string, byteLen int) string {
	b := make([]byte, byteLen)
	_, _ = rand.Read(b)
	if prefix == "" {
		return hex.EncodeToString(b)
	}
	return prefix + "_" + hex.EncodeToString(b)
}

// GetGlobalSettings 读取全局配置（带内存缓存）
func (s *Store) GetGlobalSettings() GlobalSettings {
	s.cacheMu.RLock()
	if s.cachedCfg != nil {
		cfg := *s.cachedCfg
		s.cacheMu.RUnlock()
		return cfg
	}
	s.cacheMu.RUnlock()

	cfg := DefaultGlobalSettings()
	var raw string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key = 'global_settings'`).Scan(&raw); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	} else {
		// 兼容旧版单键 theme
		if oldTheme := s.GetSetting("theme", ""); oldTheme != "" {
			cfg.Theme = oldTheme
		}
	}
	if cfg.MaxWarmViews < 1 {
		cfg.MaxWarmViews = 8
	}
	if cfg.MaxWarmViews > 30 {
		cfg.MaxWarmViews = 30
	}
	if cfg.DefaultPageZoom < 75 || cfg.DefaultPageZoom > 150 {
		cfg.DefaultPageZoom = 100
	}
	if cfg.AutoLoginConcurrency < 1 {
		cfg.AutoLoginConcurrency = 10
	} else if cfg.AutoLoginConcurrency > 20 {
		cfg.AutoLoginConcurrency = 20
	}
	cfg.DefaultAssignStrategy = normalizeAssignStrategyText(cfg.DefaultAssignStrategy)
	if cfg.HardwareFingerprint != "native" {
		cfg.HardwareFingerprint = "isolated"
	}
	if cfg.PageZoomMode != PageZoomModeFixed {
		cfg.PageZoomMode = PageZoomModeAuto
	}
	if cfg.WebRTCMode != "disabled" {
		cfg.WebRTCMode = "proxy_only"
	}
	if cfg.Theme == "" {
		cfg.Theme = "light"
	}

	s.cacheMu.Lock()
	cp := cfg
	s.cachedCfg = &cp
	s.cacheMu.Unlock()
	return cfg
}

func (s *Store) SaveGlobalSettings(cfg GlobalSettings) error {
	if cfg.MaxWarmViews < 1 {
		cfg.MaxWarmViews = 1
	}
	if cfg.MaxWarmViews > 30 {
		cfg.MaxWarmViews = 30
	}
	if cfg.DefaultPageZoom < 75 {
		cfg.DefaultPageZoom = 75
	}
	if cfg.DefaultPageZoom > 150 {
		cfg.DefaultPageZoom = 150
	}
	if cfg.AutoLoginConcurrency < 1 {
		cfg.AutoLoginConcurrency = 1
	} else if cfg.AutoLoginConcurrency > 20 {
		cfg.AutoLoginConcurrency = 20
	}
	cfg.DefaultAssignStrategy = normalizeAssignStrategyText(cfg.DefaultAssignStrategy)
	if cfg.HardwareFingerprint != "native" {
		cfg.HardwareFingerprint = "isolated"
	}
	if cfg.PageZoomMode != PageZoomModeFixed {
		cfg.PageZoomMode = PageZoomModeAuto
	}
	if cfg.WebRTCMode != "disabled" {
		cfg.WebRTCMode = "proxy_only"
	}
	if cfg.Theme == "" {
		cfg.Theme = "light"
	}
	// 先更新内存缓存，确保异步落盘期间任意读取均立即拿到最新值
	s.cacheMu.Lock()
	cp := cfg
	s.cachedCfg = &cp
	s.cacheMu.Unlock()

	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.SetSetting("global_settings", string(b))
}

func (s *Store) GetSetting(key, fallback string) string {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err != nil || val == "" {
		return fallback
	}
	return val
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO settings(key, value, updated_at) VALUES(?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, time.Now().Unix(),
	)
	return err
}

// ListPlatforms 查询平台列表及各平台下的账号总数/已登录数
func (s *Store) ListPlatforms(onlyEnabled bool) ([]Platform, error) {
	where := ""
	if onlyEnabled {
		where = "WHERE p.enabled = 1"
	}
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT
			p.id, p.name, p.short_name, p.entry_url, p.cookie_domains, p.badge_color,
			p.enabled, p.is_builtin, p.sort_order,
			(SELECT COUNT(*) FROM accounts a WHERE a.owner_id = 'default' AND a.platform_id = p.id AND a.archived = 0),
			(SELECT COUNT(*) FROM accounts a WHERE a.owner_id = 'default' AND a.platform_id = p.id AND a.archived = 0 AND a.auth_state = 'authenticated')
		FROM platforms p
		%s
		ORDER BY p.sort_order ASC, p.created_at ASC`, where))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Platform
	for rows.Next() {
		var p Platform
		var en, builtin int
		if err := rows.Scan(
			&p.ID, &p.Name, &p.ShortName, &p.EntryURL, &p.CookieDomains, &p.BadgeColor,
			&en, &builtin, &p.SortOrder, &p.AccountCount, &p.AuthedCount,
		); err != nil {
			return nil, err
		}
		p.Enabled = en != 0
		p.IsBuiltin = builtin != 0
		list = append(list, p)
	}
	return list, nil
}

func (s *Store) GetPlatform(id string) (*Platform, error) {
	list, err := s.ListPlatforms(false)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("未找到平台 %s", id)
}

func (s *Store) SetPlatformEnabled(id string, enabled bool) error {
	en := 0
	if enabled {
		en = 1
	}
	_, err := s.db.Exec(`UPDATE platforms SET enabled = ? WHERE id = ?`, en, id)
	s.InvalidateCache()
	return err
}

func (s *Store) AddCustomPlatform(name, shortName, entryURL, badgeColor string) (*Platform, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("平台名称不能为空")
	}
	entryURL = strings.TrimSpace(entryURL)
	if !strings.HasPrefix(entryURL, "http://") && !strings.HasPrefix(entryURL, "https://") {
		entryURL = "https://" + entryURL
	}
	u, err := url.Parse(entryURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("平台入口网址格式无效")
	}
	shortName = strings.TrimSpace(shortName)
	if shortName == "" {
		r := []rune(name)
		if len(r) > 5 {
			shortName = string(r[:5])
		} else {
			shortName = name
		}
	}
	host := strings.ToLower(u.Hostname())
	baseDom := extractRootDomain(host)
	if badgeColor == "" {
		palette := []string{"#2563EB", "#0EA5E9", "#10B981", "#8B5CF6", "#F59E0B", "#EC4899"}
		badgeColor = palette[int(time.Now().Unix())%len(palette)]
	}

	id := NewToken("plt", 4)
	now := time.Now().Unix()
	_, err = s.db.Exec(`
		INSERT INTO platforms(id, name, short_name, entry_url, cookie_domains, badge_color, enabled, is_builtin, sort_order, created_at)
		VALUES(?, ?, ?, ?, ?, ?, 1, 0, ?, ?)`,
		id, name, shortName, entryURL, baseDom, badgeColor, 100+int(now%1000), now,
	)
	if err != nil {
		return nil, fmt.Errorf("保存自定义平台失败: %w", err)
	}
	s.InvalidateCache()
	return s.GetPlatform(id)
}

func (s *Store) DeleteCustomPlatform(id string) ([]int64, error) {
	p, err := s.GetPlatform(id)
	if err != nil {
		return nil, err
	}
	if p.IsBuiltin {
		return nil, fmt.Errorf("内置平台不可删除，可在列表中取消启用隐藏")
	}
	rows, _ := s.db.Query(`SELECT id FROM accounts WHERE platform_id = ?`, id)
	var accIDs []int64
	if rows != nil {
		for rows.Next() {
			var aid int64
			if rows.Scan(&aid) == nil {
				accIDs = append(accIDs, aid)
			}
		}
		rows.Close()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	_, _ = tx.Exec(`DELETE FROM accounts WHERE platform_id = ?`, id)
	if _, err := tx.Exec(`DELETE FROM platforms WHERE id = ? AND is_builtin = 0`, id); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.InvalidateCache()
	return accIDs, nil
}

func extractRootDomain(host string) string {
	parts := strings.Split(host, ".")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "." + parts[len(parts)-1]
	}
	return host
}

func (s *Store) GetSummaryStats() (SummaryStats, error) {
	s.cacheMu.RLock()
	if s.cachedStats != nil && time.Now().Before(s.statsExp) {
		st := *s.cachedStats
		s.cacheMu.RUnlock()
		return st, nil
	}
	s.cacheMu.RUnlock()

	var st SummaryStats
	err := s.db.QueryRow(`
		SELECT
			(SELECT COUNT(*) FROM accounts WHERE owner_id = ? AND archived = 0),
			(SELECT COUNT(*) FROM accounts WHERE owner_id = ? AND archived = 0 AND auth_state = 'authenticated'),
			(SELECT COUNT(*) FROM proxies WHERE owner_id = ? AND kind = 'static'),
			(SELECT COUNT(*) FROM proxies WHERE owner_id = ? AND kind = 'dynamic'),
			(SELECT COUNT(*) FROM accounts WHERE owner_id = ? AND archived = 0 AND (proxy_id = 0 OR proxy_mode = 'direct'))
	`, DefaultOwner, DefaultOwner, DefaultOwner, DefaultOwner, DefaultOwner).Scan(
		&st.TotalAccounts, &st.AuthedAccounts, &st.StaticProxies, &st.DynamicProxies, &st.UnassignedCount,
	)
	if err != nil {
		return st, err
	}

	s.cacheMu.Lock()
	cp := st
	s.cachedStats = &cp
	s.statsExp = time.Now().Add(30 * time.Second)
	s.cacheMu.Unlock()
	return st, nil
}

func (s *Store) ListGroups(platformID string) ([]string, error) {
	var rows *sql.Rows
	var err error
	if platformID != "" {
		rows, err = s.db.Query(
			`SELECT DISTINCT group_name FROM accounts WHERE owner_id = ? AND platform_id = ? AND group_name <> '' ORDER BY group_name ASC`,
			DefaultOwner, platformID,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT DISTINCT group_name FROM accounts WHERE owner_id = ? AND group_name <> '' ORDER BY group_name ASC`,
			DefaultOwner,
		)
	}
	if err != nil {
		return []string{DefaultGroup}, err
	}
	defer rows.Close()

	seen := map[string]bool{DefaultGroup: true}
	out := []string{DefaultGroup}
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err == nil && g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out, nil
}

// GetAccountCategoryCounts 按筛选条件统计「使用中」「已归档」及「使用中已用尽」账号数量
func (s *Store) GetAccountCategoryCounts(platformID, groupName, queryStr string) (AccountCategoryCounts, error) {
	var where []string
	var args []any
	where = append(where, "a.owner_id = ?")
	args = append(args, DefaultOwner)

	if pid := strings.TrimSpace(platformID); pid != "" {
		where = append(where, "a.platform_id = ?")
		args = append(args, pid)
	}
	if g := strings.TrimSpace(groupName); g != "" && g != "全部分组" {
		where = append(where, "a.group_name = ?")
		args = append(args, g)
	}
	if q := strings.TrimSpace(queryStr); q != "" {
		like := "%" + q + "%"
		where = append(where, "(a.name LIKE ? OR a.login_identity LIKE ? OR a.login_email LIKE ? OR a.remark LIKE ? OR a.exit_ip LIKE ? OR a.group_name LIKE ? OR COALESCE(p.host,'') LIKE ?)")
		args = append(args, like, like, like, like, like, like, like)
	}

	var out AccountCategoryCounts
	sqlText := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(CASE WHEN a.archived = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.archived = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.archived = 0 AND (a.quota_state = 'depleted' OR (a.quota_used_pct >= 100 AND a.quota_state <> 'unlimited')) THEN 1 ELSE 0 END), 0)
		FROM accounts a
		LEFT JOIN proxies p ON p.id = a.proxy_id
		WHERE %s`, strings.Join(where, " AND "))
	err := s.db.QueryRow(sqlText, args...).Scan(&out.ActiveCount, &out.ArchivedCount, &out.DepletedCount)
	return out, err
}

// ListAccounts 按选中的平台、归档分类、分组与关键词下沉 SQLite 查询，并统计同平台静态 IP 共用数
func (s *Store) ListAccounts(f AccountFilter) ([]AccountEnv, error) {
	var where []string
	var args []any
	where = append(where, "a.owner_id = ?")
	args = append(args, DefaultOwner)

	if f.AccountID > 0 {
		where = append(where, "a.id = ?")
		args = append(args, f.AccountID)
	}
	archMode := strings.TrimSpace(f.ArchiveMode)
	switch {
	case archMode == ArchiveFilterArchived:
		where = append(where, "a.archived = 1")
	case archMode == ArchiveFilterAll || (f.AccountID > 0 && archMode == ""):
		// 按主键查询或显式查询全部时不限归档位
	default:
		where = append(where, "a.archived = 0")
	}

	switch strings.TrimSpace(f.QuotaOnly) {
	case QuotaStateDepleted:
		where = append(where, "(a.quota_state = 'depleted' OR (a.quota_used_pct >= 100 AND a.quota_state <> 'unlimited'))")
	case QuotaStateLow:
		where = append(where, "(a.quota_state = 'low' OR (a.quota_used_pct >= 80 AND a.quota_used_pct < 100))")
	}

	if pid := strings.TrimSpace(f.PlatformID); pid != "" {
		where = append(where, "a.platform_id = ?")
		args = append(args, pid)
	}
	if g := strings.TrimSpace(f.GroupName); g != "" && g != "全部分组" {
		where = append(where, "a.group_name = ?")
		args = append(args, g)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + q + "%"
		where = append(where, "(a.name LIKE ? OR a.login_identity LIKE ? OR a.login_email LIKE ? OR a.remark LIKE ? OR a.exit_ip LIKE ? OR a.group_name LIKE ? OR a.quota_summary LIKE ? OR COALESCE(p.host,'') LIKE ?)")
		args = append(args, like, like, like, like, like, like, like, like)
	}

	orderClause := "a.id ASC"
	if archMode == ArchiveFilterArchived {
		orderClause = "a.archived_at DESC, a.id DESC"
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 2000
	}
	query := fmt.Sprintf(`
		SELECT
			a.id, a.env_uid, a.platform_id, a.name, a.group_name,
			a.auth_state, a.login_identity, a.login_email, a.login_password, a.mail_api_url,
			a.quota_summary, a.quota_plan, a.quota_used_pct, a.quota_state, a.quota_reset_text, a.quota_extra_text, a.quota_updated_at,
			a.archived, a.archived_at,
			a.proxy_mode, a.proxy_id, a.session_seed, a.cookie_raw, a.cookie_synced,
			a.exit_ip,
			CASE WHEN a.exit_region <> '' THEN a.exit_region WHEN a.proxy_id > 0 THEN COALESCE(p.region, '') ELSE '' END,
			CASE WHEN a.exit_city <> '' THEN a.exit_city WHEN a.proxy_id > 0 THEN COALESCE(p.city, '') ELSE '' END,
			CASE WHEN a.exit_timezone <> '' THEN a.exit_timezone WHEN a.proxy_id > 0 THEN COALESCE(p.timezone, '') ELSE '' END,
			CASE WHEN a.exit_lat <> 0 OR a.exit_lng <> 0 THEN a.exit_lat WHEN a.proxy_id > 0 THEN COALESCE(p.lat, 0) ELSE 0 END,
			CASE WHEN a.exit_lat <> 0 OR a.exit_lng <> 0 THEN a.exit_lng WHEN a.proxy_id > 0 THEN COALESCE(p.lng, 0) ELSE 0 END,
			a.latency_ms, a.remark, a.ua_seed, a.fp_seed, a.last_opened_at, a.created_at,
			COALESCE(p.protocol, ''), COALESCE(p.host, ''), COALESCE(p.port, 0), COALESCE(p.remark, ''),
			CASE WHEN a.archived = 0 AND a.proxy_mode = 'static' AND a.proxy_id > 0
				THEN (SELECT COUNT(*) FROM accounts a2 WHERE a2.owner_id = a.owner_id AND a2.archived = 0 AND a2.platform_id = a.platform_id AND a2.proxy_mode = 'static' AND a2.proxy_id = a.proxy_id)
				ELSE 0
			END AS same_ip_cnt
		FROM accounts a
		LEFT JOIN proxies p ON p.id = a.proxy_id
		WHERE %s
		ORDER BY %s
		LIMIT ? OFFSET ?`,
		strings.Join(where, " AND "),
		orderClause,
	)
	args = append(args, limit, f.Offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []AccountEnv
	for rows.Next() {
		var a AccountEnv
		var synced, archInt int
		if err := rows.Scan(
			&a.ID, &a.EnvUID, &a.PlatformID, &a.Name, &a.GroupName,
			&a.AuthState, &a.LoginIdentity, &a.LoginEmail, &a.LoginPassword, &a.MailAPIURL,
			&a.QuotaSummary, &a.QuotaPlan, &a.QuotaUsedPct, &a.QuotaState, &a.QuotaResetText, &a.QuotaExtraText, &a.QuotaUpdatedAt,
			&archInt, &a.ArchivedAt,
			&a.ProxyMode, &a.ProxyID, &a.SessionSeed, &a.CookieRaw, &synced,
			&a.ExitIP, &a.ExitRegion, &a.ExitCity, &a.ExitTimezone, &a.ExitLatitude, &a.ExitLongitude,
			&a.LatencyMs, &a.Remark, &a.UASeed, &a.FpSeed, &a.LastOpenedAt, &a.CreatedAt,
			&a.ProxyProtocol, &a.ProxyHost, &a.ProxyPort, &a.ProxyRemark, &a.SamePlatformIPs,
		); err != nil {
			return nil, err
		}
		a.Archived = archInt != 0
		a.CookieSynced = synced != 0
		if a.PlatformID == "" {
			a.PlatformID = DefaultPlatform
		}
		if a.ProxyID == 0 || a.ProxyHost == "" {
			a.ProxyMode = ProxyModeDirect
			a.ProxyID = 0
		}
		list = append(list, a)
	}
	return list, nil
}

func (s *Store) GetAccount(id int64) (*AccountEnv, error) {
	list, err := s.ListAccounts(AccountFilter{AccountID: id, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(list) > 0 {
		return &list[0], nil
	}
	return nil, fmt.Errorf("未找到账号 #%d", id)
}

func (s *Store) CreateAccount(platformID, name, groupName, remark, cookieRaw, proxyMode string, proxyID int64) (*AccountEnv, error) {
	return s.CreateAccountWithMail(platformID, name, groupName, remark, "", "", cookieRaw, proxyMode, proxyID)
}

func (s *Store) CreateAccountWithMail(platformID, name, groupName, remark, loginEmail, mailAPIURL, cookieRaw, proxyMode string, proxyID int64) (*AccountEnv, error) {
	return s.CreateAccountWithCredentials(platformID, name, groupName, remark, loginEmail, "", mailAPIURL, cookieRaw, proxyMode, proxyID)
}

func (s *Store) CreateAccountWithCredentials(platformID, name, groupName, remark, loginEmail, loginPassword, mailAPIURL, cookieRaw, proxyMode string, proxyID int64) (*AccountEnv, error) {
	platformID = strings.TrimSpace(platformID)
	if platformID == "" {
		platformID = DefaultPlatform
	}
	loginEmail = strings.TrimSpace(loginEmail)
	loginPassword = strings.TrimSpace(loginPassword)
	mailAPIURL = strings.TrimSpace(mailAPIURL)
	name = strings.TrimSpace(name)
	if name == "" {
		if loginEmail != "" {
			name = loginEmail
		} else {
			name = "账号-" + NewToken("", 2)
		}
	}
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		groupName = DefaultGroup
	}
	if proxyMode == "" {
		proxyMode = ProxyModeDirect
	}
	cookieRaw = strings.TrimSpace(cookieRaw)
	authState := AuthUnauthenticated
	if cookieRaw != "" {
		authState = AuthAuthenticated
	}

	now := time.Now().Unix()
	envUID := NewToken("env", 6)
	seed := NewToken("s", 5)
	// 使用 crypto/rand 为每个新建账号独立生成 96-bit 加密真随机硬件指纹种子（同秒批量创建 1000 个账号亦 100% 互不相同）
	fpSeed := NewToken("fp", 12)

	res, err := s.db.Exec(`
		INSERT INTO accounts(
			owner_id, env_uid, platform_id, name, group_name, auth_state,
			login_identity, login_email, login_password, mail_api_url,
			proxy_mode, proxy_id, session_seed, cookie_raw, cookie_synced,
			remark, ua_seed, fp_seed, created_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 0, ?, ?)`,
		DefaultOwner, envUID, platformID, name, groupName, authState,
		loginEmail, loginEmail, loginPassword, mailAPIURL,
		proxyMode, proxyID, seed, cookieRaw,
		strings.TrimSpace(remark), fpSeed, now,
	)
	if err != nil {
		return nil, fmt.Errorf("创建账号失败: %w", err)
	}
	id, _ := res.LastInsertId()
	s.InvalidateCache()
	return s.GetAccount(id)
}

func (s *Store) UpdateAccountWithCredentials(id int64, name, groupName, remark, loginEmail, loginPassword, mailAPIURL, cookieRaw string, cookieChanged bool, proxyMode string, proxyID int64) error {
	if err := s.UpdateAccount(id, name, groupName, remark, cookieRaw, cookieChanged, proxyMode, proxyID); err != nil {
		return err
	}
	loginEmail = strings.TrimSpace(loginEmail)
	loginPassword = strings.TrimSpace(loginPassword)
	mailAPIURL = strings.TrimSpace(mailAPIURL)
	_, err := s.db.Exec(`
		UPDATE accounts
		SET login_email = ?,
		    login_password = ?,
		    mail_api_url = ?,
		    login_identity = CASE WHEN login_identity = '' AND ? <> '' THEN ? ELSE login_identity END
		WHERE id = ? AND owner_id = ?`,
		loginEmail, loginPassword, mailAPIURL, loginEmail, loginEmail, id, DefaultOwner,
	)
	s.InvalidateCache()
	return err
}

func (s *Store) UpdateAccount(id int64, name, groupName, remark, cookieRaw string, cookieChanged bool, proxyMode string, proxyID int64) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("账号名称不能为空")
	}
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		groupName = DefaultGroup
	}
	if proxyID == 0 {
		proxyMode = ProxyModeDirect
	}

	// 检查代理绑定是否发生变更：若换绑或改为本机直连，必须清空旧代理残留的出口 IP 与时区定位（若新绑已测速静态 IP 则直接复用其定位）
	var oldProxyID int64
	var oldProxyMode string
	_ = s.db.QueryRow(`SELECT proxy_id, proxy_mode FROM accounts WHERE id=? AND owner_id=?`, id, DefaultOwner).Scan(&oldProxyID, &oldProxyMode)
	proxyChanged := oldProxyID != proxyID || oldProxyMode != proxyMode

	if cookieChanged {
		cookieRaw = strings.TrimSpace(cookieRaw)
		authState := AuthUnauthenticated
		if cookieRaw != "" {
			authState = AuthAuthenticated
		}
		_, err := s.db.Exec(`
			UPDATE accounts SET name=?, group_name=?, remark=?, cookie_raw=?, cookie_synced=0, auth_state=?, proxy_mode=?, proxy_id=?
			WHERE id=? AND owner_id=?`,
			name, groupName, strings.TrimSpace(remark), cookieRaw, authState, proxyMode, proxyID, id, DefaultOwner,
		)
		if err == nil && proxyChanged {
			s.resetOrInheritAccountGeoOnProxyChange(id, proxyID, proxyMode)
		}
		s.InvalidateCache()
		return err
	}
	_, err := s.db.Exec(`
		UPDATE accounts SET name=?, group_name=?, remark=?, proxy_mode=?, proxy_id=?
		WHERE id=? AND owner_id=?`,
		name, groupName, strings.TrimSpace(remark), proxyMode, proxyID, id, DefaultOwner,
	)
	if err == nil && proxyChanged {
		s.resetOrInheritAccountGeoOnProxyChange(id, proxyID, proxyMode)
	}
	s.InvalidateCache()
	return err
}

func (s *Store) resetOrInheritAccountGeoOnProxyChange(accountID, proxyID int64, proxyMode string) {
	newSeed := NewToken("s", 5)
	_, _ = s.db.Exec(`
		UPDATE accounts
		SET session_seed=?, exit_ip='', exit_region='', exit_city='', exit_timezone='', exit_lat=0, exit_lng=0, latency_ms=0
		WHERE id=? AND owner_id=?`,
		newSeed, accountID, DefaultOwner,
	)
	if proxyID > 0 && proxyMode == ProxyModeStatic {
		if p, err := s.GetProxy(proxyID); err == nil && p != nil && p.ExitIP != "" {
			_ = s.UpdateAccountProbeGeo(accountID, p.ExitIP, p.Region, p.City, p.Timezone, p.Latitude, p.Longitude, p.LatencyMs)
		}
	}
}

// UpdateAccountAuthStatus 更新账号登录认证态及网页提取的身份邮箱与套餐额度信息
func (s *Store) UpdateAccountAuthStatus(id int64, authState, identity, quota string) error {
	identity = strings.TrimSpace(identity)
	quota = strings.TrimSpace(quota)
	if identity != "" || quota != "" {
		_, err := s.db.Exec(`
			UPDATE accounts
			SET auth_state = ?,
			    login_identity = CASE WHEN ? <> '' THEN ? ELSE login_identity END,
			    quota_summary = CASE WHEN ? <> '' THEN ? ELSE quota_summary END
			WHERE id = ? AND owner_id = ?`,
			authState, identity, identity, quota, quota, id, DefaultOwner,
		)
		s.InvalidateCache()
		return err
	}
	_, err := s.db.Exec(`UPDATE accounts SET auth_state = ? WHERE id = ? AND owner_id = ?`, authState, id, DefaultOwner)
	s.InvalidateCache()
	return err
}

// SaveAccountAuthSnapshot 登录完成后原子落盘认证状态、邮箱身份与浏览器环境完整 Cookie 备份
func (s *Store) SaveAccountAuthSnapshot(id int64, authState, identity, quota, cookieJSON string) error {
	identity = strings.TrimSpace(identity)
	quota = strings.TrimSpace(quota)
	cookieJSON = strings.TrimSpace(cookieJSON)
	_, err := s.db.Exec(`
		UPDATE accounts
		SET auth_state = ?,
		    login_identity = CASE WHEN ? <> '' THEN ? ELSE login_identity END,
		    quota_summary = CASE WHEN ? <> '' THEN ? ELSE quota_summary END,
		    cookie_raw = CASE WHEN ? <> '' THEN ? ELSE cookie_raw END,
		    cookie_synced = CASE WHEN ? <> '' THEN 1 ELSE cookie_synced END
		WHERE id = ? AND owner_id = ?`,
		authState,
		identity, identity,
		quota, quota,
		cookieJSON, cookieJSON,
		cookieJSON,
		id, DefaultOwner,
	)
	s.InvalidateCache()
	return err
}

// MarkAccountUnauthenticated 当页面实测出现登录输入框时回退为待登录显示（不清空已有 cookie_raw 备份，仅显式退出登录时清空）
func (s *Store) MarkAccountUnauthenticated(id int64) error {
	_, err := s.db.Exec(`
		UPDATE accounts
		SET auth_state = 'unauthenticated',
		    quota_summary = '',
		    quota_plan = '',
		    quota_used_pct = -1,
		    quota_state = '',
		    quota_reset_text = '',
		    quota_extra_text = '',
		    quota_updated_at = 0
		WHERE id = ? AND owner_id = ?`, id, DefaultOwner,
	)
	s.InvalidateCache()
	return err
}

// UpdateAccountCookiesBackup 归档或后台保活前静默同步最新浏览器会话 Cookie 备份，确保重启或还原会话永不掉线
func (s *Store) UpdateAccountCookiesBackup(id int64, cookieJSON string) error {
	cookieJSON = strings.TrimSpace(cookieJSON)
	if cookieJSON == "" {
		return nil
	}
	_, err := s.db.Exec(`
		UPDATE accounts SET cookie_raw = ?, cookie_synced = 1
		WHERE id = ? AND owner_id = ?`,
		cookieJSON, id, DefaultOwner,
	)
	return err
}

func (s *Store) ResetAccountAuthStatus(id int64) error {
	_, err := s.db.Exec(`
		UPDATE accounts
		SET auth_state = 'unauthenticated',
		    login_identity = login_email,
		    quota_summary = '',
		    quota_plan = '',
		    quota_used_pct = -1,
		    quota_state = '',
		    quota_reset_text = '',
		    quota_extra_text = '',
		    quota_updated_at = 0,
		    cookie_raw = '',
		    cookie_synced = 0
		WHERE id = ? AND owner_id = ?`, id, DefaultOwner,
	)
	s.InvalidateCache()
	return err
}

// UpdateAccountQuotaDetail 落盘账号实时使用额度详情（百分比、耗尽状态、重置时间与额外额度）
func (s *Store) UpdateAccountQuotaDetail(id int64, summary, plan string, usedPct int, state, resetText, extraText string) error {
	if usedPct < -1 {
		usedPct = -1
	}
	if usedPct > 100 {
		usedPct = 100
	}
	_, err := s.db.Exec(`
		UPDATE accounts
		SET quota_summary = ?,
		    quota_plan = ?,
		    quota_used_pct = ?,
		    quota_state = ?,
		    quota_reset_text = ?,
		    quota_extra_text = ?,
		    quota_updated_at = ?
		WHERE id = ? AND owner_id = ?`,
		strings.TrimSpace(summary),
		strings.TrimSpace(plan),
		usedPct,
		strings.TrimSpace(state),
		strings.TrimSpace(resetText),
		strings.TrimSpace(extraText),
		time.Now().Unix(),
		id, DefaultOwner,
	)
	s.InvalidateCache()
	return err
}

// SetAccountsArchived 批量归档或恢复账号（保留完整浏览器环境与 Cookie，仅切换归档状态）
func (s *Store) SetAccountsArchived(ids []int64, archived bool) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	archVal := 0
	var archAt int64
	if archived {
		archVal = 1
		archAt = time.Now().Unix()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`UPDATE accounts SET archived = ?, archived_at = ? WHERE id = ? AND owner_id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	defer stmt.Close()

	updated := 0
	for _, id := range ids {
		res, err := stmt.Exec(archVal, archAt, id, DefaultOwner)
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			updated++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.InvalidateCache()
	return updated, nil
}

// ListDepletedActiveAccountIDs 查询指定平台（空串表示全部平台）下额度已用尽的使用中账号 ID 列表
func (s *Store) ListDepletedActiveAccountIDs(platformID string) ([]int64, error) {
	var rows *sql.Rows
	var err error
	if pid := strings.TrimSpace(platformID); pid != "" {
		rows, err = s.db.Query(`
			SELECT id FROM accounts
			WHERE owner_id = ? AND archived = 0 AND platform_id = ?
			  AND (quota_state = 'depleted' OR (quota_used_pct >= 100 AND quota_state <> 'unlimited'))
			ORDER BY id ASC`, DefaultOwner, pid)
	} else {
		rows, err = s.db.Query(`
			SELECT id FROM accounts
			WHERE owner_id = ? AND archived = 0
			  AND (quota_state = 'depleted' OR (quota_used_pct >= 100 AND quota_state <> 'unlimited'))
			ORDER BY id ASC`, DefaultOwner)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// RandomizeAccountFingerprint 为单个账号重新生成全新的加密级随机硬件指纹种子并持久化
func (s *Store) RandomizeAccountFingerprint(id int64) (string, error) {
	newFp := NewToken("fp", 12)
	_, err := s.db.Exec(`UPDATE accounts SET fp_seed = ?, ua_seed = 0 WHERE id = ? AND owner_id = ?`, newFp, id, DefaultOwner)
	s.InvalidateCache()
	return newFp, err
}

func (s *Store) RotateAccountSession(id int64) (string, error) {
	newSeed := NewToken("s", 5)
	_, err := s.db.Exec(`UPDATE accounts SET session_seed=?, exit_ip='', exit_region='', exit_city='', exit_timezone='', exit_lat=0, exit_lng=0, latency_ms=0 WHERE id=? AND owner_id=?`, newSeed, id, DefaultOwner)
	s.InvalidateCache()
	return newSeed, err
}

func (s *Store) BindAccountProxy(accountID, proxyID int64, mode string) error {
	seed := NewToken("s", 5)
	if proxyID == 0 {
		mode = ProxyModeDirect
	}
	_, err := s.db.Exec(`
		UPDATE accounts SET proxy_id=?, proxy_mode=?, session_seed=?, exit_ip='', exit_region='', exit_city='', exit_timezone='', exit_lat=0, exit_lng=0, latency_ms=0
		WHERE id=? AND owner_id=?`,
		proxyID, mode, seed, accountID, DefaultOwner,
	)
	if err == nil && proxyID > 0 && mode == ProxyModeStatic {
		if p, pErr := s.GetProxy(proxyID); pErr == nil && p != nil && p.ExitIP != "" {
			_ = s.UpdateAccountProbeGeo(accountID, p.ExitIP, p.Region, p.City, p.Timezone, p.Latitude, p.Longitude, p.LatencyMs)
		}
	}
	s.InvalidateCache()
	return err
}

func (s *Store) UpdateAccountProbe(id int64, exitIP, region string, latencyMs int) error {
	return s.UpdateAccountProbeGeo(id, exitIP, region, "", "", 0, 0, latencyMs)
}

func (s *Store) UpdateAccountProbeGeo(id int64, exitIP, region, city, timezone string, lat, lng float64, latencyMs int) error {
	_, err := s.db.Exec(`
		UPDATE accounts
		SET exit_ip = ?,
		    exit_region = ?,
		    exit_city = CASE WHEN ? <> '' THEN ? ELSE exit_city END,
		    exit_timezone = CASE WHEN ? <> '' THEN ? ELSE exit_timezone END,
		    exit_lat = CASE WHEN ? <> 0 OR ? <> 0 THEN ? ELSE exit_lat END,
		    exit_lng = CASE WHEN ? <> 0 OR ? <> 0 THEN ? ELSE exit_lng END,
		    latency_ms = ?
		WHERE id = ?`,
		exitIP, region,
		city, city,
		timezone, timezone,
		lat, lng, lat,
		lat, lng, lng,
		latencyMs, id,
	)
	s.InvalidateCache()
	return err
}

func (s *Store) MarkAccountOpened(id int64, cookieSynced bool) error {
	now := time.Now().Unix()
	if cookieSynced {
		_, err := s.db.Exec(`UPDATE accounts SET last_opened_at=?, cookie_synced=1 WHERE id=?`, now, id)
		return err
	}
	_, err := s.db.Exec(`UPDATE accounts SET last_opened_at=? WHERE id=?`, now, id)
	return err
}

func (s *Store) BatchUpdateGroup(ids []int64, groupName string) error {
	if len(ids) == 0 {
		return nil
	}
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		groupName = DefaultGroup
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`UPDATE accounts SET group_name=? WHERE id=? AND owner_id=?`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.Exec(groupName, id, DefaultOwner); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	err = tx.Commit()
	s.InvalidateCache()
	return err
}

func (s *Store) DeleteAccounts(ids []int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	var uids []string
	for _, id := range ids {
		var uid string
		if err := tx.QueryRow(`SELECT env_uid FROM accounts WHERE id=? AND owner_id=?`, id, DefaultOwner).Scan(&uid); err == nil && uid != "" {
			uids = append(uids, uid)
		}
		if _, err := tx.Exec(`DELETE FROM accounts WHERE id=? AND owner_id=?`, id, DefaultOwner); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.InvalidateCache()
	return uids, nil
}

func (s *Store) ListProxies(f ProxyFilter) ([]ProxyItem, error) {
	var where []string
	var args []any
	where = append(where, "p.owner_id = ?")
	args = append(args, DefaultOwner)

	if f.Kind == ProxyKindStatic || f.Kind == ProxyKindDynamic {
		where = append(where, "p.kind = ?")
		args = append(args, f.Kind)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + q + "%"
		where = append(where, "(p.host LIKE ? OR p.remark LIKE ? OR p.exit_ip LIKE ? OR p.region LIKE ? OR p.username LIKE ?)")
		args = append(args, like, like, like, like, like)
	}

	orderCol := "p.id"
	switch f.SortBy {
	case "kind":
		orderCol = "p.kind"
	case "host":
		orderCol = "p.host"
	case "latency":
		orderCol = "p.latency_ms"
	case "assigned":
		orderCol = "assigned_cnt"
	}
	dir := "DESC"
	if !f.SortDesc && f.SortBy != "" {
		dir = "ASC"
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 2000
	}

	query := fmt.Sprintf(`
		SELECT
			p.id, p.kind, p.protocol, p.host, p.port, p.username, p.password,
			p.raw_uri, p.remark, p.status, p.exit_ip, p.region, p.city, p.timezone, p.lat, p.lng, p.latency_ms,
			p.checked_at, p.created_at,
			(SELECT COUNT(*) FROM accounts a WHERE a.proxy_id = p.id) AS assigned_cnt
		FROM proxies p
		WHERE %s
		ORDER BY %s %s, p.id DESC
		LIMIT ? OFFSET ?`,
		strings.Join(where, " AND "), orderCol, dir,
	)
	args = append(args, limit, f.Offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []ProxyItem
	for rows.Next() {
		var p ProxyItem
		if err := rows.Scan(
			&p.ID, &p.Kind, &p.Protocol, &p.Host, &p.Port, &p.Username, &p.Password,
			&p.RawURI, &p.Remark, &p.Status, &p.ExitIP, &p.Region, &p.City, &p.Timezone, &p.Latitude, &p.Longitude, &p.LatencyMs,
			&p.CheckedAt, &p.CreatedAt, &p.AssignedCount,
		); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, nil
}

func (s *Store) GetProxy(id int64) (*ProxyItem, error) {
	var p ProxyItem
	err := s.db.QueryRow(`
		SELECT
			p.id, p.kind, p.protocol, p.host, p.port, p.username, p.password,
			p.raw_uri, p.remark, p.status, p.exit_ip, p.region, p.city, p.timezone, p.lat, p.lng, p.latency_ms,
			p.checked_at, p.created_at,
			(SELECT COUNT(*) FROM accounts a WHERE a.proxy_id = p.id)
		FROM proxies p WHERE p.id = ? AND p.owner_id = ?`, id, DefaultOwner,
	).Scan(
		&p.ID, &p.Kind, &p.Protocol, &p.Host, &p.Port, &p.Username, &p.Password,
		&p.RawURI, &p.Remark, &p.Status, &p.ExitIP, &p.Region, &p.City, &p.Timezone, &p.Latitude, &p.Longitude, &p.LatencyMs,
		&p.CheckedAt, &p.CreatedAt, &p.AssignedCount,
	)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) BatchInsertProxies(items []ProxyItem) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO proxies(owner_id, kind, protocol, host, port, username, password, raw_uri, remark, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	defer stmt.Close()

	now := time.Now().Unix()
	inserted := 0
	for _, it := range items {
		kind := it.Kind
		if kind != ProxyKindDynamic {
			kind = ProxyKindStatic
		}
		proto := strings.ToLower(strings.TrimSpace(it.Protocol))
		if proto == "" {
			proto = "http"
		}
		if _, err := stmt.Exec(
			DefaultOwner, kind, proto, it.Host, it.Port,
			it.Username, it.Password, it.RawURI, it.Remark, now,
		); err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		inserted++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.InvalidateCache()
	return inserted, nil
}

func (s *Store) UpdateProxyProbe(id int64, status, exitIP, region string, latencyMs int) error {
	return s.UpdateProxyProbeGeo(id, status, exitIP, region, "", "", 0, 0, latencyMs)
}

func (s *Store) UpdateProxyProbeGeo(id int64, status, exitIP, region, city, timezone string, lat, lng float64, latencyMs int) error {
	_, err := s.db.Exec(`
		UPDATE proxies
		SET status = ?,
		    exit_ip = ?,
		    region = ?,
		    city = CASE WHEN ? <> '' THEN ? ELSE city END,
		    timezone = CASE WHEN ? <> '' THEN ? ELSE timezone END,
		    lat = CASE WHEN ? <> 0 OR ? <> 0 THEN ? ELSE lat END,
		    lng = CASE WHEN ? <> 0 OR ? <> 0 THEN ? ELSE lng END,
		    latency_ms = ?,
		    checked_at = ?
		WHERE id = ? AND owner_id = ?`,
		status, exitIP, region,
		city, city,
		timezone, timezone,
		lat, lng, lat,
		lat, lng, lng,
		latencyMs, time.Now().Unix(), id, DefaultOwner,
	)
	s.InvalidateCache()
	return err
}

func (s *Store) DeleteProxies(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE accounts SET proxy_id=0, proxy_mode='direct', exit_ip='', exit_region='', exit_city='', exit_timezone='', exit_lat=0, exit_lng=0, latency_ms=0 WHERE proxy_id=?`, id); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.Exec(`DELETE FROM proxies WHERE id=? AND owner_id=?`, id, DefaultOwner); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.InvalidateCache()
	return nil
}

func (s *Store) DeleteFailedProxies() (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	_, _ = tx.Exec(`UPDATE accounts SET proxy_id=0, proxy_mode='direct' WHERE proxy_id IN (SELECT id FROM proxies WHERE owner_id=? AND status='fail')`, DefaultOwner)
	res, err := tx.Exec(`DELETE FROM proxies WHERE owner_id=? AND status='fail'`, DefaultOwner)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.InvalidateCache()
	return n, nil
}
