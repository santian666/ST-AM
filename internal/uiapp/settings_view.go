package uiapp

import (
	"fmt"
	"strconv"
	"strings"

	"fymuse/internal/proxy"
	"fymuse/internal/store"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	pageZoomAutoLabel        = "自适应分栏（推荐）"
	hwIsolatedLabel          = "每账号随机独立指纹（推荐）"
	hwNativeLabel            = "使用本机原生硬件特征"
	webrtcProxyOnlyLabel     = "封禁非代理 UDP 防漏（推荐）"
	webrtcDisabledLabel      = "彻底禁用 WebRTC"
	geoFollowIPLabel         = "自动跟随出口 IP（推荐）"
	geoLockChinaLabel        = "固定中国时区 (Asia/Shanghai)"
	settingsControlSelectWid = 258
)

var (
	hwFingerprintChoices = []string{
		hwIsolatedLabel,
		hwNativeLabel,
	}
	webrtcChoices = []string{
		webrtcProxyOnlyLabel,
		webrtcDisabledLabel,
	}
	geoFollowChoices = []string{
		geoFollowIPLabel,
		geoLockChinaLabel,
	}
	pageZoomChoices = []string{
		pageZoomAutoLabel,
		"75%",
		"80%",
		"85%",
		"90%",
		"95%",
		"100%",
		"110%",
		"125%",
	}
)

func formatHwChoice(cfg store.GlobalSettings) string {
	if cfg.HardwareFingerprint == "native" {
		return hwNativeLabel
	}
	return hwIsolatedLabel
}

func parseHwChoice(choice string) string {
	if strings.TrimSpace(choice) == hwNativeLabel {
		return "native"
	}
	return "isolated"
}

func formatWebRTCChoice(cfg store.GlobalSettings) string {
	if cfg.WebRTCMode == "disabled" {
		return webrtcDisabledLabel
	}
	return webrtcProxyOnlyLabel
}

func parseWebRTCChoice(choice string) string {
	trimmed := strings.TrimSpace(choice)
	if trimmed == webrtcDisabledLabel || strings.Contains(trimmed, "彻底") {
		return "disabled"
	}
	return "proxy_only"
}

func formatGeoChoice(cfg store.GlobalSettings) string {
	if cfg.GeoManualLock {
		return geoLockChinaLabel
	}
	return geoFollowIPLabel
}

func parseGeoManualLock(choice string) bool {
	return strings.TrimSpace(choice) == geoLockChinaLabel
}

func formatPageZoomChoice(cfg store.GlobalSettings) string {
	if cfg.PageZoomMode == store.PageZoomModeFixed && cfg.DefaultPageZoom >= 75 && cfg.DefaultPageZoom <= 150 {
		return fmt.Sprintf("%d%%", cfg.DefaultPageZoom)
	}
	return pageZoomAutoLabel
}

func parsePageZoomChoice(choice string) (mode string, pct int) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(choice), "%")
	if n, err := strconv.Atoi(trimmed); err == nil && n >= 75 && n <= 150 {
		return store.PageZoomModeFixed, n
	}
	return store.PageZoomModeAuto, 100
}

type settingsSignals struct {
	hwChoice              *ui.Signal[string]
	webrtcChoice          *ui.Signal[string]
	geoChoice             *ui.Signal[string]
	strictProxyAntiLeak   *ui.Signal[bool]
	autoAssignOnCreate    *ui.Signal[bool]
	defaultAssignStrategy *ui.Signal[string]
	autoLoginConcurrency  *ui.Signal[float64]
	maxWarmViews          *ui.Signal[float64]
	pageZoomChoice        *ui.Signal[string]
	lowSpecMode           *ui.Signal[bool]
	minimizeToTray        *ui.Signal[bool]
}

func (a *AppUI) initSettingsSignals(cfg store.GlobalSettings) {
	a.cfgState = settingsSignals{
		hwChoice:              ui.NewSignal(formatHwChoice(cfg)),
		webrtcChoice:          ui.NewSignal(formatWebRTCChoice(cfg)),
		geoChoice:             ui.NewSignal(formatGeoChoice(cfg)),
		strictProxyAntiLeak:   ui.NewSignal(cfg.StrictProxyAntiLeak),
		autoAssignOnCreate:    ui.NewSignal(cfg.AutoAssignOnCreate),
		defaultAssignStrategy: ui.NewSignal(proxy.NormalizeStrategy(cfg.DefaultAssignStrategy)),
		autoLoginConcurrency:  ui.NewSignal(float64(cfg.AutoLoginConcurrency)),
		maxWarmViews:          ui.NewSignal(float64(cfg.MaxWarmViews)),
		pageZoomChoice:        ui.NewSignal(formatPageZoomChoice(cfg)),
		lowSpecMode:           ui.NewSignal(cfg.LowSpecMode),
		minimizeToTray:        ui.NewSignal(cfg.MinimizeToTray),
	}
}

func (a *AppUI) syncSettingsFormFromStore() {
	cfg := a.st.GetGlobalSettings()
	a.cfgState.hwChoice.Set(formatHwChoice(cfg))
	a.cfgState.webrtcChoice.Set(formatWebRTCChoice(cfg))
	a.cfgState.geoChoice.Set(formatGeoChoice(cfg))
	a.cfgState.strictProxyAntiLeak.Set(cfg.StrictProxyAntiLeak)
	a.cfgState.autoAssignOnCreate.Set(cfg.AutoAssignOnCreate)
	a.cfgState.defaultAssignStrategy.Set(proxy.NormalizeStrategy(cfg.DefaultAssignStrategy))
	a.cfgState.autoLoginConcurrency.Set(float64(cfg.AutoLoginConcurrency))
	a.cfgState.maxWarmViews.Set(float64(cfg.MaxWarmViews))
	a.cfgState.pageZoomChoice.Set(formatPageZoomChoice(cfg))
	a.cfgState.lowSpecMode.Set(cfg.LowSpecMode)
	a.cfgState.minimizeToTray.Set(cfg.MinimizeToTray)
}

func (a *AppUI) stepSessionZoom(deltaPct int) {
	cur := a.st.GetGlobalSettings()
	base := ((a.envMgr.EffectivePageZoomPct() + 2) / 5) * 5
	nextPct := base + deltaPct
	if nextPct < 75 {
		nextPct = 75
	} else if nextPct > 150 {
		nextPct = 150
	}
	cur.PageZoomMode = store.PageZoomModeFixed
	cur.DefaultPageZoom = nextPct
	_ = a.st.SaveGlobalSettings(cur)
	a.cfgState.pageZoomChoice.Set(formatPageZoomChoice(cur))
	a.envMgr.ApplyGlobalSettingsToActiveViews(a.activeAccID.Peek())
	a.effectiveZoomPct.Set(a.envMgr.EffectivePageZoomPct())
	a.toast(fmt.Sprintf("会话网页缩放：%d%%（按 Ctrl+0 恢复自适应）", nextPct))
}

func (a *AppUI) resetSessionZoomAuto() {
	cur := a.st.GetGlobalSettings()
	cur.PageZoomMode = store.PageZoomModeAuto
	cur.DefaultPageZoom = 100
	_ = a.st.SaveGlobalSettings(cur)
	a.cfgState.pageZoomChoice.Set(pageZoomAutoLabel)
	a.envMgr.ApplyGlobalSettingsToActiveViews(a.activeAccID.Peek())
	eff := a.envMgr.EffectivePageZoomPct()
	a.effectiveZoomPct.Set(eff)
	a.toast(fmt.Sprintf("已恢复自适应分栏缩放（当前 %d%%）", eff))
}

func renderSettingsDivider(tk visualTokens) {
	ui.Box().Style(s.Height(1), s.AlignSelf(s.Stretch), s.Background(tk.BorderSubtle))
}

func renderSettingsSectionHeader(title, badge string, tk visualTokens) {
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
		ui.Box().Style(s.Width(3.5), s.Height(14), s.Radius(2), s.Background(tk.Primary), s.NoShrink(true))
		ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.NoWrap(true))
		if badge != "" {
			renderSoftPill(badge, "", tk.SuccessBg, tk.SuccessTxt)
		}
	})
}

// renderGlobalSettingsStage 渲染清爽等宽共轴的「设置」视图：完整覆盖真实指纹防泄漏新环境、代理并发与会话窗口，单屏完整展示零截断
func (a *AppUI) renderGlobalSettingsStage() {
	strategies := []string{
		proxy.StrategySmart,
		proxy.StrategyStaticOnly,
		proxy.StrategyDynamicOnly,
	}

	ui.ScrollView().Style(styleSettingsScroll, s.Dynamic(func() s.Attr {
		return s.Background(themeTokens(a.darkTheme.Get()).AppBg)
	})).Label("设置").Children(func() {
		ui.Column().Style(
			s.Padding(10, 28, 12, 28),
			s.Gap(8),
			s.MaxWidth(860),
			s.AlignSelf(s.Center),
			s.Width(s.Fill),
		).Children(func() {
			// 监听变更并即时自动落盘热生效，无需手动点击保存
			ui.Dynamic(func() {
				hwMode := parseHwChoice(a.cfgState.hwChoice.Get())
				rtcMode := parseWebRTCChoice(a.cfgState.webrtcChoice.Get())
				geoLock := parseGeoManualLock(a.cfgState.geoChoice.Get())
				strictLeak := a.cfgState.strictProxyAntiLeak.Get()
				autoAssign := a.cfgState.autoAssignOnCreate.Get()
				strategy := proxy.NormalizeStrategy(a.cfgState.defaultAssignStrategy.Get())
				loginConc := int(a.cfgState.autoLoginConcurrency.Get())
				if loginConc < 1 {
					loginConc = 1
				} else if loginConc > 20 {
					loginConc = 20
				}
				warm := int(a.cfgState.maxWarmViews.Get())
				if warm < 1 {
					warm = 1
				} else if warm > 30 {
					warm = 30
				}
				lowSpec := a.cfgState.lowSpecMode.Get()
				tray := a.cfgState.minimizeToTray.Get()
				zoomMode, zoomPct := parsePageZoomChoice(a.cfgState.pageZoomChoice.Get())

				cur := a.st.GetGlobalSettings()
				if cur.HardwareFingerprint != hwMode ||
					cur.WebRTCMode != rtcMode ||
					cur.GeoManualLock != geoLock ||
					cur.StrictProxyAntiLeak != strictLeak ||
					cur.AutoAssignOnCreate != autoAssign ||
					cur.DefaultAssignStrategy != strategy ||
					cur.AutoLoginConcurrency != loginConc ||
					cur.MaxWarmViews != warm ||
					cur.PageZoomMode != zoomMode ||
					(zoomMode == store.PageZoomModeFixed && cur.DefaultPageZoom != zoomPct) ||
					cur.LowSpecMode != lowSpec ||
					cur.MinimizeToTray != tray {
					cur.HardwareFingerprint = hwMode
					cur.WebRTCMode = rtcMode
					cur.GeoManualLock = geoLock
					cur.StrictProxyAntiLeak = strictLeak
					cur.AutoAssignOnCreate = autoAssign
					cur.DefaultAssignStrategy = strategy
					cur.AutoLoginConcurrency = loginConc
					cur.MaxWarmViews = warm
					cur.PageZoomMode = zoomMode
					if zoomMode == store.PageZoomModeFixed {
						cur.DefaultPageZoom = zoomPct
					} else {
						cur.DefaultPageZoom = 100
					}
					cur.LowSpecMode = lowSpec
					cur.MinimizeToTray = tray
					cur.AutoProbeOnBind = true
					cur.SharedIPWarning = true
					cur.AutoSyncAccountInfo = true
					_ = a.st.SaveGlobalSettings(cur)
					a.envMgr.ApplyGlobalSettingsToActiveViews(a.activeAccID.Peek())
					a.effectiveZoomPct.Set(a.envMgr.EffectivePageZoomPct())
					a.reloadAccounts()
				}
			})

			ui.Dynamic(func() {
				tk := themeTokens(a.darkTheme.Get())
				cardStyle := s.Of(
					s.Padding(10, 18),
					s.Gap(6),
					s.Radius(11),
					s.Background(tk.CardBg),
					s.BorderWidth(1),
					s.BorderColor(tk.Border),
					s.AlignSelf(s.Stretch),
					cardRestingShadow,
				)
				rowStyle := s.Of(
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Gap(16),
					s.AlignSelf(s.Stretch),
				)
				descStyle := s.Of(
					s.FontSize(11.5),
					s.TextColor(tk.SubText),
					s.SingleLine(true),
				)

				// 顶部页头
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.AlignSelf(s.Stretch), s.Padding(0, 2)).Children(func() {
					ui.Text("设置").Style(s.FontSize(17), s.FontWeight(s.Bold))
					ui.Spacer()
					ui.Text("所有修改自动保存并即时热更新到环境").Style(descStyle)
				})

				// 零、软件版本与 GitHub 在线更新（自动检测新版提示 + 一键下载覆盖旧版）
				ui.Dynamic(func() {
					us := a.updStatus.Get()
					updCardBd := tk.Border
					if us.HasUpdate {
						updCardBd = tk.PrimarySoftBd
					}
					ui.Row().Label("软件版本更新卡片").Style(
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Padding(10, 18),
						s.Gap(14),
						s.Radius(11),
						s.Background(tk.CardBg),
						s.BorderWidth(1),
						s.BorderColor(updCardBd),
						s.AlignSelf(s.Stretch),
						cardRestingShadow,
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Box().Style(s.Width(3.5), s.Height(14), s.Radius(2), s.Background(tk.Primary), s.NoShrink(true))
								ui.Text(fmt.Sprintf("软件版本与在线更新 · v%s", us.CurrentVersion)).Style(s.FontSize(13.5), s.FontWeight(s.Bold), s.NoWrap(true))
								switch {
								case us.ReadyRestart:
									renderSoftPill("覆盖完成，正在重启…", "", tk.SuccessBg, tk.SuccessTxt)
								case us.Downloading:
									renderSoftPill(fmt.Sprintf("下载更新中 %d%%", us.DownloadPct), "", tk.PrimarySoftBg, tk.Primary)
								case us.Checking:
									renderSoftPill("正在检测 GitHub…", "", tk.PrimarySoftBg, tk.Primary)
								case us.HasUpdate && us.LatestVersion != "":
									renderSoftPill("发现新版本 v"+us.LatestVersion, "", tk.WarnBg, tk.WarnTxt)
								case us.ErrText != "":
									renderSoftPill("检测失败", us.ErrText, tk.DangerBg, tk.DangerTxt)
								case us.CheckedAt > 0:
									renderSoftPill("已是最新版本", "", tk.SuccessBg, tk.SuccessTxt)
								default:
									renderSoftPill("自动检测已开启", "", tk.ChipBg, tk.ChipTxt)
								}
							})

							switch {
							case us.Downloading:
								ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.AlignSelf(s.Stretch)).Children(func() {
									pct := float32(us.DownloadPct)
									if pct < 4 {
										pct = 4
									} else if pct > 100 {
										pct = 100
									}
									ui.Row().Style(s.Width(160), s.Height(5), s.Radius(3), s.Background(tk.TrackBg), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {
										ui.Box().Style(s.Width(160*pct/100), s.Height(5), s.Radius(3), s.Background(tk.Primary), s.NoShrink(true))
									})
									if us.TotalMB > 0 {
										ui.Text(fmt.Sprintf("已下载 %.1f / %.1f MB，校验通过后自动覆盖旧版并重启（数据完整保留）", us.DownloadedMB, us.TotalMB)).Style(descStyle)
									} else {
										ui.Text("正在流式下载更新包，校验通过后自动覆盖旧版并重启…").Style(descStyle)
									}
								})
							case us.ErrText != "":
								ui.Text(us.ErrText).Style(s.FontSize(11.5), s.TextColor(tk.DangerTxt), s.SingleLine(true))
							case us.HasUpdate && us.LatestVersion != "":
								note := fmt.Sprintf("检测到 GitHub 最新正式版 v%s，点击右侧「立即更新」自动下载覆盖旧版并保留全部账号与代理数据", us.LatestVersion)
								if us.SummaryNote != "" {
									note = fmt.Sprintf("新版本 v%s：%s（点击右侧自动下载覆盖升级，原有数据完整保留）", us.LatestVersion, us.SummaryNote)
								}
								ui.Text(note).Style(descStyle)
							default:
								ui.Text("自动从 GitHub (santian666/ST-AM) 检测新版本，覆盖升级完整保留本地全部账号与代理池数据").Style(descStyle)
							}
						})

						ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Button(func() string {
								if us.Checking {
									return "检测中…"
								}
								return "检查更新"
							}).Label("检查更新按钮").Disabled(us.Checking || us.Downloading || us.ReadyRestart).OnClick(func() {
								a.triggerManualUpdateCheck()
							})

							if us.HasUpdate || us.Downloading || us.ReadyRestart {
								btnLbl := "立即更新"
								if us.Downloading {
									btnLbl = fmt.Sprintf("下载中 %d%%", us.DownloadPct)
								} else if us.ReadyRestart {
									btnLbl = "正在重启…"
								} else if us.LatestVersion != "" {
									btnLbl = "立即更新 v" + us.LatestVersion
								}
								ui.PrimaryButton(btnLbl).Label("立即更新按钮").Disabled(us.Downloading || us.ReadyRestart).OnClick(func() {
									a.triggerOneClickSelfUpdate()
								})
							}
						})
					})
				})

				// 一、真实指纹环境与防泄漏（新内核环境配置）
				ui.Column().Style(cardStyle).Children(func() {
					renderSettingsSectionHeader("真实指纹环境与防泄漏", "Chromium 内核级模拟已启用", tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("每账号随机硬件指纹（Canvas / WebGL / 声卡 / 设备）").Style(styleBold)
							ui.Text("每个账号随机分配互不相同的显卡、CPU、内存、屏幕与画布声卡特征并独立固化").Style(descStyle)
						})
						ui.Select(a.cfgState.hwChoice, hwFingerprintChoices).Label("硬件指纹隔离模式").Style(s.Width(settingsControlSelectWid), s.NoShrink(true))
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("WebRTC 防泄漏策略").Style(styleBold)
							ui.Text("内核级拦截局域网与非代理 UDP 探测，防真实 IP 泄漏且保留网页语音").Style(descStyle)
						})
						ui.Select(a.cfgState.webrtcChoice, webrtcChoices).Label("WebRTC防泄漏模式").Style(s.Width(settingsControlSelectWid), s.NoShrink(true))
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("时区 / 语言 / 地理坐标").Style(styleBold)
							ui.Text("自动按出口 IP 国家与城市同步 IANA 时区、浏览器语种与经纬度坐标").Style(descStyle)
						})
						ui.Select(a.cfgState.geoChoice, geoFollowChoices).Label("时区与语言模式").Style(s.Width(settingsControlSelectWid), s.NoShrink(true))
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("代理异常阻断直连（防真实 IP 泄漏）").Style(styleBold)
							ui.Text("已绑代理账号遇代理失效时直接阻断请求，严禁回退本地网络暴露本机 IP").Style(descStyle)
						})
						ui.Switch(a.cfgState.strictProxyAntiLeak, "").Label("代理异常阻断直连")
					})
				})

				// 二、代理分配与并发登录
				ui.Column().Style(cardStyle).Children(func() {
					renderSettingsSectionHeader("代理分配与并发登录", "", tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("新建账号自动分配代理 IP").Style(styleBold)
							ui.Text("新增或批量导入时自动从代理池绑定独立 IP；代理池为空时自动走本机直连").Style(descStyle)
						})
						ui.Switch(a.cfgState.autoAssignOnCreate, "").Label("新建账号自动分配代理 IP")
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("默认代理分配策略").Style(styleBold)
							ui.Text("静态住宅 IP 一对一独享优先，或由动态网关自动派生独立粘性出口").Style(descStyle)
						})
						ui.Select(a.cfgState.defaultAssignStrategy, strategies).Label("默认代理分配模式").Style(s.Width(settingsControlSelectWid), s.NoShrink(true))
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("批量自动登录并发页面数").Style(styleBold)
							ui.Text("同时执行自动填邮与接码登录的独立环境数（已默认开启后台反节流提速）").Style(descStyle)
						})
						ui.NumberInput(a.cfgState.autoLoginConcurrency, 1, 20, 1).Label("批量自动登录并发数").Style(s.Width(132), s.NoShrink(true))
					})
				})

				// 三、会话显示与系统
				ui.Column().Style(cardStyle).Children(func() {
					renderSettingsSectionHeader("会话显示与系统", "", tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("会话网页缩放").Style(styleBold)
							ui.Text(func() string {
								return fmt.Sprintf("高分屏与窄分栏自动对齐整数像素网格，清晰不变形（当前 %d%%，支持 Ctrl+滚轮）", a.effectiveZoomPct.Get())
							}).Style(descStyle)
						})
						choices := pageZoomChoices
						curChoice := a.cfgState.pageZoomChoice.Peek()
						hasCur := false
						for _, ch := range choices {
							if ch == curChoice {
								hasCur = true
								break
							}
						}
						if !hasCur && curChoice != "" {
							choices = append([]string{curChoice}, choices...)
						}
						ui.Select(a.cfgState.pageZoomChoice, choices).Label("会话网页缩放模式").Style(s.Width(settingsControlSelectWid), s.NoShrink(true))
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("后台同时保活会话数").Style(styleBold)
							ui.Text("多平台合计驻留内存实现 0ms 秒切的会话数，超限仅释放闲置内存、不掉登录态").Style(descStyle)
						})
						ui.NumberInput(a.cfgState.maxWarmViews, 1, 30, 1).Label("后台保活账号数").Style(s.Width(132), s.NoShrink(true))
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("低配电脑省内存流畅模式").Style(styleBold)
							ui.Text("自动压缩后台网页内存占用、闲置 3 分钟自动休眠并关闭启动预热，老款低内存电脑更流畅").Style(descStyle)
						})
						ui.Switch(a.cfgState.lowSpecMode, "").Label("低配省内存模式")
					})

					renderSettingsDivider(tk)

					ui.Row().Style(rowStyle).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("关闭窗口时最小化到托盘").Style(styleBold)
							ui.Text("点击右上角关闭隐藏至系统托盘继续运行，右键托盘图标可退出").Style(descStyle)
						})
						ui.Switch(a.cfgState.minimizeToTray, "").Label("关闭最小化到托盘")
					})
				})
			})
		})
	})
}
