package uiapp

import (
	"fymuse/assets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func svgIcon(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + shapes + `</svg>`))
}

var (
	BrandLogoSVG = ui.MustParseSVG(assets.LogoSVG)

	IconPlus    = svgIcon(`<path d="M12 5v14M5 12h14"/>`)
	IconRefresh = svgIcon(`<path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74 2.74L21 16"/><path d="M16 16h5v5"/>`)
	IconBack    = svgIcon(`<path d="m15 18-6-6 6-6"/>`)
	IconShuffle = svgIcon(`<path d="m18 14 4 4-4 4"/><path d="m18 2 4 4-4 4"/><path d="M2 18h1.973a4 4 0 0 0 3.3-1.7l5.454-8.6a4 4 0 0 1 3.3-1.7H22"/><path d="M2 6h1.972a4 4 0 0 1 3.6 2.2"/><path d="M22 18h-6.041a4 4 0 0 1-3.3-1.8l-.359-.45"/>`)
	IconGlobe   = svgIcon(`<circle cx="12" cy="12" r="10"/><path d="M2 12h20"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"/>`)
	IconGear    = svgIcon(`<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-2.9 1.2V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-2.9-1.2l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1A1.7 1.7 0 0 0 3 15.4H3a2 2 0 1 1 0-4h.1A1.7 1.7 0 0 0 4.6 9l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9.3A1.7 1.7 0 0 0 10.4 5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8v.1a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z"/>`)
	IconSun     = svgIcon(`<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>`)
	IconMoon    = svgIcon(`<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>`)
	IconMore    = svgIcon(`<circle cx="12" cy="12" r="1.5"/><circle cx="19" cy="12" r="1.5"/><circle cx="5" cy="12" r="1.5"/>`)
	IconArchive = svgIcon(`<rect width="20" height="5" x="2" y="3" rx="1"/><path d="M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8"/><path d="M10 12h4"/>`)
	IconTrash   = svgIcon(`<path d="M3 6h18"/><path d="M19 6v14c0 1-1 2-2 2H7c-1 0-2-1-2-2V6"/><path d="M8 6V4c0-1 1-2 2-2h4c1 0 2 1 2 2v2"/>`)
)

// visualTokens 现代桌面配色体系（浅色对齐 multi 清爽高对比白+冰蓝层次，深色为柔和深空灰蓝）
type visualTokens struct {
	AppBg            s.Color
	RailBg           s.Color
	RailHover        s.Color
	RailActiveBg     s.Color
	ListBg           s.Color
	TopbarBg         s.Color
	Border           s.Color
	BorderSubtle     s.Color
	Primary          s.Color
	PrimarySoftBg    s.Color
	PrimarySoftBd    s.Color
	CardBg           s.Color
	CardHoverBg      s.Color
	CardActiveBg     s.Color
	CardActiveBd     s.Color
	CardLowBg        s.Color
	CardLowBd        s.Color
	CardDepletedBg   s.Color
	CardDepletedBd   s.Color
	AvatarPendingBg  s.Color
	AvatarPendingTxt s.Color
	SuccessBg        s.Color
	SuccessTxt       s.Color
	WarnBg           s.Color
	WarnTxt          s.Color
	DangerBg         s.Color
	DangerTxt        s.Color
	ChipBg           s.Color
	ChipTxt          s.Color
	SubText          s.Color
	TrackBg          s.Color
}

func themeTokens(dark bool) visualTokens {
	if dark {
		return visualTokens{
			AppBg:            s.Hex("#0B1120"),
			RailBg:           s.Hex("#0F172A"),
			RailHover:        s.Hex("#1E293B"),
			RailActiveBg:     s.Hex("#172554"),
			ListBg:           s.Hex("#111827"),
			TopbarBg:         s.Hex("#111827"),
			Border:           s.Hex("#1F2937"),
			BorderSubtle:     s.Hex("#1E293B"),
			Primary:          s.Hex("#3B82F6"),
			PrimarySoftBg:    s.Hex("#172554"),
			PrimarySoftBd:    s.Hex("#2563EB"),
			CardBg:           s.Hex("#161F30"),
			CardHoverBg:      s.Hex("#1C273C"),
			CardActiveBg:     s.Hex("#172846"),
			CardActiveBd:     s.Hex("#3B82F6"),
			CardLowBg:        s.Hex("#272011"),
			CardLowBd:        s.Hex("#D97706"),
			CardDepletedBg:   s.Hex("#2A1519"),
			CardDepletedBd:   s.Hex("#EF4444"),
			AvatarPendingBg:  s.Hex("#1E293B"),
			AvatarPendingTxt: s.Hex("#94A3B8"),
			SuccessBg:        s.Hex("#064E3B"),
			SuccessTxt:       s.Hex("#34D399"),
			WarnBg:           s.Hex("#451A03"),
			WarnTxt:          s.Hex("#FBBF24"),
			DangerBg:         s.Hex("#450A0A"),
			DangerTxt:        s.Hex("#F87171"),
			ChipBg:           s.Hex("#1E293B"),
			ChipTxt:          s.Hex("#CBD5E1"),
			SubText:          s.Hex("#94A3B8"),
			TrackBg:          s.Hex("#283548"),
		}
	}
	return visualTokens{
		AppBg:            s.Hex("#F7F9FC"),
		RailBg:           s.Hex("#F2F5FA"),
		RailHover:        s.Hex("#E6ECF5"),
		RailActiveBg:     s.Hex("#E3EEFF"),
		ListBg:           s.Hex("#FFFFFF"),
		TopbarBg:         s.Hex("#FFFFFF"),
		Border:           s.Hex("#E6EBF2"),
		BorderSubtle:     s.Hex("#EDF2F8"),
		Primary:          s.Hex("#0064E0"),
		PrimarySoftBg:    s.Hex("#EBF3FF"),
		PrimarySoftBd:    s.Hex("#B8D6FF"),
		CardBg:           s.Hex("#FFFFFF"),
		CardHoverBg:      s.Hex("#F7FAFF"),
		CardActiveBg:     s.Hex("#E8F2FF"),
		CardActiveBd:     s.Hex("#8FBFFF"),
		CardLowBg:        s.Hex("#FFFCF2"),
		CardLowBd:        s.Hex("#F5D08A"),
		CardDepletedBg:   s.Hex("#FFF7F7"),
		CardDepletedBd:   s.Hex("#FCA5A5"),
		AvatarPendingBg:  s.Hex("#F1F5F9"),
		AvatarPendingTxt: s.Hex("#475569"),
		SuccessBg:        s.Hex("#DCFCE7"),
		SuccessTxt:       s.Hex("#047857"),
		WarnBg:           s.Hex("#FEF3C7"),
		WarnTxt:          s.Hex("#B45309"),
		DangerBg:         s.Hex("#FEE2E2"),
		DangerTxt:        s.Hex("#B91C1C"),
		ChipBg:           s.Hex("#EEF2F7"),
		ChipTxt:          s.Hex("#334155"),
		SubText:          s.Hex("#475569"),
		TrackBg:          s.Hex("#DCE4EE"),
	}
}

// softBrandTint 为平台品牌色生成清透浅底与高可读文字色，告别刺眼纯色大方块
func softBrandTint(hexColor string, dark bool) (bg s.Color, fg s.Color) {
	if dark {
		return s.Hex("#1E293B"), s.Hex("#60A5FA")
	}
	switch hexColor {
	case "#10A37F":
		return s.Hex("#E6F7F2"), s.Hex("#0D8A6A")
	case "#D97757":
		return s.Hex("#FDF0EB"), s.Hex("#C25938")
	case "#4F46E5", "#7C3AED":
		return s.Hex("#EEF2FF"), s.Hex("#4F46E5")
	default:
		return s.Hex("#E8F1FF"), s.Hex("#0064E0")
	}
}

var (
	cardRestingShadow = s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(15, 23, 42, 0.03)})
	cardActiveShadow  = s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 100, 224, 0.09)})

	styleRoot = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
		s.TextColor(s.Palette.Text),
	)
	styleTopbar = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Height(40),
		s.Gap(8),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	)
	styleWorkspaceSheet = s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Radius(11, 0, 0, 0),
		s.BorderWidth(1, 0, 0, 1),
		s.Overflow(s.Clip),
	)
	styleWorkspaceRow = s.Of(
		s.Direction(s.Horizontal),
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Height(s.Fill),
	)
	styleFillSplit = s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Height(s.Fill),
	)

	// 最左侧极简导航导轨（与顶栏同色无缝融为一体式外框）
	stylePlatformRail = s.Of(
		s.Width(50),
		s.Height(s.Fill),
		s.NoShrink(true),
		s.Padding(6, 6, 10, 6),
		s.Gap(8),
		s.Align(s.Center),
	)
	styleRailScroll = s.Of(
		s.Grow(1),
		s.MinHeight(0),
		s.AlignSelf(s.Stretch),
	)
	styleRailGhostBtn = s.Of(
		s.Width(34),
		s.Height(34),
		s.Radius(10),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.TextColor(s.Palette.TextMuted),
	)
	styleIcon16 = s.Of(s.Width(16), s.Height(16), s.NoShrink(true))

	// 中间列：清爽纯白账号列表栏
	styleLeftPane = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.BorderWidth(0, 1, 0, 0),
	)
	styleLeftHeader = s.Of(
		s.Padding(8, 10, 7, 10),
		s.Gap(6),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
		s.BorderWidth(0, 0, 1, 0),
	)
	styleLeftScroll = s.Of(
		s.Grow(1),
		s.MinHeight(0),
		s.AlignSelf(s.Stretch),
	)
	styleLeftListBody = s.Of(
		s.Padding(6, 8, 8, 8),
		s.Gap(5),
		s.AlignSelf(s.Stretch),
	)
	styleLeftFooter = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Padding(5, 10),
		s.Gap(5),
		s.BorderWidth(1, 0, 0, 0),
		s.NoShrink(true),
		s.AlignSelf(s.Stretch),
	)

	// 右侧：独立对话框舞台
	styleRightPane = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
	)
	styleChatTopbar = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Height(39),
		s.Gap(8),
		s.Padding(0, 14),
		s.BorderWidth(0, 0, 1, 0),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
		s.Overflow(s.Clip),
	)
	styleGhostIcon28 = s.Of(
		s.Width(28),
		s.Height(28),
		s.Radius(7),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)
	styleCenterStage = s.Of(
		s.Grow(1),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
		s.Padding(24),
	)

	// 表格与设置页容器
	styleToolbar = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(8),
		s.Padding(12, 16, 8, 16),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	)
	styleMainStage = s.Of(
		s.Grow(1),
		s.MinHeight(0),
		s.Padding(4, 16, 12, 16),
		s.Gap(8),
		s.AlignSelf(s.Stretch),
	)
	styleTableCard = s.Of(
		s.Grow(1),
		s.MinHeight(0),
		s.AlignSelf(s.Stretch),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(10),
		s.Overflow(s.Clip),
	)
	styleSettingsScroll = s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Height(s.Fill),
	)
	styleSettingsSection = s.Of(
		s.Padding(16, 18),
		s.Gap(12),
		s.Radius(12),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
	)
	styleSettingRow = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(12),
		s.AlignSelf(s.Stretch),
	)
	styleFooterBar = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(12),
		s.Padding(0, 4),
		s.NoShrink(true),
		s.AlignSelf(s.Stretch),
	)

	styleSubText    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
	styleIcon14     = s.Of(s.Width(14), s.Height(14), s.NoShrink(true))
	styleNoWrap     = s.Of(s.NoWrap(true))
	styleBold       = s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true))
	styleGreen      = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Success), s.NoWrap(true))
	styleGreen11    = s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Success), s.NoWrap(true))
	styleWarn11     = s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Warning), s.NoWrap(true))
	styleDanger11   = s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Danger), s.NoWrap(true))
	styleDanger12   = s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoWrap(true))
	styleMuted12    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	styleMuted11    = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	styleAccent12   = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent), s.NoWrap(true))
	styleAccent11   = s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent), s.NoWrap(true))
	styleDialogFoot = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch), s.Padding(6, 0, 0, 0))
	styleFieldCol   = s.Of(s.Gap(4), s.AlignSelf(s.Stretch))
	styleFieldLabel = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
)
