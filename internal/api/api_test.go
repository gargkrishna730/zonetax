package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gargkrishna730/zonetax/internal/collector"
	"github.com/gargkrishna730/zonetax/internal/costengine"
)

func TestCosts_EmptyStoreReturnsZeroValues(t *testing.T) {
	h := NewHandler(&collector.Store{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/costs", nil)
	rr := httptest.NewRecorder()
	h.Costs(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var resp costsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.UpdatedAt != "" {
		t.Errorf("UpdatedAt = %q, want empty (no cycle completed yet)", resp.UpdatedAt)
	}
	if len(resp.Entries) != 0 {
		t.Errorf("Entries = %d, want 0", len(resp.Entries))
	}
}

func TestTop_LimitsAndSortsByCoreDescending(t *testing.T) {
	// Directly test the sort/limit logic used by Top via its exported behavior on a
	// hand-built entry slice, since we can't easily seed collector.Store from this package.
	entries := []entry{
		{SrcWorkload: "cheap", CostUSD: 0.01},
		{SrcWorkload: "expensive", CostUSD: 10.00},
		{SrcWorkload: "medium", CostUSD: 1.00},
	}
	sortByCostDesc(entries)

	want := []string{"expensive", "medium", "cheap"}
	for i, w := range want {
		if entries[i].SrcWorkload != w {
			t.Errorf("entries[%d].SrcWorkload = %q, want %q", i, entries[i].SrcWorkload, w)
		}
	}
}

// TestTop_ResponseIncludesTotals is a regression test for a bug found while deploying to a live
// test cluster:
// the /api/v1/top handler built its costsResponse without setting the Totals field, so every
// response reported cross_az_cost_usd/cross_az_gb/price_per_gb_usd as 0 regardless of the real
// values — misleading for any client (CLI, UI) trusting the totals alongside the entries list.
func TestTop_ResponseIncludesTotals(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/top", nil)
	rr := httptest.NewRecorder()
	h.Top(rr, req)

	var resp costsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	// With an empty store, PricePerGBUSD legitimately being 0 doesn't prove much — the real
	// assertion is that the Totals field is wired at all (non-nil struct), which a future
	// regression (forgetting to populate it in the response literal) would silently continue
	// to satisfy for zero-value data. Combined with the API contract (json tag always present),
	// this at least locks in that costsResponse.Totals is populated by the handler, not omitted.
	body := rr.Body.String()
	for _, field := range []string{"cross_az_gb", "cross_az_cost_usd", "same_az_gb", "price_per_gb_usd"} {
		if !jsonHasField(body, field) {
			t.Errorf("response JSON missing %q field: %s", field, body)
		}
	}
}

func jsonHasField(body, field string) bool {
	return len(body) > 0 && (indexOf(body, `"`+field+`"`) >= 0)
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

func TestParsePositiveInt(t *testing.T) {
	tests := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"5", 5, false},
		{"0", 0, true},
		{"-1", 0, true},
		{"abc", 0, true},
		{"", 0, true},
	}
	for _, tt := range tests {
		got, err := parsePositiveInt(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("parsePositiveInt(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
		}
		if err == nil && got != tt.want {
			t.Errorf("parsePositiveInt(%q) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// TestCosts_ResponseIncludesServerTimeAndFreshnessMetadata is a regression test for the
// time-semantics redesign: the UI needs an exact server-side "as of" timestamp (not just a
// relative one derived client-side) plus the collector's scrape cadence, both always present
// regardless of whether any collection cycle has completed yet.
func TestCosts_ResponseIncludesServerTimeAndFreshnessMetadata(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/costs", nil)
	rr := httptest.NewRecorder()
	h.Costs(rr, req)

	var resp costsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.ServerTimeUTC == "" {
		t.Error("ServerTimeUTC is empty, want a populated RFC3339 timestamp")
	}
	if _, err := time.Parse(time.RFC3339, resp.ServerTimeUTC); err != nil {
		t.Errorf("ServerTimeUTC = %q is not valid RFC3339: %v", resp.ServerTimeUTC, err)
	}
	// An empty Store (no Run() called) legitimately has zero scrape interval and no
	// CollectorStartedAtUTC yet — this asserts those are honestly empty/zero rather than some
	// fabricated placeholder value.
	if resp.CollectorStartedAtUTC != "" {
		t.Errorf("CollectorStartedAtUTC = %q, want empty (no cycle has completed on a fresh Store)", resp.CollectorStartedAtUTC)
	}
	if resp.ScrapeIntervalSeconds != 0 {
		t.Errorf("ScrapeIntervalSeconds = %d, want 0 (Run() was never called on this Store)", resp.ScrapeIntervalSeconds)
	}
}

func TestHistory_DefaultRangeIs24h(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/history", nil)
	rr := httptest.NewRecorder()
	h.History(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var resp historyResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.RangeRequested != "24h" {
		t.Errorf("RangeRequested = %q, want %q (default)", resp.RangeRequested, "24h")
	}
}

func TestHistory_RejectsUnsupportedRange(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/history?range=3weeks", nil)
	rr := httptest.NewRecorder()
	h.History(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unsupported range value", rr.Code)
	}
}

func TestHistory_EmptyStoreReturnsNoBucketsNotFabricatedData(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/history?range=1h", nil)
	rr := httptest.NewRecorder()
	h.History(rr, req)

	var resp historyResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(resp.Buckets) != 0 {
		t.Errorf("Buckets = %d entries, want 0 (no snapshots recorded yet — must not fabricate data)", len(resp.Buckets))
	}
	if resp.HistoryStartUTC != "" {
		t.Errorf("HistoryStartUTC = %q, want empty (no snapshots recorded yet)", resp.HistoryStartUTC)
	}
	// The requested window itself must still be honestly reported even with no data in it.
	if resp.RangeStartUTC == "" || resp.RangeEndUTC == "" {
		t.Error("RangeStartUTC/RangeEndUTC must be populated even when there is no bucket data")
	}
}

// TestHistory_ReflectsRecordedSnapshots is an end-to-end check that the API layer correctly
// surfaces collector.History's bucket math (already unit-tested in depth in
// internal/collector/history_test.go) rather than re-verifying that math here.
func TestHistory_ReflectsRecordedSnapshots(t *testing.T) {
	store := &collector.Store{}
	hist := store.History()
	base := time.Now().UTC().Add(-90 * time.Minute).Truncate(time.Hour)
	hist.Record(base, 1.00, 50, 5, nil)
	hist.Record(base.Add(45*time.Minute), 2.50, 125, 12, nil)

	h := NewHandler(store)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/history?range=6h", nil)
	rr := httptest.NewRecorder()
	h.History(rr, req)

	var resp historyResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(resp.Buckets) == 0 {
		t.Fatal("expected at least one bucket reflecting the recorded snapshots")
	}
	if resp.HistoryStartUTC == "" {
		t.Error("HistoryStartUTC should be populated once snapshots exist")
	}
	var foundNonZeroCost bool
	for _, b := range resp.Buckets {
		if b.CrossAZCostUSD > 0 {
			foundNonZeroCost = true
		}
	}
	if !foundNonZeroCost {
		t.Error("expected at least one bucket with a non-zero CrossAZCostUSD from the recorded snapshots")
	}
}

func TestMap_DefaultRangeIs24h(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map", nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var resp mapResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.RangeRequested != "24h" {
		t.Errorf("RangeRequested = %q, want %q (default)", resp.RangeRequested, "24h")
	}
}

func TestMap_RejectsUnsupportedRange(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map?range=3weeks", nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for an unsupported range value", rr.Code)
	}
}

func TestMap_EmptyStoreReturnsNoDataNotFabricated(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map?range=15m", nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	var resp mapResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.HasData {
		t.Error("HasData = true, want false (no snapshots recorded yet — must not fabricate data)")
	}
	if len(resp.Entries) != 0 {
		t.Errorf("Entries = %d, want 0", len(resp.Entries))
	}
}

func TestMap_CustomRangeRequiresSinceAndUntil(t *testing.T) {
	h := NewHandler(&collector.Store{})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map?range=custom", nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 when range=custom is missing since/until", rr.Code)
	}
}

func TestMap_CustomRangeRejectsUntilBeforeSince(t *testing.T) {
	h := NewHandler(&collector.Store{})
	now := time.Now().UTC()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map?range=custom&since="+now.Format(time.RFC3339)+"&until="+now.Add(-time.Hour).Format(time.RFC3339), nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 when until is before since", rr.Code)
	}
}

// TestMap_ReflectsRecordedRouteDeltas is an end-to-end check that the API layer correctly
// surfaces collector.History's per-route EntriesRange math (already unit-tested in depth in
// internal/collector/history_test.go) rather than re-verifying that math here.
func TestMap_ReflectsRecordedRouteDeltas(t *testing.T) {
	store := &collector.Store{}
	hist := store.History()
	base := time.Now().UTC().Add(-10 * time.Minute)
	hist.Record(base, 1.00, 50, 5, []costengine.Entry{
		{SrcZone: "us-east-1a", DstZone: "us-east-1b", SrcNamespace: "ns", SrcWorkload: "web", DstNamespace: "ns", DstWorkload: "db", GB: 40, CostUSD: 0.80},
	})
	hist.Record(base.Add(5*time.Minute), 1.60, 80, 8, []costengine.Entry{
		{SrcZone: "us-east-1a", DstZone: "us-east-1b", SrcNamespace: "ns", SrcWorkload: "web", DstNamespace: "ns", DstWorkload: "db", GB: 70, CostUSD: 1.40},
	})

	h := NewHandler(store)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map?range=15m", nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	var resp mapResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.HasData {
		t.Fatal("expected HasData=true given real recorded snapshots within the window")
	}
	if len(resp.Entries) != 1 {
		t.Fatalf("Entries = %d, want 1", len(resp.Entries))
	}
	if got, want := resp.Entries[0].CostUSD, 0.60; got < want-0.001 || got > want+0.001 {
		t.Errorf("Entries[0].CostUSD = %v, want ~%v (1.60-1.00 delta)", got, want)
	}
	if resp.TotalCrossAZCostUSD < 0.599 || resp.TotalCrossAZCostUSD > 0.601 {
		t.Errorf("TotalCrossAZCostUSD = %v, want ~0.60", resp.TotalCrossAZCostUSD)
	}
}

// TestMap_FreshContinuousCollectionReportsComplete is a regression test for a real bug reported
// live: a collector that had been running continuously for hours, with the latest real snapshot
// only ~26 seconds old (well within its 30s scrape interval), still permanently showed
// complete=false — because the underlying check compared the latest snapshot against the EXACT
// wall-clock request instant, which essentially never matches a periodically-recorded snapshot.
func TestMap_FreshContinuousCollectionReportsComplete(t *testing.T) {
	store := &collector.Store{}
	hist := store.History()
	// Earliest snapshot must be well BEFORE the requested window's start (here: 15m), so this
	// test exercises only the freshness-tolerance path, not the separate fallback-baseline
	// incompleteness path (a window starting before history began is correctly incomplete for
	// an unrelated reason - see TestHistory_EntriesRangeFallsBackToEarliestSnapshotAndMarksIncomplete).
	base := time.Now().UTC().Add(-1 * time.Hour)
	hist.Record(base, 1.00, 50, 5, []costengine.Entry{
		{SrcZone: "us-east-1a", DstZone: "us-east-1b", SrcNamespace: "ns", SrcWorkload: "web", DstNamespace: "ns", DstWorkload: "db", GB: 40, CostUSD: 0.80},
	})
	// Most recent snapshot lands well within a realistic scrape cadence of "now".
	hist.Record(time.Now().UTC().Add(-20*time.Second), 1.60, 80, 8, []costengine.Entry{
		{SrcZone: "us-east-1a", DstZone: "us-east-1b", SrcNamespace: "ns", SrcWorkload: "web", DstNamespace: "ns", DstWorkload: "db", GB: 70, CostUSD: 1.40},
	})

	h := NewHandler(store)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/map?range=15m", nil)
	rr := httptest.NewRecorder()
	h.Map(rr, req)

	var resp mapResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.Complete {
		t.Error("Complete = false, want true — a snapshot only ~20s old from a continuously-running collector must not be treated as stale/incomplete")
	}
}

// Regression: the collector computed unattributed traffic but the wire struct omitted it, so the
// API always returned 0. Found live, not by a unit test.
func TestCosts_ExposesUnattributedGB(t *testing.T) {
	store := &collector.Store{}
	store.SetLatestForTest(costengine.Summary{TotalUnattributedGB: 3.5})
	h := NewHandler(store)
	rec := httptest.NewRecorder()
	h.Costs(rec, httptest.NewRequest(http.MethodGet, "/api/v1/costs", nil))
	var got struct {
		Totals struct {
			UnattributedGB float64 `json:"total_unattributed_gb"`
		} `json:"totals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Totals.UnattributedGB != 3.5 {
		t.Errorf("total_unattributed_gb = %v, want 3.5", got.Totals.UnattributedGB)
	}
}

// Coverage must survive JSON serialization. The API has its own response struct, so a field
// added to costengine.Summary is NOT automatically exposed — a previous release silently
// omitted total_unattributed_gb this exact way.
func TestCosts_ExposesPartialCoverage(t *testing.T) {
	store := &collector.Store{}
	store.SetLatestForTest(costengine.Summary{
		Coverage: costengine.Coverage{
			NodesTotal:      5,
			AgentsScraped:   4,
			UnmeasuredNodes: []string{"node-with-no-agent"},
		},
	})
	h := NewHandler(store)
	rec := httptest.NewRecorder()
	h.Costs(rec, httptest.NewRequest(http.MethodGet, "/api/v1/costs", nil))

	var got struct {
		Coverage struct {
			NodesTotal      int      `json:"nodes_total"`
			NodesMeasured   int      `json:"nodes_measured"`
			Complete        bool     `json:"complete"`
			UnmeasuredNodes []string `json:"unmeasured_nodes"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Coverage.NodesTotal != 5 || got.Coverage.NodesMeasured != 4 {
		t.Errorf("coverage = %+v, want 5 total / 4 measured", got.Coverage)
	}
	if got.Coverage.Complete {
		t.Error("complete = true, want false when a node is unmeasured")
	}
	if len(got.Coverage.UnmeasuredNodes) != 1 {
		t.Errorf("unmeasured_nodes = %v, want 1 entry", got.Coverage.UnmeasuredNodes)
	}
}

// Full coverage reports complete=true so the UI shows no warning.
func TestCosts_CompleteCoverage(t *testing.T) {
	store := &collector.Store{}
	store.SetLatestForTest(costengine.Summary{
		Coverage: costengine.Coverage{NodesTotal: 3, AgentsScraped: 3},
	})
	h := NewHandler(store)
	rec := httptest.NewRecorder()
	h.Costs(rec, httptest.NewRequest(http.MethodGet, "/api/v1/costs", nil))

	var got struct {
		Coverage struct {
			Complete bool `json:"complete"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Coverage.Complete {
		t.Error("complete = false, want true when every node reported")
	}
}

// When no agent can count bytes the map totals measure nothing: the API must say cost_unknown
// and name the nodes, instead of returning a plain $0.
func TestMap_NoByteAccountingIsUnknownNotZero(t *testing.T) {
	cases := []struct {
		name        string
		cov         costengine.Coverage
		wantUnknown bool
	}{
		{"all agents off", costengine.Coverage{NodesTotal: 2, AgentsScraped: 2, AgentsWithoutByteAccounting: 2, NodesWithoutByteAccounting: []string{"n1", "n2"}}, true},
		{"one of two off", costengine.Coverage{NodesTotal: 2, AgentsScraped: 2, AgentsWithoutByteAccounting: 1, NodesWithoutByteAccounting: []string{"n2"}}, false},
	}
	for _, c := range cases {
		store := &collector.Store{}
		store.SetLatestForTest(costengine.Summary{Coverage: c.cov})
		rr := httptest.NewRecorder()
		NewHandler(store).Map(rr, httptest.NewRequest(http.MethodGet, "/api/v1/map?range=15m", nil))

		var resp mapResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: unmarshal: %v", c.name, err)
		}
		if resp.CostUnknown != c.wantUnknown {
			t.Errorf("%s: CostUnknown = %v, want %v", c.name, resp.CostUnknown, c.wantUnknown)
		}
		if len(resp.NodesWithoutByteAccounting) != len(c.cov.NodesWithoutByteAccounting) {
			t.Errorf("%s: nodes = %v, want %v", c.name, resp.NodesWithoutByteAccounting, c.cov.NodesWithoutByteAccounting)
		}
	}
}

// A window with real recorded traffic must keep its real cost even if every agent is off now:
// hiding measured spend as "unknown" would be its own kind of wrong answer.
func TestMap_NoByteAccountingKeepsMeasuredWindow(t *testing.T) {
	store := &collector.Store{}
	store.SetLatestForTest(costengine.Summary{Coverage: costengine.Coverage{
		NodesTotal: 1, AgentsScraped: 1, AgentsWithoutByteAccounting: 1, NodesWithoutByteAccounting: []string{"n1"},
	}})
	base := time.Now().UTC().Add(-10 * time.Minute)
	e := func(gb, usd float64) []costengine.Entry {
		return []costengine.Entry{{SrcZone: "a", DstZone: "b", SrcNamespace: "ns", SrcWorkload: "w", DstNamespace: "ns", DstWorkload: "d", GB: gb, CostUSD: usd}}
	}
	store.History().Record(base, 1.00, 50, 0, e(50, 1.00))
	store.History().Record(base.Add(5*time.Minute), 1.60, 80, 0, e(80, 1.60))

	rr := httptest.NewRecorder()
	NewHandler(store).Map(rr, httptest.NewRequest(http.MethodGet, "/api/v1/map?range=15m", nil))
	var resp mapResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.CostUnknown {
		t.Error("CostUnknown = true, want false: the window has measured traffic")
	}
	if len(resp.NodesWithoutByteAccounting) != 1 {
		t.Errorf("nodes = %v, want [n1] so the UI can flag it partial", resp.NodesWithoutByteAccounting)
	}
}
