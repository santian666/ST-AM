package env

import (
	"testing"
	"time"

	"fymuse/internal/store"
)

func TestNormalizeQuotaDetail(t *testing.T) {
	// 1. 正常额度
	resetIn3h := time.Now().Add(3 * time.Hour).Unix()
	sum, plan, pct, state, resetTxt, _ := normalizeQuotaDetail(&rawQuotaDetail{
		PlanLabel:    "免费版",
		UsedPercent:  28,
		QuotaStatus:  "OK",
		ResetsAtUnix: resetIn3h,
	})
	if sum != "已用 28%" || plan != "免费版" || pct != 28 || state != store.QuotaStateNormal {
		t.Fatalf("normal quota mismatch: sum=%q plan=%q pct=%d state=%q", sum, plan, pct, state)
	}
	if resetTxt == "" {
		t.Fatalf("expected non-empty reset countdown")
	}

	// 2. 低额度告警
	sum, _, pct, state, _, _ = normalizeQuotaDetail(&rawQuotaDetail{
		PlanLabel:   "免费版",
		UsedPercent: 88,
		QuotaStatus: "LOW",
	})
	if sum != "已用 88%" || pct != 88 || state != store.QuotaStateLow {
		t.Fatalf("low quota mismatch: sum=%q pct=%d state=%q", sum, pct, state)
	}

	// 3. 额度用尽
	sum, _, pct, state, resetTxt, _ = normalizeQuotaDetail(&rawQuotaDetail{
		PlanLabel:   "免费版",
		UsedPercent: 100,
		QuotaStatus: "DEPLETED",
		PlanSubtext: "将在明日重置",
	})
	if sum != "已用尽" || pct != 100 || state != store.QuotaStateDepleted || resetTxt != "将在明日重置" {
		t.Fatalf("depleted quota mismatch: sum=%q pct=%d state=%q reset=%q", sum, pct, state, resetTxt)
	}

	// 4. 无限额度
	sum, _, pct, state, _, _ = normalizeQuotaDetail(&rawQuotaDetail{
		PlanLabel:   "订阅版",
		UsedPercent: 0,
		QuotaStatus: "UNLIMITED",
	})
	if sum != "无限额度" || pct != 0 || state != store.QuotaStateUnlimited {
		t.Fatalf("unlimited quota mismatch: sum=%q pct=%d state=%q", sum, pct, state)
	}
}

func TestMuseCookieStrictValidation(t *testing.T) {
	falsePositives := []string{
		"hatch_native_auth_csrf",
		"hatch_native_auth_state",
		"hatch_native_auth_temp",
		"hatch_native_auth_device",
		"__Host-hatch_one_tap",
		"datr",
		"_fbp",
		"theme",
	}
	for _, name := range falsePositives {
		if isValidPlatformAuthCookie("muse", name, "abcdefghijklmnopqrstuvwxyz1234567890") {
			t.Fatalf("cookie %q must NOT be treated as authenticated Muse session", name)
		}
	}
	if !isValidPlatformAuthCookie("muse", "hatch_sess", "abcdefghijklmnopqrstuvwxyz1234567890") {
		t.Fatalf("hatch_sess must be recognized as authenticated Muse session")
	}
}

func TestStoreQuotaAndArchiveRestoreLifecycle(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open temp store: %v", err)
	}
	defer st.Close()

	a1, err := st.CreateAccountWithMail("muse", "acc1@test.com", "", "", "acc1@test.com", "http://example.com/1", `[{"name":"sid","value":"1234567890123","domain":".muse.ai"}]`, store.ProxyModeDirect, 0)
	if err != nil {
		t.Fatalf("create a1: %v", err)
	}
	a2, err := st.CreateAccountWithMail("muse", "acc2@test.com", "", "", "acc2@test.com", "http://example.com/2", `[{"name":"sid","value":"9876543210987","domain":".muse.ai"}]`, store.ProxyModeDirect, 0)
	if err != nil {
		t.Fatalf("create a2: %v", err)
	}

	if err := st.UpdateAccountQuotaDetail(a1.ID, "已用 25%", "免费版", 25, store.QuotaStateNormal, "约 4 小时后重置", ""); err != nil {
		t.Fatalf("update a1 quota: %v", err)
	}
	if err := st.UpdateAccountQuotaDetail(a2.ID, "已用尽", "免费版", 100, store.QuotaStateDepleted, "约 2 小时后重置", ""); err != nil {
		t.Fatalf("update a2 quota: %v", err)
	}

	counts, err := st.GetAccountCategoryCounts("muse", "", "")
	if err != nil {
		t.Fatalf("category counts: %v", err)
	}
	if counts.ActiveCount != 2 || counts.ArchivedCount != 0 || counts.DepletedCount != 1 {
		t.Fatalf("unexpected counts before archive: %+v", counts)
	}

	depIDs, err := st.ListDepletedActiveAccountIDs("muse")
	if err != nil || len(depIDs) != 1 || depIDs[0] != a2.ID {
		t.Fatalf("unexpected depleted IDs: %v (err=%v)", depIDs, err)
	}

	// 归档额度已用尽的 a2
	n, err := st.SetAccountsArchived([]int64{a2.ID}, true)
	if err != nil || n != 1 {
		t.Fatalf("archive a2: n=%d err=%v", n, err)
	}

	activeList, err := st.ListAccounts(store.AccountFilter{PlatformID: "muse"})
	if err != nil || len(activeList) != 1 || activeList[0].ID != a1.ID {
		t.Fatalf("expected only a1 in active list, got %d items", len(activeList))
	}

	archivedList, err := st.ListAccounts(store.AccountFilter{PlatformID: "muse", ArchiveMode: store.ArchiveFilterArchived})
	if err != nil || len(archivedList) != 1 || archivedList[0].ID != a2.ID || !archivedList[0].Archived {
		t.Fatalf("expected a2 in archived list, got %+v", archivedList)
	}
	if !archivedList[0].IsQuotaDepleted() || archivedList[0].CookieRaw == "" {
		t.Fatalf("archived account lost quota or cookie session: %+v", archivedList[0])
	}

	countsAfter, _ := st.GetAccountCategoryCounts("muse", "", "")
	if countsAfter.ActiveCount != 1 || countsAfter.ArchivedCount != 1 || countsAfter.DepletedCount != 0 {
		t.Fatalf("unexpected counts after archive: %+v", countsAfter)
	}

	// 恢复 a2 会话显示
	n, err = st.SetAccountsArchived([]int64{a2.ID}, false)
	if err != nil || n != 1 {
		t.Fatalf("restore a2: n=%d err=%v", n, err)
	}
	restoredList, err := st.ListAccounts(store.AccountFilter{PlatformID: "muse"})
	if err != nil || len(restoredList) != 2 {
		t.Fatalf("expected 2 active accounts after restore, got %d", len(restoredList))
	}
	gotA2, err := st.GetAccount(a2.ID)
	if err != nil || gotA2.Archived || gotA2.CookieRaw == "" || gotA2.EnvUID != a2.EnvUID {
		t.Fatalf("restored a2 corrupted: %+v (err=%v)", gotA2, err)
	}
}
