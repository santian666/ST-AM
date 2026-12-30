package uiapp

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fymuse/internal/env"
	"fymuse/internal/proxy"
	"fymuse/internal/store"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type dialogsState struct {
	// 0. 添加 / 启用平台弹窗
	platOpen  *ui.Signal[bool]
	platName  *ui.Signal[string]
	platShort *ui.Signal[string]
	platURL   *ui.Signal[string]
	platColor *ui.Signal[string]

	// 1. 新增账号弹窗（按输入行数自动新增对应数量账号，自动归属当前选中平台）
	createOpen       *ui.Signal[bool]
	createName       *ui.Signal[string]
	createGroup      *ui.Signal[string]
	createRemark     *ui.Signal[string]
	createCookie     *ui.Signal[string]
	createAutoAssign *ui.Signal[bool]
	createStrategy   *ui.Signal[string]

	// 2. 编辑账号与绑定代理弹窗
	editOpen        *ui.Signal[bool]
	editAccID       int64
	editOrigCookie  string
	editName        *ui.Signal[string]
	editGroup       *ui.Signal[string]
	editRemark      *ui.Signal[string]
	editEmail       *ui.Signal[string]
	editPassword    *ui.Signal[string]
	editMailURL     *ui.Signal[string]
	editFpDetail    *ui.Signal[string]
	editProxyChoice *ui.Signal[string]
	editProxyOpts   *ui.Signal[[]string]
	editProxyMap    map[string]store.ProxyItem

	// 3. 账号 Cookie 导入 / 导出弹窗
	cookieOpen    *ui.Signal[bool]
	cookieAccID   int64
	cookieAccName *ui.Signal[string]
	cookieText    *ui.Signal[string]

	// 4. 自动分配代理池弹窗
	assignOpen     *ui.Signal[bool]
	assignScope    *ui.Signal[string]
	assignStrategy *ui.Signal[string]

	// 5. 批量导入代理弹窗
	importOpen      *ui.Signal[bool]
	importKind      *ui.Signal[string]
	importProto     *ui.Signal[string]
	importText      *ui.Signal[string]
	importAutoProbe *ui.Signal[bool]

	// 6. 批量设分组弹窗
	groupOpen    *ui.Signal[bool]
	groupDraft   *ui.Signal[string]
	groupFromMgr bool

	// 7. 删除账号确认弹窗
	delOpen   *ui.Signal[bool]
	delTarget []int64
}

func (a *AppUI) initDialogs() {
	cfg := a.st.GetGlobalSettings()
	a.dlg = dialogsState{
		platOpen:  ui.NewSignal(false),
		platName:  ui.NewSignal(""),
		platShort: ui.NewSignal(""),
		platURL:   ui.NewSignal(""),
		platColor: ui.NewSignal("#2563EB"),

		createOpen:       ui.NewSignal(false),
		createName:       ui.NewSignal(""),
		createGroup:      ui.NewSignal(store.DefaultGroup),
		createRemark:     ui.NewSignal(""),
		createCookie:     ui.NewSignal(""),
		createAutoAssign: ui.NewSignal(cfg.AutoAssignOnCreate),
		createStrategy:   ui.NewSignal(cfg.DefaultAssignStrategy),

		editOpen:        ui.NewSignal(false),
		editName:        ui.NewSignal(""),
		editGroup:       ui.NewSignal(""),
		editRemark:      ui.NewSignal(""),
		editEmail:       ui.NewSignal(""),
		editPassword:    ui.NewSignal(""),
		editMailURL:     ui.NewSignal(""),
		editFpDetail:    ui.NewSignal(""),
		editProxyChoice: ui.NewSignal("直连（不使用代理）"),
		editProxyOpts:   ui.NewSignalFunc([]string{"直连（不使用代理）"}, nil),
		editProxyMap:    make(map[string]store.ProxyItem),

		cookieOpen:    ui.NewSignal(false),
		cookieAccName: ui.NewSignal(""),
		cookieText:    ui.NewSignal(""),

		assignOpen:     ui.NewSignal(false),
		assignScope:    ui.NewSignal("当前平台未分配代理的账号"),
		assignStrategy: ui.NewSignal(cfg.DefaultAssignStrategy),

		importOpen:      ui.NewSignal(false),
		importKind:      ui.NewSignal("自动识别（含 {session} 归为动态，其余归为静态）"),
		importProto:     ui.NewSignal("socks5"),
		importText:      ui.NewSignal(""),
		importAutoProbe: ui.NewSignal(true),

		groupOpen:  ui.NewSignal(false),
		groupDraft: ui.NewSignal(store.DefaultGroup),

		delOpen: ui.NewSignal(false),
	}
}

func (a *AppUI) openAddPlatformDialog() {
	a.dlg.platName.Set("")
	a.dlg.platShort.Set("")
	a.dlg.platURL.Set("")
	a.dlg.platColor.Set("#0EA5E9")
	a.dlg.platOpen.Set(true)
}

func (a *AppUI) openCreateAccountDialog() {
	cfg := a.st.GetGlobalSettings()
	st, _ := a.st.GetSummaryStats()

	a.dlg.createName.Set("")
	if g := a.accGroup.Peek(); g != "" && g != "全部分组" {
		a.dlg.createGroup.Set(g)
	} else {
		a.dlg.createGroup.Set(store.DefaultGroup)
	}
	a.dlg.createRemark.Set("")
	a.dlg.createCookie.Set("")
	a.dlg.createAutoAssign.Set(cfg.AutoAssignOnCreate && (st.StaticProxies+st.DynamicProxies > 0))
	a.dlg.createStrategy.Set(cfg.DefaultAssignStrategy)
	a.dlg.createOpen.Set(true)
}

func (a *AppUI) openEditAccountDialog(acc store.AccountEnv) {
	a.dlg.editAccID = acc.ID
	a.dlg.editOrigCookie = acc.CookieRaw
	a.dlg.editName.Set(acc.Name)
	a.dlg.editGroup.Set(acc.GroupName)
	a.dlg.editRemark.Set(acc.Remark)
	a.dlg.editEmail.Set(acc.LoginEmail)
	a.dlg.editPassword.Set(acc.LoginPassword)
	a.dlg.editMailURL.Set(acc.MailAPIURL)
	a.dlg.editFpDetail.Set(env.BuildFingerprintForAccount(acc, a.st.GetGlobalSettings()).DetailLabel())

	proxies, _ := a.st.ListProxies(store.ProxyFilter{Limit: 5000})
	directLabel := "直连（不使用代理）"
	opts := []string{directLabel}
	pmap := make(map[string]store.ProxyItem, len(proxies))
	chosenLabel := directLabel
	for _, p := range proxies {
		kindTag := "静态"
		if p.Kind == store.ProxyKindDynamic {
			kindTag = "动态"
		}
		rem := ""
		if p.Remark != "" {
			rem = " · " + p.Remark
		}
		label := fmt.Sprintf("#%d [%s] %s:%d%s", p.ID, kindTag, p.Host, p.Port, rem)
		opts = append(opts, label)
		pmap[label] = p
		if p.ID == acc.ProxyID {
			chosenLabel = label
		}
	}
	a.dlg.editProxyMap = pmap
	a.dlg.editProxyOpts.Set(opts)
	a.dlg.editProxyChoice.Set(chosenLabel)
	a.dlg.editOpen.Set(true)
}

func (a *AppUI) openCookieDialog(acc store.AccountEnv) {
	a.dlg.cookieAccID = acc.ID
	a.dlg.cookieAccName.Set(acc.Name)
	a.dlg.cookieText.Set(acc.CookieRaw)
	a.dlg.cookieOpen.Set(true)
}

func (a *AppUI) openAutoAssignDialog() {
	cfg := a.st.GetGlobalSettings()
	a.dlg.assignStrategy.Set(cfg.DefaultAssignStrategy)
	if a.batchMode.Peek() && a.accChosen.Len() > 0 {
		a.dlg.assignScope.Set("左侧勾选的账号")
	} else {
		a.dlg.assignScope.Set("当前平台未分配代理的账号")
	}
	a.dlg.assignOpen.Set(true)
}

func (a *AppUI) openImportProxyDialog() {
	a.dlg.importText.Set("")
	a.dlg.importOpen.Set(true)
}

func (a *AppUI) openBatchGroupDialog() {
	a.dlg.groupDraft.Set(store.DefaultGroup)
	a.dlg.groupFromMgr = false
	a.dlg.groupOpen.Set(true)
}

func (a *AppUI) confirmDeleteAccounts(ids []int64) {
	if len(ids) == 0 {
		return
	}
	a.dlg.delTarget = ids
	a.dlg.delOpen.Set(true)
}

func (a *AppUI) mountDialogs() {
	strategies := []string{
		proxy.StrategySmart,
		proxy.StrategyStaticOnly,
		proxy.StrategyDynamicOnly,
	}

	// 0. 添加 / 启用平台弹窗
	ui.Dialog(a.dlg.platOpen, func(panel ui.Element) {
		panel.Style(s.Width(560), s.Gap(10))
		ui.Text("添加或启用 AI 平台").Style(s.FontSize(15), s.FontWeight(s.Bold))
		ui.Text("点击即可在左侧导轨启用对应平台，各个平台下的账号独立展示、互不干扰。").Style(styleSubText)

		ui.Text("常用平台一键启用 / 隐藏").Style(styleFieldLabel)
		ui.ScrollView().Style(s.MaxHeight(248), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Gap(8), s.Padding(2, 6, 2, 0), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Dynamic(func() {
					plats := a.allPlats.Get()
					enabledCnt := len(a.enabledPlats.Get())
					for _, platItem := range plats {
						p := platItem
						ui.Row().Style(
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Gap(8),
							s.Padding(6, 10),
							s.Radius(8),
							s.Background(s.Palette.Surface),
							s.AlignSelf(s.Stretch),
						).Children(func() {
							dot := s.Of(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Hex(p.BadgeColor)), s.NoShrink(true))
							ui.Column().Style(dot).Children(func() {
								ui.Text(firstTokenLetters(p.ShortName)).Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.RGB(255, 255, 255)))
							})
							ui.Text(p.Name).Style(styleBold, s.Width(112), s.NoShrink(true))
							ui.Text(p.EntryURL).Style(styleMuted11, s.Grow(1), s.Basis(0), s.MinWidth(0), s.NoWrap(true))
							if p.Enabled {
								ui.Button("已启用").Disabled(enabledCnt <= 1).OnClick(func() {
									_ = a.st.SetPlatformEnabled(p.ID, false)
									a.reloadAllOnMain()
								})
							} else {
								ui.PrimaryButton("启用").OnClick(func() {
									_ = a.st.SetPlatformEnabled(p.ID, true)
									a.reloadAllOnMain()
									a.switchPlatform(p.ID)
								})
							}
							if !p.IsBuiltin {
								ui.Button("删").OnClick(func() {
									accIDs, err := a.st.DeleteCustomPlatform(p.ID)
									if err != nil {
										a.toast(err.Error())
										return
									}
									for _, aid := range accIDs {
										a.envMgr.CloseAccount(aid)
									}
									a.reloadAllOnMain()
									a.toast("已删除自定义平台: " + p.Name)
								})
							}
						})
					}
				})
			})
		})

		ui.Divider()
		ui.Text("新增自定义平台（任意 AI 站点网址）").Style(styleFieldLabel)
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Start), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text("平台名称").Style(styleMuted11, styleNoWrap)
				ui.TextInput(a.dlg.platName).Placeholder("例如 Kimi / Perplexity").Label("平台名称").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
			ui.Column().Style(s.Width(108), s.NoShrink(true), s.Gap(4)).Children(func() {
				ui.Text("导轨简称").Style(styleMuted11, styleNoWrap)
				ui.TextInput(a.dlg.platShort).Placeholder("如 Kimi").Label("导轨简称").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
			ui.Column().Style(s.Width(128), s.NoShrink(true), s.Gap(4)).Children(func() {
				ui.Text("标签配色").Style(styleMuted11, styleNoWrap)
				ui.Select(a.dlg.platColor, []string{"#0EA5E9", "#2563EB", "#10B981", "#8B5CF6", "#F59E0B", "#EC4899"}).Label("标签配色").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
		})
		ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("入口网址 URL").Style(styleMuted11)
			ui.TextInput(a.dlg.platURL).Placeholder("https://kimi.moonshot.cn/").Label("入口网址").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
		})

		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("关闭").OnClick(func() { a.dlg.platOpen.Set(false) })
			ui.PrimaryButton("添加自定义平台").Disabled(func() bool {
				return strings.TrimSpace(a.dlg.platName.Get()) == "" || strings.TrimSpace(a.dlg.platURL.Get()) == ""
			}).OnClick(func() {
				p, err := a.st.AddCustomPlatform(
					a.dlg.platName.Peek(),
					a.dlg.platShort.Peek(),
					a.dlg.platURL.Peek(),
					a.dlg.platColor.Peek(),
				)
				if err != nil {
					a.toast(err.Error())
					return
				}
				a.dlg.platOpen.Set(false)
				a.reloadAllOnMain()
				a.switchPlatform(p.ID)
				a.toast("已添加并切换到新平台: " + p.Name)
			})
		})
	})

	// 1. 新增账号弹窗（不设单号/批量开关，按输入行数自动新增并接码登录对应数量账号）
	ui.Dialog(a.dlg.createOpen, func(panel ui.Element) {
		panel.Style(s.Width(820), s.Gap(12))

		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("新增 [%s] 账号", a.currentPlatform().Name)
			}).Style(s.FontSize(15), s.FontWeight(s.Bold))
			ui.Spacer()
			ui.Dynamic(func() {
				specs := env.ParseAccountInputLines(a.dlg.createCookie.Get())
				cnt := len(specs)
				if cnt > 0 {
					pwCnt := 0
					for _, sp := range specs {
						if sp.Password != "" {
							pwCnt++
						}
					}
					if pwCnt > 0 {
						ui.Text(fmt.Sprintf("已识别 %d 个账号（%d 个优先密码登录）", cnt, pwCnt)).Style(styleAccent12)
					} else {
						ui.Text(fmt.Sprintf("已识别 %d 个账号", cnt)).Style(styleAccent12)
					}
				}
			})
		})

		ui.Column().Style(s.Gap(5), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("账号信息（自动识别格式：邮箱----密码----接码网址 / 邮箱----密码 / 邮箱----接码网址，几行即新增几个）").Style(styleFieldLabel)
			ui.TextArea(a.dlg.createCookie).
				Placeholder("格式1（密码优先+接码兜底）：account01@example.com----Pass#123456!----https://mail.example.com/a/account01@example.com\n格式2（仅邮箱+密码登录）：account02@example.com----Pass#123456!\n格式3（仅邮箱+接码登录）：account03@example.com----http://mail.example.com/api/controller.php?username=account03@example.com&password=xxxx").
				Label("账号信息").
				Style(s.Height(180), s.FontSize(12), s.AlignSelf(s.Stretch))
		})

		// 三等分共轴对齐表单行：同高、同基线、左右边缘严格拉齐
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(12), s.Align(s.Start), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(5)).Children(func() {
				ui.Text("所属分组").Style(styleFieldLabel, styleNoWrap)
				ui.TextInput(a.dlg.createGroup).Placeholder("默认分组").Label("所属分组").Style(s.AlignSelf(s.Stretch))
			})
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(5)).Children(func() {
				ui.Text("名称前缀（选填）").Style(styleFieldLabel, styleNoWrap)
				ui.TextInput(a.dlg.createName).Placeholder("留空默认用邮箱命名").Label("名称前缀").Style(s.AlignSelf(s.Stretch))
			})
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(5)).Children(func() {
				ui.Text("备注（选填）").Style(styleFieldLabel, styleNoWrap)
				ui.TextInput(a.dlg.createRemark).Placeholder("选填用途标记").Label("备注").Style(s.AlignSelf(s.Stretch))
			})
		})

		ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Checkbox(a.dlg.createAutoAssign, "自动从代理池分配独立静态 / 动态粘性 IP")
			ui.Show(a.dlg.createAutoAssign, func() {
				ui.Select(a.dlg.createStrategy, strategies).Label("分配策略").Style(s.AlignSelf(s.Stretch))
			})
		})

		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("取消").OnClick(func() { a.dlg.createOpen.Set(false) })
			ui.Button(func() string {
				cnt := len(env.ParseAccountInputLines(a.dlg.createCookie.Get()))
				if cnt > 0 {
					return fmt.Sprintf("只创建 (%d)", cnt)
				}
				return "只创建"
			}).Tooltip("仅创建账号与绑定代理，暂不登录；后续可单个或勾选多个批量登录").OnClick(func() {
				a.submitCreateAccounts(false)
			})
			ui.PrimaryButton(func() string {
				cnt := len(env.ParseAccountInputLines(a.dlg.createCookie.Get()))
				if cnt > 0 {
					return fmt.Sprintf("创建并自动登录 (%d)", cnt)
				}
				return "创建并自动登录"
			}).OnClick(func() {
				a.submitCreateAccounts(true)
			})
		})
	})

	// 2. 编辑账号与切换代理节点弹窗
	ui.Dialog(a.dlg.editOpen, func(panel ui.Element) {
		panel.Style(s.Width(520), s.Gap(10))
		ui.Text("编辑账号与代理绑定").Style(s.FontSize(15), s.FontWeight(s.Bold))

		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text("账号名称").Style(styleFieldLabel)
				ui.TextInput(a.dlg.editName).Label("账号名称").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
			ui.Column().Style(s.Width(160), s.NoShrink(true), s.Gap(4)).Children(func() {
				ui.Text("分组").Style(styleFieldLabel)
				ui.TextInput(a.dlg.editGroup).Label("分组").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text("登录邮箱").Style(styleFieldLabel)
				ui.TextInput(a.dlg.editEmail).Placeholder("选填自动登录邮箱").Label("登录邮箱").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
			ui.Column().Style(s.Width(188), s.NoShrink(true), s.Gap(4)).Children(func() {
				ui.Text("登录密码（优先密码登录）").Style(styleFieldLabel)
				ui.TextInput(a.dlg.editPassword).Placeholder("选填账号密码").Label("登录密码").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
		})

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("接码网址（选填，无密码或密码失败时自动接码兜底）").Style(styleFieldLabel)
			ui.TextInput(a.dlg.editMailURL).Placeholder("支持 https://.../a/邮箱 或传统接码 API 链接").Label("接码网址").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
		})

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("备注").Style(styleFieldLabel)
			ui.TextInput(a.dlg.editRemark).Label("备注").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
		})

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("绑定代理节点（保存后实时热切换右侧对话出口 IP）").Style(styleFieldLabel)
			ui.Select(a.dlg.editProxyChoice, a.dlg.editProxyOpts).Label("绑定代理").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
		})

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("专属随机硬件指纹（每个账号独立随机生成并永久固化）").Style(styleFieldLabel)
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Row().Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Padding(7, 10),
					s.Radius(7),
					s.Background(s.Palette.Surface),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
				).Children(func() {
					ui.Text(a.dlg.editFpDetail).Style(s.FontSize(12), s.SingleLine(true))
				})
				ui.Button("随机换新指纹").Style(s.NoShrink(true)).Tooltip("为当前账号重新随机生成全套显卡、CPU、分辨率与画布声卡指纹").OnClick(func() {
					fp, err := a.envMgr.RerandomizeAccountFingerprint(a.dlg.editAccID)
					if err != nil {
						a.toast("更换指纹失败: " + err.Error())
						return
					}
					a.dlg.editFpDetail.Set(fp.DetailLabel())
					a.reloadAllOnMain()
					a.toast("已重新随机生成独立硬件指纹：" + fp.HardwareSummaryLabel())
				})
			})
		})

		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("取消").OnClick(func() { a.dlg.editOpen.Set(false) })
			ui.PrimaryButton("保存").OnClick(func() {
				a.submitEditAccount()
			})
		})
	})

	// 3. 导入 / 导出 Cookie 弹窗
	ui.Dialog(a.dlg.cookieOpen, func(panel ui.Element) {
		panel.Style(s.Width(520), s.Gap(10))
		ui.Text(func() string {
			return "Cookie 管理 · " + a.dlg.cookieAccName.Get()
		}).Style(s.FontSize(15), s.FontWeight(s.Bold))

		ui.Text("粘贴 JSON / Netscape / Header Cookie 点击「注入并刷新」即可免密登录；也可导出当前已登录 Cookie。").Style(styleSubText)
		ui.TextArea(a.dlg.cookieText).Placeholder("粘贴该平台登录 Cookie…").Label("登录 Cookie").Style(s.Height(150), s.AlignSelf(s.Stretch))

		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("导出当前已登录 Cookie").OnClick(func() {
				id := a.dlg.cookieAccID
				go func() {
					exported, cnt, err := a.envMgr.ExportCookiesJSON(id)
					if err != nil {
						a.toast("导出失败: " + err.Error())
						return
					}
					a.postUI(func() {
						a.dlg.cookieText.Set(exported)
					})
					a.writeClipboard(exported)
					a.toast(fmt.Sprintf("已导出 %d 条 Cookie 并复制到剪贴板", cnt))
				}()
			})
			ui.Spacer()
			ui.Button("关闭").OnClick(func() { a.dlg.cookieOpen.Set(false) })
			ui.PrimaryButton("注入并刷新").OnClick(func() {
				a.submitInjectCookie()
			})
		})
	})

	// 4. 自动分配代理池弹窗
	ui.Dialog(a.dlg.assignOpen, func(panel ui.Element) {
		panel.Style(s.Width(460), s.Gap(12))
		ui.Text("代理池自动分配到账号环境").Style(s.FontSize(15), s.FontWeight(s.Bold))

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("分配范围").Style(styleFieldLabel)
			ui.Select(a.dlg.assignScope, []string{
				"当前平台未分配代理的账号",
				"左侧勾选的账号",
				"当前平台全部账号（重新均衡分配）",
				"所有平台全部未分配账号",
			}).Label("分配范围").Style(s.AlignSelf(s.Stretch))
		})

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("分配策略").Style(styleFieldLabel)
			ui.Select(a.dlg.assignStrategy, strategies).Label("分配策略").Style(s.AlignSelf(s.Stretch))
		})

		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("取消").OnClick(func() { a.dlg.assignOpen.Set(false) })
			ui.PrimaryButton("立即分配").OnClick(func() {
				a.submitAutoAssign()
			})
		})
	})

	// 5. 批量导入静态 / 动态 IP 弹窗
	ui.Dialog(a.dlg.importOpen, func(panel ui.Element) {
		panel.Style(s.Width(540), s.Gap(10))
		ui.Text("导入静态 IP / 动态住宅 IP 到代理池").Style(s.FontSize(15), s.FontWeight(s.Bold))

		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(4)).Children(func() {
				ui.Text("IP 类型归类").Style(styleFieldLabel)
				ui.Select(a.dlg.importKind, []string{
					"自动识别（含 {session} 归为动态，其余归为静态）",
					"全部作为静态 IP（一对一独享优先）",
					"全部作为动态 IP（多账号独立粘性/旋转网关）",
				}).Label("IP 类型").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
			ui.Column().Style(s.Width(120), s.NoShrink(true), s.Gap(4)).Children(func() {
				ui.Text("缺省协议").Style(styleFieldLabel)
				ui.Select(a.dlg.importProto, []string{"socks5", "http", "https"}).Label("缺省协议").Style(s.AlignSelf(s.Stretch), s.MinWidth(0))
			})
		})

		ui.Column().Style(styleFieldCol).Children(func() {
			ui.Text("代理列表（每行一条：socks5://账号:密码@IP:端口 或 IP:端口:账号:密码 #备注）").Style(styleFieldLabel)
			ui.TextArea(a.dlg.importText).
				Placeholder("示例 1（静态 IP）：198.51.100.12:1080:user1:pass1 #美国静态01\n示例 2（动态粘性）：socks5://user-sess-{session}:pass@gate.proxylane.io:1080 #美国动态住宅").
				Label("代理列表").Style(s.Height(150), s.AlignSelf(s.Stretch))
		})

		ui.Checkbox(a.dlg.importAutoProbe, "导入后自动并发测速并检测真实出口 IP")

		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("取消").OnClick(func() { a.dlg.importOpen.Set(false) })
			ui.PrimaryButton("确认导入").OnClick(func() {
				a.submitImportProxies()
			})
		})
	})

	// 6. 批量设分组弹窗
	ui.Dialog(a.dlg.groupOpen, func(panel ui.Element) {
		panel.Style(s.Width(360), s.Gap(10))
		ui.Text("批量设置账号分组").Style(s.FontSize(15), s.FontWeight(s.Bold))
		ui.TextInput(a.dlg.groupDraft).Placeholder("输入分组名称").Label("分组名称")
		ui.Row().Style(styleDialogFoot).Children(func() {
			ui.Button("取消").OnClick(func() { a.dlg.groupOpen.Set(false) })
			ui.PrimaryButton("确定").OnClick(func() {
				var ids []int64
				if a.dlg.groupFromMgr {
					ids = a.selectedManagerAccountIDs()
				} else {
					ids = a.selectedAccountIDs()
				}
				if err := a.st.BatchUpdateGroup(ids, a.dlg.groupDraft.Peek()); err != nil {
					a.toast("更新分组失败: " + err.Error())
					return
				}
				a.dlg.groupOpen.Set(false)
				a.reloadAllOnMain()
				a.toast(fmt.Sprintf("已将 %d 个账号移至分组 [%s]", len(ids), a.dlg.groupDraft.Peek()))
			})
		})
	})

	// 7. 删除账号确认弹窗
	ui.AlertDialog(
		a.dlg.delOpen,
		"确认删除选中的账号？",
		"删除后将关闭该账号的独立对话环境并彻底清除其隔离数据。",
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{
			Label: "确认删除",
			OnClick: func() {
				ids := append([]int64(nil), a.dlg.delTarget...)
				go func() {
					for _, id := range ids {
						_ = a.envMgr.ClearAccountSiteData(id)
						a.envMgr.CloseAccount(id)
					}
					uids, err := a.st.DeleteAccounts(ids)
					for _, uid := range uids {
						a.envMgr.DestroyAccountBridge(uid)
					}
					if err != nil {
						a.toast("删除失败: " + err.Error())
						return
					}
					a.postUI(func() {
						a.probeMu.Lock()
						for _, id := range ids {
							delete(a.accCache, id)
						}
						a.probeMu.Unlock()
						for _, id := range ids {
							a.accChosen.Delete(id)
							a.mgrChosen.Delete(id)
							for pid, remID := range a.lastAccByPlat {
								if remID == id {
									delete(a.lastAccByPlat, pid)
								}
							}
						}
						a.reloadAllOnMain()
					})
					a.toast(fmt.Sprintf("已删除 %d 个账号及独立环境", len(ids)))
				}()
			},
		},
	)
}

func (a *AppUI) submitCreateAccounts(autoLogin bool) {
	plat := a.currentPlatformPeek()
	customPrefix := strings.TrimSpace(a.dlg.createName.Peek())
	grp := strings.TrimSpace(a.dlg.createGroup.Peek())
	rem := strings.TrimSpace(a.dlg.createRemark.Peek())
	rawInput := strings.TrimSpace(a.dlg.createCookie.Peek())

	specs := env.ParseAccountInputLines(rawInput)
	if len(specs) == 0 {
		a.toast("请输入账号信息（每行一个账号，输入几行即新增几个）")
		return
	}

	var createdIDs []int64
	var autoLoginIDs []int64
	pwCount := 0

	for i, sp := range specs {
		name := ""
		if customPrefix != "" {
			if len(specs) == 1 {
				name = customPrefix
			} else {
				name = fmt.Sprintf("%s-%02d", customPrefix, i+1)
			}
		} else if sp.Email != "" {
			name = sp.Email
		} else if sp.CustomName != "" {
			name = sp.CustomName
		} else {
			name = fmt.Sprintf("%s-%02d", plat.ShortName, plat.AccountCount+i+1)
		}
		acc, err := a.st.CreateAccountWithCredentials(
			plat.ID, name, grp, rem,
			sp.Email, sp.Password, sp.MailAPIURL, sp.CookieRaw,
			store.ProxyModeDirect, 0,
		)
		if err != nil {
			a.toast(err.Error())
			continue
		}
		createdIDs = append(createdIDs, acc.ID)
		if sp.Password != "" {
			pwCount++
		}
		if sp.Email != "" && sp.CookieRaw == "" {
			autoLoginIDs = append(autoLoginIDs, acc.ID)
		}
	}

	if len(createdIDs) == 0 {
		return
	}

	a.dlg.createOpen.Set(false)
	assignedMsg := ""
	autoProbe := a.st.GetGlobalSettings().AutoProbeOnBind
	// 先绑定代理池 IP 再启动隔离浏览器自动接码登录，确保登录全程走各自独立代理出口
	var needProbeIDs []int64
	if a.dlg.createAutoAssign.Peek() {
		if n, err := proxy.AutoAssignProxies(a.st, createdIDs, a.dlg.createStrategy.Peek()); err == nil && n > 0 {
			assignedMsg = fmt.Sprintf("，已分配 %d 个独立代理 IP", n)
			if autoProbe {
				for _, cid := range createdIDs {
					if acc, err := a.st.GetAccount(cid); err == nil && acc.ExitIP == "" {
						needProbeIDs = append(needProbeIDs, cid)
					}
				}
			}
		}
	}

	firstID := createdIDs[0]
	if !autoLogin {
		if a.activeAccID.Peek() == 0 {
			a.activeAccID.Set(firstID)
			a.lastAccByPlat[plat.ID] = firstID
		}
		a.reloadAllOnMain()
		for _, cid := range needProbeIDs {
			if acc, err := a.st.GetAccount(cid); err == nil {
				a.probeSingleAccount(*acc)
			}
		}
		a.toast(fmt.Sprintf("已只创建 %d 个待登录账号%s（可单个点击登录或多选批量登录）", len(createdIDs), assignedMsg))
		return
	}

	a.activeTab.Set(0)
	a.activeAccID.Set(firstID)
	a.lastAccByPlat[plat.ID] = firstID
	a.envMgr.PinPlatformActiveAccount(plat.ID, firstID)
	a.envMgr.EnsureWebView(firstID)
	if len(needProbeIDs) > 0 {
		// 自动登录期间错峰延后未知出口 IP 的辅助测速，避免与首屏登录请求争抢跨洋代理带宽
		go func(ids []int64) {
			time.Sleep(10 * time.Second)
			for _, cid := range ids {
				if acc, err := a.st.GetAccount(cid); err == nil && acc.ExitIP == "" {
					a.probeSingleAccount(*acc)
				}
			}
		}(needProbeIDs)
	}
	if len(autoLoginIDs) > 0 {
		a.envMgr.StartAutoLogin(autoLoginIDs, firstID)
		a.reloadAllOnMain()
		if pwCount > 0 {
			a.toast(fmt.Sprintf("已创建 %d 个账号%s，正在优先密码登录（失败自动接码兜底）…", len(createdIDs), assignedMsg))
		} else {
			a.toast(fmt.Sprintf("已创建 %d 个账号%s，正在自动填邮并接码登录…", len(createdIDs), assignedMsg))
		}
		return
	}
	a.reloadAllOnMain()
	a.toast(fmt.Sprintf("已在 [%s] 下新增 %d 个账号%s", plat.ShortName, len(createdIDs), assignedMsg))
}

func (a *AppUI) submitEditAccount() {
	choice := a.dlg.editProxyChoice.Peek()
	var proxyID int64
	mode := store.ProxyModeDirect
	if p, ok := a.dlg.editProxyMap[choice]; ok {
		proxyID = p.ID
		if p.Kind == store.ProxyKindDynamic {
			mode = store.ProxyModeDynamic
		} else {
			mode = store.ProxyModeStatic
		}
	}
	prevAcc, _ := a.st.GetAccount(a.dlg.editAccID)
	proxyChanged := prevAcc != nil && prevAcc.ProxyID != proxyID

	err := a.st.UpdateAccountWithCredentials(
		a.dlg.editAccID,
		a.dlg.editName.Peek(),
		a.dlg.editGroup.Peek(),
		a.dlg.editRemark.Peek(),
		a.dlg.editEmail.Peek(),
		a.dlg.editPassword.Peek(),
		a.dlg.editMailURL.Peek(),
		a.dlg.editOrigCookie,
		false,
		mode,
		proxyID,
	)
	if err != nil {
		a.toast("保存失败: " + err.Error())
		return
	}
	a.envMgr.RefreshProxyBridge(a.dlg.editAccID, proxyChanged)
	a.dlg.editOpen.Set(false)
	a.reloadAllOnMain()
	if proxyChanged && proxyID > 0 && a.st.GetGlobalSettings().AutoProbeOnBind {
		if updated, err := a.st.GetAccount(a.dlg.editAccID); err == nil && updated != nil && updated.ExitIP == "" {
			a.probeSingleAccount(*updated)
		}
	}
	a.toast("账号配置已保存")
}

func (a *AppUI) submitInjectCookie() {
	id := a.dlg.cookieAccID
	raw := strings.TrimSpace(a.dlg.cookieText.Peek())
	acc, err := a.st.GetAccount(id)
	if err != nil {
		a.toast(err.Error())
		return
	}
	if err := a.st.UpdateAccount(acc.ID, acc.Name, acc.GroupName, acc.Remark, raw, true, acc.ProxyMode, acc.ProxyID); err != nil {
		a.toast("保存 Cookie 失败: " + err.Error())
		return
	}
	a.dlg.cookieOpen.Set(false)
	if raw == "" {
		a.reloadAllOnMain()
		a.toast("已清空预设 Cookie")
		return
	}
	go func() {
		n, err := a.envMgr.InjectCookiesNow(id, raw)
		if err != nil {
			a.toast("注入失败: " + err.Error())
			return
		}
		a.PostReloadAll()
		a.toast(fmt.Sprintf("已注入 %d 条 Cookie 并刷新右侧对话界面", n))
	}()
}

func (a *AppUI) submitAutoAssign() {
	scope := a.dlg.assignScope.Peek()
	var targetIDs []int64

	switch scope {
	case "左侧勾选的账号":
		targetIDs = a.selectedAccountIDs()
		if len(targetIDs) == 0 {
			a.toast("请先在左侧开启「多选」并勾选账号")
			return
		}
	case "当前平台全部账号（重新均衡分配）":
		for _, r := range a.accountRows.Peek() {
			targetIDs = append(targetIDs, r.Env.ID)
		}
	case "所有平台全部未分配账号":
		allAccs, _ := a.st.ListAccounts(store.AccountFilter{Limit: 10000})
		for _, acc := range allAccs {
			if acc.ProxyID == 0 || acc.ProxyMode == store.ProxyModeDirect {
				targetIDs = append(targetIDs, acc.ID)
			}
		}
	default:
		for _, r := range a.accountRows.Peek() {
			if r.Env.ProxyID == 0 || r.Env.ProxyMode == store.ProxyModeDirect {
				targetIDs = append(targetIDs, r.Env.ID)
			}
		}
	}

	if len(targetIDs) == 0 {
		a.dlg.assignOpen.Set(false)
		a.toast("目标范围内没有待分配的账号")
		return
	}

	n, err := proxy.AutoAssignProxies(a.st, targetIDs, a.dlg.assignStrategy.Peek())
	if err != nil {
		a.toast(err.Error())
		return
	}
	for _, id := range targetIDs {
		a.envMgr.RefreshProxyBridge(id, id == a.activeAccID.Peek())
	}
	a.dlg.assignOpen.Set(false)
	a.reloadAllOnMain()
	a.toast(fmt.Sprintf("已自动为 %d 个账号分配独立代理 IP", n))

	if a.st.GetGlobalSettings().AutoProbeOnBind {
		for _, id := range targetIDs {
			if acc, err := a.st.GetAccount(id); err == nil {
				a.probeSingleAccount(*acc)
			}
		}
	}
}

func (a *AppUI) submitImportProxies() {
	raw := strings.TrimSpace(a.dlg.importText.Peek())
	if raw == "" {
		a.toast("请粘贴至少一条代理地址")
		return
	}
	forceKind := ""
	switch a.dlg.importKind.Peek() {
	case "全部作为静态 IP（一对一独享优先）":
		forceKind = store.ProxyKindStatic
	case "全部作为动态 IP（多账号独立粘性/旋转网关）":
		forceKind = store.ProxyKindDynamic
	}
	items, errs := proxy.ParseProxyLines(raw, forceKind, a.dlg.importProto.Peek())
	if len(items) == 0 {
		msg := "未解析到有效代理"
		if len(errs) > 0 {
			msg += "：" + errs[0]
		}
		a.toast(msg)
		return
	}
	n, err := a.st.BatchInsertProxies(items)
	if err != nil {
		a.toast("写入代理池失败: " + err.Error())
		return
	}
	autoProbe := a.dlg.importAutoProbe.Peek()
	a.dlg.importOpen.Set(false)
	a.reloadAllOnMain()

	errNote := ""
	if len(errs) > 0 {
		errNote = "（跳过异常行 " + strconv.Itoa(len(errs)) + " 条）"
	}
	a.toast(fmt.Sprintf("成功导入 %d 条代理到代理池%s", n, errNote))
	if autoProbe {
		a.batchTestProxies()
	}
}
