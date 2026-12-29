package uiapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"fymuse/internal/store"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	styleCompactBtn = s.Of(
		s.Padding(3, 8),
		s.FontSize(12),
	)
)

func cleanResetTimeValue(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || v == "即将重置" {
		return v
	}
	v = strings.TrimSpace(strings.TrimSuffix(v, "重置"))
	return v
}

func formatQuotaTooltipLines(acc store.AccountEnv) []string {
	var status string
	switch {
	case acc.IsQuotaDepleted():
		status = "已用尽 (100%)"
	case acc.QuotaState == store.QuotaStateUnlimited:
		status = "无限额度"
	case acc.QuotaUsedPct >= 0:
		status = fmt.Sprintf("已用 %d%%", acc.QuotaUsedPct)
	case acc.QuotaSummary != "":
		status = acc.QuotaSummary
	}

	var lines []string
	plan := strings.TrimSpace(acc.QuotaPlan)
	switch {
	case plan != "" && status != "":
		lines = append(lines, "额度："+plan+" · "+status)
	case status != "":
		lines = append(lines, "额度："+status)
	case plan != "":
		lines = append(lines, "套餐："+plan)
	}

	if extra := store.LocalizeExtraQuotaText(acc.QuotaExtraText); extra != "" {
		lines = append(lines, "加赠："+extra)
	}
	if rst := cleanResetTimeValue(acc.QuotaResetText); rst != "" {
		lines = append(lines, "重置："+rst)
	}
	return lines
}

func formatQuotaTooltip(acc store.AccountEnv) string {
	lines := formatQuotaTooltipLines(acc)
	if len(lines) == 0 {
		return "点击刷新获取最新使用额度"
	}
	return strings.Join(lines, "\n")
}

func renderSoftPill(text, tooltip string, bg, fg s.Color) {
	el := ui.Row().Style(
		s.Padding(1.5, 7),
		s.Radius(99),
		s.Background(bg),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
	)
	if tooltip != "" {
		el = el.Tooltip(tooltip)
	}
	el.Children(func() {
		ui.Text(text).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.NoWrap(true))
	})
}

func quotaPillColors(acc store.AccountEnv, tk visualTokens) (bg, fg, bar s.Color) {
	switch {
	case acc.IsQuotaDepleted():
		return tk.DangerBg, tk.DangerTxt, s.Hex("#EF4444")
	case acc.QuotaState == store.QuotaStateLow || acc.QuotaUsedPct >= 80:
		return tk.WarnBg, tk.WarnTxt, s.Hex("#F59E0B")
	case acc.QuotaState == store.QuotaStateUnlimited:
		return tk.PrimarySoftBg, tk.Primary, tk.Primary
	default:
		return tk.SuccessBg, tk.SuccessTxt, s.Hex("#10B981")
	}
}

// renderSidebarStatusOrQuota 渲染左侧卡片右上角柔和圆角状态/额度胶囊
func renderSidebarStatusOrQuota(r AccountRow, tk visualTokens) {
	acc := r.Env
	isAuthed := acc.AuthState == store.AuthAuthenticated
	if r.LoginProg.Active {
		renderSoftPill("登录中", r.LoginProg.Text, tk.PrimarySoftBg, tk.Primary)
		return
	}
	if !isAuthed {
		if r.LoginProg.IsErr {
			renderSoftPill("需处理", r.LoginProg.Text, tk.DangerBg, tk.DangerTxt)
		} else {
			renderSoftPill("待登录", "点击进入或点底部一键自动登录", tk.ChipBg, tk.ChipTxt)
		}
		return
	}
	if r.QuotaRefreshing {
		renderSoftPill("测额中", "正在读取实时额度…", tk.PrimarySoftBg, tk.Primary)
		return
	}
	tip := formatQuotaTooltip(acc)
	bg, fg, _ := quotaPillColors(acc, tk)
	switch {
	case acc.IsQuotaDepleted():
		renderSoftPill("已用尽", tip, bg, fg)
	case acc.QuotaState == store.QuotaStateUnlimited:
		renderSoftPill("无限额", tip, bg, fg)
	case acc.QuotaUsedPct >= 0:
		renderSoftPill(fmt.Sprintf("已用 %d%%", acc.QuotaUsedPct), tip, bg, fg)
	case acc.QuotaSummary != "":
		renderSoftPill(acc.QuotaSummary, tip, bg, fg)
	default:
		renderSoftPill("已登录", tip, bg, fg)
	}
}

// renderFixedQuotaBar 渲染表格定宽使用率进度条
func renderFixedQuotaBar(acc store.AccountEnv, widthPx, heightPx float32, tk visualTokens) {
	pct := acc.QuotaUsedPct
	if acc.IsQuotaDepleted() {
		pct = 100
	}
	if pct < 0 {
		return
	}
	if pct > 100 {
		pct = 100
	}
	fillW := widthPx * float32(pct) / 100.0
	if pct == 0 {
		fillW = 3
	} else if fillW < 4 {
		fillW = 4
	}
	_, _, barColor := quotaPillColors(acc, tk)
	rad := heightPx / 2
	ui.Row().Style(
		s.Width(widthPx),
		s.Height(heightPx),
		s.Radius(rad),
		s.Background(tk.TrackBg),
		s.Overflow(s.Clip),
		s.NoShrink(true),
	).Children(func() {
		ui.Box().Style(
			s.Width(fillW),
			s.Height(heightPx),
			s.Radius(rad),
			s.Background(barColor),
			s.NoShrink(true),
		)
	})
}

// renderCardSecondRow 渲染左侧卡片第二行：定宽进度条 + 已用比例 + 地区短标（右侧腾出干净空间给归档/删除快捷按钮）
func renderCardSecondRow(r AccountRow, warnShared bool, tk visualTokens) {
	acc := r.Env
	isAuthed := acc.AuthState == store.AuthAuthenticated

	if r.LoginProg.Text != "" {
		col := tk.Primary
		if r.LoginProg.IsErr {
			col = tk.DangerTxt
		}
		ui.Text(r.LoginProg.Text).Tooltip(r.LoginProg.Text).Style(
			s.FontSize(11),
			s.FontWeight(s.Semibold),
			s.TextColor(col),
			s.SingleLine(true),
		)
		return
	}

	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
		if !isAuthed {
			ui.Text("待登录").Style(s.FontSize(11), s.TextColor(tk.SubText), s.NoWrap(true))
		} else if r.QuotaRefreshing {
			ui.Text("刷新额度…").Style(s.FontSize(11), s.TextColor(tk.Primary), s.NoWrap(true))
		} else if acc.IsQuotaDepleted() {
			renderFixedQuotaBar(acc, 42, 4, tk)
			ui.Text("额度已用尽").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(tk.DangerTxt), s.NoWrap(true))
		} else if acc.QuotaState == store.QuotaStateUnlimited {
			ui.Text("无限额度").Style(s.FontSize(11), s.TextColor(tk.Primary), s.NoWrap(true))
		} else if acc.QuotaUsedPct >= 0 {
			renderFixedQuotaBar(acc, 42, 4, tk)
			txtCol := tk.SubText
			if acc.QuotaState == store.QuotaStateLow || acc.QuotaUsedPct >= 80 {
				txtCol = tk.WarnTxt
			}
			ui.Text(fmt.Sprintf("已用 %d%%", acc.QuotaUsedPct)).Style(s.FontSize(11), s.TextColor(txtCol), s.NoWrap(true))
		} else {
			ui.Text("已登录").Style(s.FontSize(11), s.TextColor(tk.SuccessTxt), s.NoWrap(true))
		}

		if warnShared && acc.ProxyMode == store.ProxyModeStatic && acc.SamePlatformIPs >= 2 {
			ui.Text(fmt.Sprintf("· 共用×%d", acc.SamePlatformIPs)).Style(styleDanger11, s.NoShrink(true))
		} else if acc.ExitRegion != "" {
			ui.Text("· " + acc.ExitRegion).Style(s.FontSize(11), s.TextColor(tk.SubText), s.NoShrink(true), s.NoWrap(true))
		}
	})
}

func formatAccountRowTooltip(r AccountRow) string {
	acc := r.Env
	lines := make([]string, 0, 6)
	lines = append(lines, "账号："+acc.Name)
	if acc.AuthState == store.AuthAuthenticated {
		qLines := formatQuotaTooltipLines(acc)
		if len(qLines) > 0 {
			lines = append(lines, qLines...)
		} else {
			lines = append(lines, "状态：已登录")
		}
	} else {
		lines = append(lines, "状态：待登录")
	}
	lines = append(lines, "代理："+formatFullProxyTooltip(r))
	if r.FpSummary != "" {
		lines = append(lines, "硬件："+r.FpSummary)
	}
	if r.FpGeo != "" {
		lines = append(lines, "定位："+r.FpGeo)
	}
	return strings.Join(lines, "\n")
}

func formatCleanCardIP(r AccountRow) string {
	acc := r.Env
	if r.Probing {
		return "检测出口中…"
	}
	if acc.ExitIP != "" {
		if acc.ExitRegion != "" {
			return acc.ExitRegion + " · " + acc.ExitIP
		}
		return acc.ExitIP
	}
	if acc.ProxyID > 0 && acc.ProxyHost != "" {
		if acc.ProxyRemark != "" {
			return acc.ProxyRemark
		}
		return acc.ProxyHost
	}
	return "本机直连"
}

func formatFullProxyTooltip(r AccountRow) string {
	acc := r.Env
	modeLbl := "本机直连（本地网络）"
	switch acc.ProxyMode {
	case store.ProxyModeStatic:
		modeLbl = "静态 IP"
	case store.ProxyModeDynamic:
		modeLbl = "动态 IP"
	}
	locText := strings.TrimSpace(acc.ExitRegion)
	if city := strings.TrimSpace(acc.ExitCity); city != "" {
		if locText != "" {
			locText = locText + " · " + city
		} else {
			locText = city
		}
	}
	if acc.ExitIP != "" {
		if locText != "" && acc.LatencyMs > 0 {
			return fmt.Sprintf("%s · %s (%s · %dms)", modeLbl, acc.ExitIP, locText, acc.LatencyMs)
		}
		if locText != "" {
			return fmt.Sprintf("%s · %s (%s)", modeLbl, acc.ExitIP, locText)
		}
		return fmt.Sprintf("%s · %s", modeLbl, acc.ExitIP)
	}
	if acc.ProxyHost != "" {
		return fmt.Sprintf("%s · %s://%s:%d", modeLbl, acc.ProxyProtocol, acc.ProxyHost, acc.ProxyPort)
	}
	return modeLbl
}

func compactResetLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	if idx := strings.Index(raw, " "); idx > 0 && strings.HasSuffix(raw, "重置") {
		return raw[:idx] + "重置"
	}
	return raw
}

// renderTopbarQuotaPill 渲染右侧对话窗口顶栏的柔和额度胶囊
func (a *AppUI) renderTopbarQuotaPill(r AccountRow, tk visualTokens) {
	acc := r.Env
	if acc.AuthState != store.AuthAuthenticated {
		return
	}
	targetID := acc.ID
	if r.QuotaRefreshing {
		renderSoftPill("刷新额度…", "", tk.PrimarySoftBg, tk.Primary)
		return
	}

	label := acc.QuotaSummary
	if acc.IsQuotaDepleted() {
		label = "额度已用尽"
	} else if label == "" && acc.QuotaUsedPct >= 0 {
		label = fmt.Sprintf("已用 %d%%", acc.QuotaUsedPct)
	}
	if label == "" {
		ui.Row().Style(
			s.Padding(2, 9),
			s.Radius(99),
			s.Background(tk.ChipBg),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
		).Tooltip("点击检测该账号当前使用额度").OnClick(func() {
			a.refreshSingleAccountQuota(targetID, true)
		}).Children(func() {
			ui.Text("测额度").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(tk.ChipTxt), s.NoWrap(true))
		})
		return
	}

	bg, fg, _ := quotaPillColors(acc, tk)
	ui.Row().Style(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(6),
		s.Padding(2.5, 10),
		s.Radius(99),
		s.Background(bg),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	).Tooltip(formatQuotaTooltip(acc) + "\n点击：立即刷新额度").OnClick(func() {
		a.refreshSingleAccountQuota(targetID, true)
	}).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(fg), s.NoWrap(true))
	})
}

// renderTableQuotaCell 渲染「账号管理」表格中的使用额度与重置时间列（严格单行水平共轴对齐，彻底杜绝双行裁切叠加）
func renderTableQuotaCell(r AccountRow, tk visualTokens) {
	acc := r.Env
	if acc.AuthState != store.AuthAuthenticated {
		ui.Text("—").Style(styleMuted12)
		return
	}
	if r.QuotaRefreshing {
		ui.Text("采集中…").Style(styleAccent12)
		return
	}
	if acc.QuotaSummary == "" && acc.QuotaUsedPct < 0 && !acc.IsQuotaDepleted() {
		ui.Text("待测额").Style(styleMuted12)
		return
	}

	tip := formatQuotaTooltip(acc)
	_, fg, _ := quotaPillColors(acc, tk)
	mainTxt := acc.QuotaSummary
	if acc.IsQuotaDepleted() {
		mainTxt = "已用尽"
	} else if mainTxt == "" && acc.QuotaUsedPct >= 0 {
		mainTxt = fmt.Sprintf("已用 %d%%", acc.QuotaUsedPct)
	}

	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.AlignSelf(s.Stretch)).Children(func() {
		if acc.QuotaUsedPct >= 0 || acc.IsQuotaDepleted() {
			renderFixedQuotaBar(acc, 42, 5, tk)
		}
		ui.Text(mainTxt).Tooltip(tip).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.NoShrink(true), s.NoWrap(true))
		if acc.QuotaResetText != "" {
			shortReset := compactResetLabel(acc.QuotaResetText)
			ui.Text("· " + shortReset).Tooltip(tip).Style(s.FontSize(12), s.TextColor(tk.SubText), s.Grow(1), s.Basis(0), s.MinWidth(0), s.SingleLine(true))
		} else if acc.QuotaPlan != "" {
			ui.Text("· " + acc.QuotaPlan).Tooltip(tip).Style(s.FontSize(12), s.TextColor(tk.SubText), s.Grow(1), s.Basis(0), s.MinWidth(0), s.SingleLine(true))
		}
	})
}

func (a *AppUI) refreshSingleAccountQuota(accountID int64, showToast bool) {
	acc, err := a.st.GetAccount(accountID)
	if err != nil || acc == nil {
		return
	}
	if acc.AuthState != store.AuthAuthenticated {
		if showToast {
			a.toast("该账号尚未登录，请先登录后再查询使用额度")
		}
		return
	}
	go func(id int64, name string) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		summary, err := a.envMgr.SyncAccountQuota(ctx, id, true)
		if err != nil {
			if showToast {
				a.toast(fmt.Sprintf("[%s] 额度刷新失败: %v", name, err))
			}
			return
		}
		if showToast && summary != "" {
			updated, _ := a.st.GetAccount(id)
			if updated != nil && updated.QuotaResetText != "" {
				a.toast(fmt.Sprintf("[%s] 当前额度：%s（%s）", name, summary, updated.QuotaResetText))
			} else {
				a.toast(fmt.Sprintf("[%s] 当前额度：%s", name, summary))
			}
		}
	}(acc.ID, acc.Name)
}

func (a *AppUI) batchRefreshQuotaForRows(ids []int64) {
	if len(ids) == 0 {
		a.toast("暂无已登录账号可刷新额度")
		return
	}
	a.toast(fmt.Sprintf("正在并发刷新 %d 个账号的使用额度…", len(ids)))
	a.envMgr.RefreshAccountsQuota(ids, func(okCnt, depletedCnt int) {
		if depletedCnt > 0 {
			a.toast(fmt.Sprintf("额度刷新完成：已同步 %d 个，其中 %d 个已用尽", okCnt, depletedCnt))
		} else {
			a.toast(fmt.Sprintf("额度刷新完成：已同步 %d 个账号最新额度", okCnt))
		}
	})
}

func (a *AppUI) archiveAccounts(ids []int64) {
	if len(ids) == 0 {
		return
	}
	// 先保存最新 Cookie 并将会话无损挂起休眠（不退出账号、不清除登录态，还原时无需重新登录）
	for _, id := range ids {
		a.envMgr.ArchiveAccountSession(id)
	}
	n, err := a.st.SetAccountsArchived(ids, true)
	if err != nil {
		a.toast("归档失败: " + err.Error())
		return
	}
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
	if n > 0 {
		a.toast(fmt.Sprintf("已归档隐藏 %d 个会话（登录状态已保留，可在「账号管理 → 已归档」无损还原）", n))
	}
}

func (a *AppUI) archiveDepletedAccounts(platformID string) {
	ids, err := a.st.ListDepletedActiveAccountIDs(platformID)
	if err != nil || len(ids) == 0 {
		a.toast("当前没有额度已用尽的账号")
		return
	}
	a.archiveAccounts(ids)
}

func (a *AppUI) restoreArchivedAccounts(ids []int64, jumpChat bool) {
	if len(ids) == 0 {
		return
	}
	n, err := a.st.SetAccountsArchived(ids, false)
	if err != nil {
		a.toast("恢复失败: " + err.Error())
		return
	}
	for _, id := range ids {
		a.mgrChosen.Delete(id)
		a.envMgr.ResumeAccountSession(id)
	}
	if jumpChat && len(ids) == 1 {
		if acc, err := a.st.GetAccount(ids[0]); err == nil && acc != nil {
			a.jumpToAccountChat(*acc)
			a.toast(fmt.Sprintf("已无损还原 [%s] 对话会话", acc.Name))
			return
		}
	}
	a.reloadAllOnMain()
	if n > 0 {
		a.toast(fmt.Sprintf("已还原 %d 个归档会话到使用中列表，无需重新登录", n))
	}
}
