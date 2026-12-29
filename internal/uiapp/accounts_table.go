package uiapp

import (
	"fmt"
	"time"

	"fymuse/internal/store"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var styleTableOpBtn = s.Of(
	s.Padding(3, 9),
	s.FontSize(12),
	s.TextColor(s.Palette.Text),
)

// renderAccountsManagerStage 顶栏「账号管理」标签视图：单行等高共轴表格，支持「使用中 / 已归档」分类、额度监控与恢复会话
func (a *AppUI) renderAccountsManagerStage() {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(styleToolbar).Children(func() {
			// 左侧：「使用中 (N) | 已归档 (M)」分段分类切换器
			ui.Dynamic(func() {
				counts := a.mgrCatCounts.Get()
				curMode := a.mgrArchiveMode.Get()
				ui.Row().Style(
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Gap(4),
					s.Padding(3),
					s.Radius(8),
					s.Background(s.Palette.Surface),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.NoShrink(true),
				).Children(func() {
					renderArchiveSegBtn(
						fmt.Sprintf("使用中 (%d)", counts.ActiveCount),
						curMode != store.ArchiveFilterArchived,
						func() {
							if a.mgrArchiveMode.Peek() == store.ArchiveFilterActive {
								return
							}
							a.mgrChosen.Clear()
							a.mgrArchiveMode.Set(store.ArchiveFilterActive)
							a.reloadManagerAccounts()
						},
					)
					renderArchiveSegBtn(
						fmt.Sprintf("已归档 (%d)", counts.ArchivedCount),
						curMode == store.ArchiveFilterArchived,
						func() {
							if a.mgrArchiveMode.Peek() == store.ArchiveFilterArchived {
								return
							}
							a.mgrChosen.Clear()
							a.mgrArchiveMode.Set(store.ArchiveFilterArchived)
							a.reloadManagerAccounts()
						},
					)
				})
			})

			ui.Select(a.mgrPlatFilter, a.mgrPlatOptions).Label("平台筛选").Style(s.Width(128))
			ui.Dynamic(func() {
				if len(a.groupOptions.Get()) <= 2 {
					return
				}
				ui.Select(a.accGroup, a.groupOptions).Label("分组筛选").Style(s.Width(114))
			})
			ui.SearchField(a.accQuery).Placeholder("搜索账号、邮箱或出口 IP…").Label("搜索账号").Style(s.Width(210))

			ui.Spacer()

			// 右侧操作区：勾选行时切换为「批量动作组」，未勾选时显示「全局动作组」，互斥不挤占不叠加
			ui.Dynamic(func() {
				selCnt := a.mgrChosen.Len()
				isArchivedView := a.mgrArchiveMode.Get() == store.ArchiveFilterArchived
				counts := a.mgrCatCounts.Get()

				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					if selCnt > 0 {
						if isArchivedView {
							ui.PrimaryButton(fmt.Sprintf("批量恢复 (%d)", selCnt)).Style(styleCompactBtn).OnClick(func() {
								a.restoreArchivedAccounts(a.selectedManagerAccountIDs(), false)
							})
							ui.Button(fmt.Sprintf("删除 (%d)", selCnt)).Style(styleCompactBtn).OnClick(func() {
								a.confirmDeleteAccounts(a.selectedManagerAccountIDs())
							})
						} else {
							ui.Button("批量测额").Style(styleCompactBtn).OnClick(func() {
								a.batchRefreshManagerQuota(true)
							})
							ui.Button(fmt.Sprintf("归档 (%d)", selCnt)).Style(styleCompactBtn).OnClick(func() {
								a.archiveAccounts(a.selectedManagerAccountIDs())
							})
							ui.Button("自动登录").Style(styleCompactBtn).OnClick(func() {
								ids := a.selectedManagerAccountIDs()
								if len(ids) > 0 {
									a.envMgr.StartAutoLogin(ids, ids[0])
									a.toast(fmt.Sprintf("已加入 %d 个账号到自动接码登录队列", len(ids)))
								}
							})
							ui.Button("设分组").Style(styleCompactBtn).OnClick(func() {
								a.openManagerBatchGroupDialog()
							})
							ui.Button(fmt.Sprintf("删除 (%d)", selCnt)).Style(styleCompactBtn).OnClick(func() {
								a.confirmDeleteAccounts(a.selectedManagerAccountIDs())
							})
						}
						ui.Button("取消选择").Style(styleCompactBtn).OnClick(func() {
							a.mgrChosen.Clear()
						})
						return
					}

					if isArchivedView {
						if counts.ArchivedCount > 0 {
							ui.PrimaryButton("全部恢复显示").Style(styleCompactBtn).OnClick(func() {
								var allIDs []int64
								for _, r := range a.mgrAccountRows.Peek() {
									allIDs = append(allIDs, r.Env.ID)
								}
								a.restoreArchivedAccounts(allIDs, false)
							})
						}
					} else {
						if counts.DepletedCount > 0 {
							ui.Button(fmt.Sprintf("归档已用尽 (%d)", counts.DepletedCount)).Style(styleCompactBtn).
								Tooltip("一键将所有额度已用尽的账号移入已归档").
								OnClick(func() {
									a.archiveDepletedAccounts(a.currentManagerFilterPlatformID())
								})
						}
						ui.Button("").Style(styleCompactBtn).Label("刷新额度").Tooltip("并发刷新所有已登录账号的最新使用额度").OnClick(func() {
							a.batchRefreshManagerQuota(false)
						}).Children(func() {
							ui.Icon(IconRefresh).Style(styleIcon14)
							ui.Text("刷新额度").Style(styleNoWrap)
						})
						ui.Button("").Style(styleCompactBtn).Label("检测出口 IP").OnClick(func() {
							a.batchProbeManagerSelected()
						}).Children(func() {
							ui.Icon(IconGlobe).Style(styleIcon14)
							ui.Text("测出口 IP").Style(styleNoWrap)
						})
						ui.PrimaryButton("").Style(styleCompactBtn).Label("新增账号").OnClick(func() {
							a.openCreateAccountDialog()
						}).Children(func() {
							ui.Icon(IconPlus).Style(styleIcon14)
							ui.Text("新增账号").Style(styleNoWrap)
						})
					}
				})
			})
		})

		ui.Column().Style(styleMainStage).Children(func() {
			ui.Dynamic(func() {
				tk := themeTokens(a.darkTheme.Get())
				isArchivedView := a.mgrArchiveMode.Get() == store.ArchiveFilterArchived
				warnShared := a.st.GetGlobalSettings().SharedIPWarning

				opsWidth := float32(280)
				statusColTitle := "状态"
				if isArchivedView {
					opsWidth = 226
					statusColTitle = "归档日期"
				}

				cols := []ui.TableColumn{
					{ID: "plat", Title: "平台", Width: 68},
					{ID: "auth", Title: statusColTitle, Width: 86},
					{ID: "name", Title: "账号 / 登录邮箱", Width: 0, MinWidth: 195},
					{ID: "quota", Title: "使用额度 & 重置", Width: 215},
					{ID: "group", Title: "分组", Width: 86},
					{ID: "ip", Title: "代理节点 & 出口 IP", Width: 0, MinWidth: 210},
					{ID: "ops", Title: "操作", Width: opsWidth, Fixed: true},
				}

				tb := ui.Table(
					a.mgrAccountRows,
					func(r AccountRow) int64 { return r.Env.ID },
					cols,
					func(r AccountRow, col int) {
						acc := r.Env
						isAuthed := acc.AuthState == store.AuthAuthenticated
						switch col {
						case 0:
							pName := acc.PlatformID
							for _, p := range a.allPlats.Peek() {
								if p.ID == acc.PlatformID {
									pName = p.ShortName
									break
								}
							}
							ui.Text(pName).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.NoWrap(true))
						case 1:
							if acc.Archived {
								archHint := "已归档"
								if acc.ArchivedAt > 0 {
									archHint = time.Unix(acc.ArchivedAt, 0).Format("01-02") + " 归档"
								}
								renderSoftPill(archHint, "", tk.ChipBg, tk.ChipTxt)
							} else if r.LoginProg.Active {
								renderSoftPill("登录中", r.LoginProg.Text, tk.PrimarySoftBg, tk.Primary)
							} else if isAuthed {
								renderSoftPill("已登录", "", tk.SuccessBg, tk.SuccessTxt)
							} else if r.LoginProg.IsErr {
								renderSoftPill("需处理", r.LoginProg.Text, tk.DangerBg, tk.DangerTxt)
							} else {
								renderSoftPill("待登录", "", tk.ChipBg, tk.ChipTxt)
							}
						case 2:
							ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.AlignSelf(s.Stretch)).Children(func() {
								ui.Text(acc.Name).Tooltip(acc.Name).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.SingleLine(true))
								if r.LoginProg.Text != "" {
									ui.Text(r.LoginProg.Text).Style(s.FontSize(12), s.TextColor(tk.Primary), s.SingleLine(true))
								} else if acc.Remark != "" {
									ui.Text("· " + acc.Remark).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
								}
							})
						case 3:
							renderTableQuotaCell(r, tk)
						case 4:
							ui.Text(acc.GroupName).Style(s.FontSize(12), s.TextColor(tk.SubText), s.SingleLine(true))
						case 5:
							ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.AlignSelf(s.Stretch)).Children(func() {
								switch acc.ProxyMode {
								case store.ProxyModeStatic:
									renderSoftPill("静态", "", tk.PrimarySoftBg, tk.Primary)
								case store.ProxyModeDynamic:
									renderSoftPill("动态", "", tk.SuccessBg, tk.SuccessTxt)
								default:
									renderSoftPill("直连", "", tk.ChipBg, tk.ChipTxt)
								}
								ipTxt := formatTableCleanIP(acc, r.Probing)
								ui.Text(ipTxt).Tooltip(formatFullProxyTooltip(r)).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.Grow(1), s.Basis(0), s.MinWidth(0), s.SingleLine(true))
								if !acc.Archived && warnShared && acc.ProxyMode == store.ProxyModeStatic && acc.SamePlatformIPs >= 2 {
									renderSoftPill(fmt.Sprintf("共用×%d", acc.SamePlatformIPs), "多个同平台账号共用了该静态 IP", tk.DangerBg, tk.DangerTxt)
								}
							})
						case 6:
							target := acc
							ui.Row().Style(s.Direction(s.Horizontal), s.Gap(5), s.Align(s.Center)).Children(func() {
								if target.Archived {
									ui.PrimaryButton("恢复显示").Style(styleTableOpBtn).
										Tooltip("恢复到使用中列表").
										OnClick(func() {
											a.restoreArchivedAccounts([]int64{target.ID}, false)
										})
									ui.Button("恢复对话").Style(styleTableOpBtn).
										Tooltip("恢复并打开原对话窗口").
										OnClick(func() {
											a.restoreArchivedAccounts([]int64{target.ID}, true)
										})
									ui.Button("删").Style(styleTableOpBtn).OnClick(func() {
										a.confirmDeleteAccounts([]int64{target.ID})
									})
								} else {
									ui.PrimaryButton("对话").Style(styleTableOpBtn).OnClick(func() {
										a.jumpToAccountChat(target)
									})
									ui.Button("测额").Style(styleTableOpBtn).
										Disabled(!isAuthed || r.QuotaRefreshing).
										Tooltip("刷新实时使用额度").
										OnClick(func() {
											a.refreshSingleAccountQuota(target.ID, true)
										})
									ui.Button("归档").Style(styleTableOpBtn).
										Tooltip("移入已归档列表，保留登录会话").
										OnClick(func() {
											a.archiveAccounts([]int64{target.ID})
										})
									ui.Button("删").Style(styleTableOpBtn).OnClick(func() {
										a.confirmDeleteAccounts([]int64{target.ID})
									})
									ui.MenuButton("更多", func(m *ui.Menu) {
										m.Item("检测出口 IP").OnClick(func() { a.probeSingleAccount(target) })
										m.Item("更换代理 IP").OnClick(func() { a.rotateOrRebindIP(target) })
										if target.LoginEmail != "" {
											m.Item("自动接码登录").OnClick(func() {
												a.envMgr.StartAutoLogin([]int64{target.ID}, target.ID)
											})
										}
										m.Item("Cookie 管理").OnClick(func() { a.openCookieDialog(target) })
										m.Item("编辑账号").OnClick(func() { a.openEditAccountDialog(target) })
									}).Style(styleTableOpBtn)
								}
							})
						}
					},
				).RowHeight(42).Select(a.mgrSelected).SelectMany(a.mgrChosen).
					RowLabel(func(r AccountRow) string { return r.Env.Name }).
					OnActivate(func(r AccountRow) {
						if r.Env.Archived {
							a.restoreArchivedAccounts([]int64{r.Env.ID}, true)
							return
						}
						a.jumpToAccountChat(r.Env)
					}).Label("账号管理总表").Style(styleTableCard)
				tb.Rows.SelectionColor(tk.CardActiveBg)
			})

			ui.Row().Style(styleFooterBar).Children(func() {
				ui.Text(func() string {
					if a.mgrArchiveMode.Get() == store.ArchiveFilterArchived {
						return "已归档账号已关闭后台视图释放内存，本地浏览器登录态完整保留；点击「恢复显示」或双击行即可恢复原会话"
					}
					return "双击任意账号行即可进入独立会话；额度用尽账号可点「归档」移入归档分类（随时可恢复）或点「删」彻底清除"
				}).Style(styleSubText)
				ui.Spacer()
				ui.Text(func() string {
					if a.mgrChosen.Len() > 0 {
						return fmt.Sprintf("已选中 %d 个账号", a.mgrChosen.Len())
					}
					return fmt.Sprintf("当前分类共 %d 个账号", len(a.mgrAccountRows.Get()))
				}).Style(styleSubText)
			})
		})
	})
}

func formatTableCleanIP(acc store.AccountEnv, probing bool) string {
	if probing {
		return "正在检测…"
	}
	if acc.ExitIP != "" {
		if acc.ExitRegion != "" {
			return fmt.Sprintf("%s · %s · %dms", acc.ExitIP, acc.ExitRegion, acc.LatencyMs)
		}
		return fmt.Sprintf("%s · %dms", acc.ExitIP, acc.LatencyMs)
	}
	if acc.ProxyID > 0 && acc.ProxyHost != "" {
		if acc.ProxyRemark != "" {
			return acc.ProxyRemark
		}
		return fmt.Sprintf("%s:%d", acc.ProxyHost, acc.ProxyPort)
	}
	return "未分配代理"
}

func renderArchiveSegBtn(label string, active bool, onClick func()) {
	base := s.Of(
		s.Padding(4, 11),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	)
	st := s.Of(
		base,
		s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)
	if active {
		st = s.Of(
			base,
			s.Background(s.Palette.Accent),
			s.TextColor(s.Palette.AccentText),
		)
	}
	ui.Row().Style(st).Label(label).OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.NoWrap(true))
	})
}

func (a *AppUI) currentManagerFilterPlatformID() string {
	if sel := a.mgrPlatFilter.Peek(); sel != "" && sel != "全部平台" {
		return a.mgrPlatMap[sel]
	}
	return ""
}

func (a *AppUI) jumpToAccountChat(acc store.AccountEnv) {
	if acc.Archived {
		_, _ = a.st.SetAccountsArchived([]int64{acc.ID}, false)
	}
	_ = a.st.SetPlatformEnabled(acc.PlatformID, true)
	a.selectedPlatID.Set(acc.PlatformID)
	a.lastAccByPlat[acc.PlatformID] = acc.ID
	a.activeAccID.Set(acc.ID)
	a.activeTab.Set(TabWorkspace)
	a.reloadAllOnMain()
	a.envMgr.EnsureWebView(acc.ID)
}

func (a *AppUI) selectedManagerAccountIDs() []int64 {
	var ids []int64
	for _, r := range a.mgrAccountRows.Peek() {
		if a.mgrChosen.PeekHas(r.Env.ID) {
			ids = append(ids, r.Env.ID)
		}
	}
	return ids
}

func (a *AppUI) batchRefreshManagerQuota(onlySelected bool) {
	selIDs := a.selectedManagerAccountIDs()
	selSet := make(map[int64]bool, len(selIDs))
	for _, id := range selIDs {
		selSet[id] = true
	}
	var ids []int64
	for _, r := range a.mgrAccountRows.Peek() {
		if onlySelected && len(selSet) > 0 && !selSet[r.Env.ID] {
			continue
		}
		if r.Env.AuthState == store.AuthAuthenticated {
			ids = append(ids, r.Env.ID)
		}
	}
	a.batchRefreshQuotaForRows(ids)
}

func (a *AppUI) batchProbeManagerSelected() {
	ids := a.selectedManagerAccountIDs()
	targetSet := make(map[int64]bool, len(ids))
	for _, id := range ids {
		targetSet[id] = true
	}
	var targets []store.AccountEnv
	for _, r := range a.mgrAccountRows.Peek() {
		if len(targetSet) == 0 || targetSet[r.Env.ID] {
			targets = append(targets, r.Env)
		}
	}
	if len(targets) == 0 {
		a.toast("暂无可检测的账号")
		return
	}
	for _, acc := range targets {
		a.probeSingleAccount(acc)
	}
}

func (a *AppUI) openManagerBatchGroupDialog() {
	a.dlg.groupDraft.Set(store.DefaultGroup)
	a.dlg.groupFromMgr = true
	a.dlg.groupOpen.Set(true)
}
