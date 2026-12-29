package intel_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func TestComputeQuotaStatus_LiveHeadroomAggregation(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))

	st := intel.NewStore(db.DB, intel.WithClock(clk))
	hbs := store.NewHashtagBudgetStore(db.DB)
	ledger := quota.NewLedger(db.DB, clk, nil, nil)

	// 1. Seed 3 IG hashtags used.
	for _, tag := range []string{"coffee", "espresso", "latte"} {
		if _, err := hbs.LookupOrReserve(ctx, "pr_1", "acc_ig", tag, testkit.T0, func(context.Context) (string, error) {
			return "ht_" + tag, nil
		}); err != nil {
			t.Fatalf("LookupOrReserve %s: %v", tag, err)
		}
	}

	// 2. Seed Threads keyword_search (4) and profile_lookup (2).
	for i := 0; i < 4; i++ {
		if err := ledger.Record(ctx, "acc_th", domain.BucketKeywordSearch); err != nil {
			t.Fatalf("Record keyword_search: %v", err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := ledger.Record(ctx, "acc_th", domain.BucketProfileLookup); err != nil {
			t.Fatalf("Record profile_lookup: %v", err)
		}
	}

	// 3. Seed 1 active watchlist and 1 active radar.
	if _, err := st.AddWatchlist(ctx, intel.Watchlist{
		PrincipalID:    "pr_1",
		AccountID:      "acc_ig",
		Platform:       intel.PlatformInstagram,
		TargetUsername: "rival_brand",
	}); err != nil {
		t.Fatalf("AddWatchlist: %v", err)
	}
	if _, err := st.AddRadar(ctx, intel.TrendRadar{
		PrincipalID: "pr_1",
		AccountID:   "acc_ig",
		Platform:    intel.PlatformInstagram,
		Kind:        intel.RadarKindIGHashtag,
		Query:       "coffee",
	}); err != nil {
		t.Fatalf("AddRadar: %v", err)
	}

	// 4. Record IG BUC header observation (42%).
	usage := intel.NewUsageTracker(0)
	h := http.Header{}
	h.Set("X-App-Usage", `{"call_count":42,"total_cputime":12,"total_time":18}`)
	usage.RecordHeaders("acc_ig", h, testkit.T0)

	// 5. Seal Ad Library token in Vault.
	kek := secrets.StaticKEK("test-kek", make([]byte, 32))
	vault := secrets.NewVault(db.DB, secrets.NewEnvelope(kek), clk)
	if err := vault.Put(ctx, intel.VaultKeyAdLibraryToken, []byte("adlib_tok_secret")); err != nil {
		t.Fatalf("vault.Put: %v", err)
	}

	rep, err := intel.ComputeQuotaStatus(ctx, intel.QuotaStatusInput{
		DB:               db.DB,
		PrincipalID:      "pr_1",
		IGAccountID:      "acc_ig",
		ThreadsAccountID: "acc_th",
		Usage:            usage,
		Vault:            vault,
		OEmbedReady:      true,
		Now:              testkit.T0,
	})
	if err != nil {
		t.Fatalf("ComputeQuotaStatus: %v", err)
	}

	if rep.IGHashtagBudget.Used != 3 || rep.IGHashtagBudget.Limit != 30 || rep.IGHashtagBudget.Remaining != 27 || rep.IGHashtagBudget.ReserveFloor != 5 || rep.IGHashtagBudget.AutoPollBudgetAvailable != 22 {
		t.Fatalf("IGHashtagBudget = %+v", rep.IGHashtagBudget)
	}
	if rep.IGBUCUsage.MaxPct != 42 {
		t.Fatalf("IGBUCUsage.MaxPct = %d, want 42", rep.IGBUCUsage.MaxPct)
	}
	if rep.ThreadsKeywordSearch.Used != 4 || rep.ThreadsKeywordSearch.Limit != 2200 || rep.ThreadsKeywordSearch.Remaining != 2196 || rep.ThreadsKeywordSearch.DeferThreshold != 1540 {
		t.Fatalf("ThreadsKeywordSearch = %+v", rep.ThreadsKeywordSearch)
	}
	if rep.ThreadsProfileLookup.Used != 2 || rep.ThreadsProfileLookup.Limit != 1000 || rep.ThreadsProfileLookup.Remaining != 998 || rep.ThreadsProfileLookup.DeferThreshold != 700 {
		t.Fatalf("ThreadsProfileLookup = %+v", rep.ThreadsProfileLookup)
	}
	if rep.ActiveWatchlists != 1 || rep.ActiveRadars != 1 {
		t.Fatalf("counts: watchlists=%d radars=%d", rep.ActiveWatchlists, rep.ActiveRadars)
	}
	if !rep.AdLibraryReady || !rep.OEmbedReady || rep.BYOKEnabled {
		t.Fatalf("flags: adlib=%t oembed=%t byok=%t", rep.AdLibraryReady, rep.OEmbedReady, rep.BYOKEnabled)
	}

	compact := intel.CompactIntelDiagnostics(ctx, intel.QuotaStatusInput{
		DB:               db.DB,
		PrincipalID:      "pr_1",
		IGAccountID:      "acc_ig",
		ThreadsAccountID: "acc_th",
		Usage:            usage,
		Vault:            vault,
		OEmbedReady:      true,
		Now:              testkit.T0,
	})
	if compact["active_radars"] != 1 || compact["ig_hashtag_remaining"] != 27 || compact["ad_library_ready"] != true {
		t.Fatalf("CompactIntelDiagnostics = %+v", compact)
	}
}
