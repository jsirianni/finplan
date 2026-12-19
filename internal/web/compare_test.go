package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"

	"github.com/google/jsonschema-go/jsonschema"
)

// Publish the exact schemas offered by tools/list. Render both examples
// through the REST handler, so the published responses cannot drift.
func compareSchemas(t *testing.T, op *operation) {
	t.Helper()
	type example struct {
		Summary string          `json:"summary"`
		Value   json.RawMessage `json:"value"`
	}
	type media struct {
		Schema   *jsonschema.Schema `json:"schema"`
		Examples map[string]example `json:"examples"`
	}
	type message struct {
		Required    bool              `json:"required,omitempty"`
		Description string            `json:"description"`
		Content     map[string]*media `json:"content"`
	}
	var request, response message
	if json.Unmarshal(op.RequestBody, &request) != nil || json.Unmarshal(op.Responses["200"], &response) != nil {
		t.Fatal("invalid comparison media")
	}
	in, out := request.Content["application/json"], response.Content["application/json"]
	in.Schema = compareSchema.Schema()
	out.Schema = mcpToolSchema[comparison]()
	out.Examples = map[string]example{}
	store := exampleScenarios()
	if len(in.Examples) != 2 {
		t.Fatal("expected two comparison examples")
	}
	for name, e := range in.Examples {
		res := compareREST(t, store, e.Value, 200)
		out.Examples[name] = example{e.Summary, res}
	}
	op.RequestBody = marshalCompare(t, request)
	op.Responses["200"] = marshalCompare(t, response)
}

func marshalCompare(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type scenarioStore struct {
	PlanStore
	first, second finance.Plan
}

func (s scenarioStore) Get(_ context.Context, id string) (finance.Plan, error) {
	if id != s.first.ID {
		return finance.Plan{}, storage.ErrNotFound
	}
	return s.first, nil
}
func (s scenarioStore) GetPair(_ context.Context, first, second string) (finance.Plan, finance.Plan, error) {
	if first != s.first.ID || second != s.second.ID {
		return finance.Plan{}, finance.Plan{}, storage.ErrNotFound
	}
	return s.first, s.second, nil
}

func exampleScenarios() scenarioStore {
	p := finance.Default(2026)
	p.ID, p.Revision, p.LifeAge, p.Inflation = "P3W5Q4", 11, 67, 0
	p.People = []finance.Person{{Age: 64, FIAge: 65, RetirementAge: 66}}
	p.Spending, p.FISpending, p.RetirementSpending = 6_000_000, 4_000_000, 3_000_000
	p.Assets = []finance.Asset{{Name: "Cash", Type: "cash", Start: 2026, Amount: 20_000_000}}
	q := p
	q.ID, q.Revision, q.LifeAge = "A7H2K6", 7, 68
	return scenarioStore{first: p, second: q}
}

func compareREST(t *testing.T, store PlanStore, raw []byte, status int) []byte {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), "POST", base+"compare", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	compareHandler(store)(w, req)
	if w.Code != status || w.Body.Len() > 4096 {
		t.Fatalf("comparison returned %d, %d bytes, expected %d", w.Code, w.Body.Len(), status)
	}
	if status == 200 {
		var value any
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if err := resolvedSchema(mcpToolSchema[comparison]()).Validate(value); err != nil {
			t.Fatal(err)
		}
	}
	return w.Body.Bytes()
}

func TestCompareExamples(t *testing.T) {
	var ops map[string]operation
	readSource(t, "openapi/compare.json", &ops)
	op := ops["POST "+base+"compare"]
	compareSchemas(t, &op)
	var response struct {
		Content map[string]struct {
			Examples map[string]struct{ Value comparison }
		}
	}
	if err := json.Unmarshal(op.Responses["200"], &response); err != nil {
		t.Fatal(err)
	}
	examples := response.Content["application/json"].Examples
	a, b := examples["temporary"].Value, examples["saved"].Value
	if a.Baseline.EndingWorth != 7_000_000 || a.Alternative.EndingWorth != 6_500_000 || *a.Differences.EndingWorth != -500_000 || *a.Differences.RetirementWorth != -500_000 {
		t.Fatal("incorrect temporary comparison example")
	}
	want := &commonClose{Year: 2028, Baseline: new(int64(7_000_000)), Alternative: new(int64(7_000_000)), Delta: new(int64(0))}
	if b.Baseline.EndingWorth != 7_000_000 || b.Alternative.EndingWorth != 4_000_000 || b.Differences.EndingWorth != nil || b.Differences.EndingReason != "different_ending_years" || !reflect.DeepEqual(b.LastCommonClose, want) {
		t.Fatal("incorrect saved comparison example")
	}
}

func TestCompareInvalidSchema(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("invalid schema should prevent startup")
		}
	}()
	resolvedSchema(&jsonschema.Schema{Pattern: "["})
}

// Recalculate from independent inputs using the ordinary projectPlan path.
func checkScenario(t *testing.T, s scenario, p finance.Plan, mode string, applied *spendingDeltas) finance.Projection {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), "POST", base+"project?real="+map[string]string{"real": "true", "nominal": "false"}[mode], nil)
	result, err := project(req, p)
	if err != nil {
		t.Fatal(err)
	}
	out := result.(finance.Projection)
	sum := out.Summary
	if s.PlanID != p.ID || s.Revision != p.Revision || s.Mode != mode || s.StartYear != p.Year || s.EndYear != p.Year+p.LifeAge-p.People[0].Age || s.EndingCloseYear != s.EndYear-1 || s.Inflation != p.Inflation || s.StartAge != p.People[0].Age ||
		s.FIEnabled != p.FIEnabled || s.Spending.Accumulation != p.Spending || s.Spending.Retirement != p.RetirementSpending || !reflect.DeepEqual(s.Applied, applied) {
		t.Fatal("incorrect source, dates or applied assumptions")
	}
	if p.FIEnabled {
		if s.FIStartYear != p.Year+p.People[0].FIAge-s.StartAge || *s.Spending.FI != p.FISpending {
			t.Fatal("incorrect FI assumptions")
		}
	} else if s.Spending.FI != nil || s.FIStartYear != 0 {
		t.Fatal("inactive FI inputs disclosed")
	}
	if s.EndingWorth != sum.EndingWorth || s.FIYear != sum.FIYear || s.FIAge != sum.FIAge || s.ShortfallYear != sum.ShortfallYear || s.FIReady != out.Rows[0].FI || s.Progress != sum.Progress {
		t.Fatal("inconsistent with ordinary projection")
	}
	if p.People[0].RetirementAge <= p.LifeAge {
		if *s.RetirementWorth != sum.RetirementWorth {
			t.Fatal("incorrect retirement worth")
		}
	} else if s.RetirementWorth != nil || s.RetirementTiming != "outside_horizon" || s.RetirementBalanceYear != 0 {
		t.Fatal("manufactured a retirement balance")
	}
	return out
}

func TestCompareScenarios(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { testCompareScenarios(t, toolDB(t)) })
	t.Run("postgres", func(t *testing.T) {
		db, err := storage.OpenPostgres(pgtest.URL(t))
		if err != nil {
			t.Fatal(err)
		}
		defer testutil.Close(t, db)
		testCompareScenarios(t, db)
	})
}

func testCompareScenarios(t *testing.T, db *storage.Store) {
	t.Helper()
	ctx := t.Context()
	other, err := db.ForIdentity(ctx, "test", "test", "other")
	if err != nil {
		t.Fatal(err)
	}
	foreign := savedMCPPlan(t, other, true)
	// Fill the quota with two identically named plans plus the initial plan.
	db = db.WithLimits(storage.Limits{Plans: 3, Keys: 1})
	p := savedMCPPlan(t, db, true)
	q := savedMCPPlan(t, db, false)
	q.Inflation, q.LifeAge = 200, q.LifeAge+1
	q, err = db.Save(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	first, second := savedScenario{p.ID, p.Revision}, savedScenario{q.ID, q.Revision}
	cs := toolSession(t, db)
	state := func() any {
		ctx := t.Context()
		owner := snapshotOwner(t, db)
		history := map[string][]storage.RevisionDetail{}
		for _, plan := range owner.list {
			page, err := db.RevisionPage(ctx, plan.ID, 0)
			if err != nil || page.NextBefore != nil || len(page.Items) != int(plan.Revision) {
				t.Fatal("unexpected history")
			}
			for _, item := range page.Items {
				detail, err := db.GetRevision(ctx, plan.ID, item.Revision)
				if err != nil {
					t.Fatal(err)
				}
				history[plan.ID] = append(history[plan.ID], detail)
			}
		}
		return []any{owner, history, snapshotOwner(t, other)}
	}
	before := state()
	check := func(in compareInput, base, alt finance.Plan) comparison {
		t.Helper()
		var got comparison
		body := compareREST(t, db, marshalCompare(t, in), 200)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(body, []byte("Private")) || bytes.Contains(body, []byte(p.Name)) || bytes.Contains(body, []byte("Rows")) {
			t.Fatal("sensitive financial details disclosed")
		}
		viaMCP := callTypedTool[comparison](t, cs, "compare_scenarios", in)
		if !reflect.DeepEqual(viaMCP, got) {
			t.Fatal("MCP result differs from REST")
		}
		left := checkScenario(t, got.Baseline, base, in.Mode, nil)
		right := checkScenario(t, got.Alternative, alt, in.Mode, in.Deltas)
		if *got.Differences.RetirementWorth != right.Summary.RetirementWorth-left.Summary.RetirementWorth || *got.Differences.Progress != right.Summary.Progress-left.Summary.Progress {
			t.Fatal("incorrect signed retirement or progress difference")
		}
		if base.LifeAge == alt.LifeAge {
			if got.LastCommonClose != nil || *got.Differences.EndingWorth != right.Summary.EndingWorth-left.Summary.EndingWorth {
				t.Fatal("incorrect signed ending difference")
			}
		} else {
			c := got.LastCommonClose
			if got.Differences.EndingWorth != nil || c.Year != 2033 || *c.Baseline != left.Summary.EndingWorth || *c.Alternative != right.Rows[8].NetWorth || *c.Delta != right.Rows[8].NetWorth-left.Summary.EndingWorth {
				t.Fatal("incorrect common close")
			}
		}
		return got
	}
	for _, mode := range []string{"nominal", "real"} {
		check(compareInput{Baseline: first, Mode: mode, Alternative: &second}, p, q)
		same := check(compareInput{Baseline: first, Mode: mode, Alternative: &first}, p, p)
		if !reflect.DeepEqual(same.Baseline, same.Alternative) || *same.Differences.EndingWorth != 0 {
			t.Fatal("identical projections differ")
		}
		alt := p
		alt.Spending += 500_000
		d := &spendingDeltas{Accumulation: new(int64(500_000))}
		got := check(compareInput{Baseline: first, Mode: mode, Deltas: d}, p, alt)
		if *got.Differences.EndingWorth >= 0 {
			t.Fatal("wrong sign after increasing spending")
		}
		d = &spendingDeltas{Accumulation: new(int64(-500_000)), FI: new(int64(-100_000)), Retirement: new(int64(0))}
		alt = p
		alt.Spending -= 500_000
		alt.FISpending -= 100_000
		got = check(compareInput{Baseline: first, Mode: mode, Deltas: d}, p, alt)
		if *got.Differences.EndingWorth <= 0 {
			t.Fatal("wrong sign after reducing spending")
		}
	}
	reject := func(in compareInput, status int, reason string) {
		t.Helper()
		compareREST(t, db, marshalCompare(t, in), status)
		if msg := rejectedTool(t, cs, "compare_scenarios", in); !strings.Contains(msg, reason) || !mcpSafeToolError(msg) {
			t.Fatal("missing safe error guidance")
		}
	}
	for _, id := range []string{"missing", foreign.ID} {
		unavailable := savedScenario{id, 1}
		reject(compareInput{Baseline: unavailable, Mode: "real", Alternative: &second}, 404, "not found")
		reject(compareInput{Baseline: first, Mode: "real", Alternative: &unavailable}, 404, "not found")
	}
	stale := savedScenario{p.ID, p.Revision - 1}
	reject(compareInput{Baseline: stale, Mode: "nominal", Alternative: &second}, 409, "revision changed")
	reject(compareInput{Baseline: second, Mode: "nominal", Alternative: &stale}, 409, "revision changed")
	reject(compareInput{Baseline: second, Mode: "nominal", Deltas: &spendingDeltas{FI: new(int64(0))}}, 400, "disabled")
	for _, delta := range []int64{-p.Spending - 1, finance.MaxMoney - p.Spending + 1, finance.MaxMoney - p.Spending} {
		reject(compareInput{Baseline: first, Mode: "real", Deltas: &spendingDeltas{Accumulation: &delta}}, 400, "Invalid financial")
	}
	if !reflect.DeepEqual(state(), before) {
		t.Fatal("comparison altered saved plans, history, count, preferences or selection")
	}

	// Save after the database snapshot but before projection starts.
	// Both calculations must still refer to the requested revisions.
	in := compareInput{Baseline: first, Alternative: &second, Mode: "real"}
	read := editAfterRead{PlanStore: db}
	out, err := comparePlans(ctx, read, in)
	if err != nil {
		t.Fatal(err)
	}
	checkScenario(t, out.Baseline, p, in.Mode, nil)
	checkScenario(t, out.Alternative, q, in.Mode, nil)
	reject(in, 409, "revision changed")
}

type editAfterRead struct{ PlanStore }

func (s editAfterRead) GetPair(ctx context.Context, first, second string) (finance.Plan, finance.Plan, error) {
	a, b, err := s.PlanStore.GetPair(ctx, first, second)
	if err != nil {
		return a, b, err
	}
	updated := b
	updated.Spending += 1_000_000
	_, err = s.SaveRevision(ctx, updated, storage.SavePlan, 0)
	return a, b, err
}

func compareProjected(t *testing.T, a, b finance.Plan, mode string) comparison {
	t.Helper()
	store := scenarioStore{first: a, second: b}
	in := compareInput{Baseline: savedScenario{a.ID, a.Revision}, Alternative: &savedScenario{b.ID, b.Revision}, Mode: mode}
	var result comparison
	if err := json.Unmarshal(compareREST(t, store, marshalCompare(t, in), 200), &result); err != nil {
		t.Fatal(err)
	}
	checkScenario(t, result.Baseline, a, mode, nil)
	checkScenario(t, result.Alternative, b, mode, nil)
	return result
}

func TestCompareDatesAndDollarBasis(t *testing.T) {
	// Both retire in 2028, both cover the 2028 close. One plan has
	// already had a year of spending when the other opens.
	a, b := exampleScenarios().first, exampleScenarios().second
	b.Year, b.Assets[0].Start, b.People[0].Age, b.LifeAge = 2027, 2027, 65, 67
	nominal := compareProjected(t, a, b, "nominal")
	d := nominal.Differences
	if *d.RetirementWorth != 6_000_000 || *d.EndingWorth != 6_000_000 || *d.FIAge != 1 || *d.FIYear != 1 || d.Progress != nil || d.ProgressReason != "different_opening_years" {
		t.Fatal("misaligned nominal comparison")
	}
	d = compareProjected(t, a, b, "real").Differences
	if d.RetirementWorth != nil || d.EndingWorth != nil || d.RetirementReason != "different_purchasing_power_years" || d.EndingReason != d.RetirementReason {
		t.Fatal("mixed purchasing-power bases")
	}
	b.LifeAge++
	c := compareProjected(t, b, a, "real").LastCommonClose
	if c.Year != 2028 || *c.Baseline != 13_000_000 || *c.Alternative != 7_000_000 || c.Delta != nil || c.Reason != "different_purchasing_power_years" {
		t.Fatal("common close lost individual values or mixed bases")
	}
	c = compareProjected(t, b, a, "nominal").LastCommonClose
	if *c.Delta != -6_000_000 || c.Reason != "" {
		t.Fatal("did not align by calendar year")
	}
	b.Year, b.Assets[0].Start = 2029, 2029
	c = compareProjected(t, a, b, "nominal").LastCommonClose
	if !reflect.DeepEqual(c, &commonClose{Reason: "no_common_close"}) {
		t.Fatal("mistook a later opening for a common close")
	}
	// Retirement at the horizon uses the final close. Another plan
	// retiring at that year's opening uses a different balance.
	b = exampleScenarios().second
	b.People[0].RetirementAge, b.LifeAge = 67, 67
	r := compareProjected(t, a, b, "nominal")
	if r.Alternative.RetirementBalanceYear != 2028 || r.Alternative.RetirementTiming != "close" || r.Baseline.RetirementBalanceYear != 2028 || r.Baseline.RetirementTiming != "opening" || r.Differences.RetirementWorth != nil || r.Differences.RetirementReason != "different_retirement_dates" {
		t.Fatal("mixed opening and closing snapshots")
	}
	b.People[0].RetirementAge = 68
	d = compareProjected(t, a, b, "real").Differences
	if d.RetirementWorth != nil || d.RetirementReason != "outside_horizon" {
		t.Fatal("retirement beyond horizon")
	}
	b.FIEnabled, b.People[0].RetirementAge = false, 60
	r = compareProjected(t, a, b, "nominal")
	if r.Alternative.RetirementBalanceYear != 2026 || *r.Alternative.RetirementWorth != 20_000_000 || r.Differences.RetirementWorth != nil {
		t.Fatal("already retired should use opening balance")
	}
}

func TestCompareMilestonesAndZero(t *testing.T) {
	a := finance.Default(2026)
	a.ID, a.Revision, a.FIEnabled, a.LifeAge = "a", 1, false, 33
	a.People[0].RetirementAge = 33
	b := a
	b.ID, b.Spending, b.RetirementSpending = "b", 100, 100
	r := compareProjected(t, a, b, "nominal")
	d := r.Differences
	if *r.Baseline.RetirementWorth != 0 || r.Baseline.EndingWorth != 0 || *d.RetirementWorth != -100 || *d.EndingWorth != -100 ||
		d.FIStatus != "lost" || d.FIYear != nil || d.FIAge != nil || d.ShortfallStatus != "newly_reached" || d.ShortfallYear != nil {
		t.Fatal("misreported a zero balance, lost FI or new shortfall")
	}
	d = compareProjected(t, b, a, "nominal").Differences
	if d.FIStatus != "newly_reached" || d.ShortfallStatus != "lost" || *d.EndingWorth != 100 {
		t.Fatal("reversed milestone statuses")
	}
	d = compareProjected(t, a, a, "real").Differences
	if d.FIStatus != "both" || *d.FIYear != 0 || *d.FIAge != 0 || d.ShortfallStatus != "neither" || d.ShortfallYear != nil || *d.RetirementWorth != 0 {
		t.Fatal("omitted legitimate zero differences")
	}
	d = compareProjected(t, b, b, "real").Differences
	if d.FIStatus != "neither" || d.FIYear != nil || d.FIAge != nil || d.ShortfallStatus != "both" || *d.ShortfallYear != 0 {
		t.Fatal("absent milestones must have no year or age")
	}
	// The signed delta may exceed the limit on each individual balance.
	a.Assets[0].Amount, a.Assets[0].Return = finance.MaxMoney, 0
	b.Assets = nil
	b.Spending, b.RetirementSpending = finance.MaxMoney, 0
	d = compareProjected(t, b, a, "nominal").Differences
	if *d.EndingWorth != 2*finance.MaxMoney {
		t.Fatal("clamped a valid signed difference")
	}
}

func TestCompareRequestValidation(t *testing.T) {
	cs := toolSession(t, toolDB(t))
	const baseline = `"baseline":{"plan_id":"P3W5Q4","revision":11}`
	const saved = `"alternative":{"plan_id":"A7H2K6","revision":7}`
	const mode = `"mode":"nominal"`
	const delta = `"annual_spending_delta_cents":`
	for _, fields := range []string{
		baseline + "," + mode, baseline + "," + saved, saved + "," + mode,
		baseline + "," + saved + "," + mode + "," + delta + `{"accumulation":0}`,
		baseline + "," + saved + `,"mode":"invalid"`,
		baseline + "," + mode + `,"alternative":{"plan_id":"other"}`,
		baseline + "," + mode + `,"alternative":{"plan_id":"a/b","revision":1}`,
		baseline + "," + mode + `,"alternative":{"plan_id":"abc","revision":0}`,
		baseline + "," + mode + `,"alternative":null`,
		baseline + "," + mode + `,"Alternative":{"plan_id":"abc","revision":2}`,
		baseline + "," + mode + `,"changes":{"Spending":100}`,
		baseline + "," + mode + "," + delta + `null`,
		baseline + "," + mode + "," + delta + `{}`,
		baseline + "," + mode + "," + delta + `{"fi":null}`,
		baseline + "," + mode + "," + delta + `{"accumulation":1.5}`,
		baseline + "," + mode + "," + delta + `{"retirement":1000000000000001}`,
		baseline + "," + mode + "," + delta + `{"fi":-1000000000000001}`,
		baseline + "," + mode + "," + delta + `{"retirement":{"set":100}}`,
	} {
		raw := json.RawMessage("{" + fields + "}")
		compareREST(t, nil, raw, 400)
		rejectedTool(t, cs, "compare_scenarios", raw)
	}
	for _, fields := range []string{
		baseline + "," + mode + "," + mode + "," + saved,
		baseline + "," + mode + "," + delta + `{"fi":1,"\u0066i":0}`,
		baseline + "," + mode + "," + saved + strings.Repeat(" ", 4096),
		baseline + "," + mode + `,"alternative":{"plan_id":"abc","revision":9223372036854775808}`,
	} {
		compareREST(t, nil, []byte("{"+fields+"}"), 400)
	}
}

func TestCompareBodyLimit(t *testing.T) {
	input := `{"baseline":{"plan_id":"P3W5Q4","revision":11},"mode":"nominal","alternative":{"plan_id":"A7H2K6","revision":7}}`
	for _, size := range []int{4096, 4097} {
		pad := strings.Repeat(" ", size-len(input))
		for _, data := range []string{pad + input, input + pad} {
			for _, chunked := range []bool{false, true} {
				r := projectionRequest(t.Context(), "POST", "compare", []byte(data))
				if chunked {
					r.ContentLength, r.TransferEncoding = -1, []string{"chunked"}
				}
				// A lookup on rejection would panic with the nil store.
				var store PlanStore
				want := 400
				if size == 4096 {
					store, want = exampleScenarios(), 200
				}
				w := httptest.NewRecorder()
				compareHandler(store)(w, r)
				if w.Code != want || len(projectionSlots) != 0 {
					t.Fatalf("%d bytes (chunked %t): status %d, occupied slots %d", size, chunked, w.Code, len(projectionSlots))
				}
			}
		}
	}
}

func TestCompareWireIntegers(t *testing.T) {
	h := mcpHost(t)
	file := filepath.Join(t.TempDir(), "comparison.db")
	db, err := storage.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	h.store = db
	owner, token := mcpToken(t, h, "alice", analysisGrants)
	p := savedMCPPlan(t, owner, true)
	// This odd revision would round down if decoded through float64.
	const revision = 1<<53 + 1
	raw, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, raw)
	if _, err = raw.ExecContext(t.Context(), "UPDATE plans SET revision=$1 WHERE id=$2", revision, p.ID); err != nil {
		t.Fatal(err)
	}
	request := func(rev, amount string) string {
		return `{"baseline":{"plan_id":"` + p.ID + `","revision":` + rev + `},"mode":"nominal","annual_spending_delta_cents":{"accumulation":` + amount + `}}`
	}
	call := func(args string) *httptest.ResponseRecorder {
		return mcpWire(t.Context(), h, token, toolEnvelope("compare_scenarios", args))
	}
	for _, value := range []string{"5e5", "500000.0", "1.5", "1.0", "9223372036854775808"} {
		for _, args := range []string{request("9007199254740993", value), request(value, "500000")} {
			compareREST(t, owner, []byte(args), 400)
			requireOAuthStatus(t, call(args), 200, `"code":-32602`)
		}
	}
	stale := request("9007199254740992", "500000")
	compareREST(t, owner, []byte(stale), 409)
	requireOAuthStatus(t, call(stale), 200, "Saved revision changed")
	valid := request("9007199254740993", "500000")
	var rest comparison
	var wire struct {
		Result struct{ StructuredContent comparison }
	}
	if json.Unmarshal(compareREST(t, owner, []byte(valid), 200), &rest) != nil ||
		json.Unmarshal(call(valid).Body.Bytes(), &wire) != nil || rest.Baseline.Revision != revision ||
		rest.Alternative.Revision != revision || !reflect.DeepEqual(wire.Result.StructuredContent, rest) {
		t.Fatal("comparison lost revision precision or differed across transports")
	}
}

// Cancel during one of the projection loops without timing a sleep against it.
type comparisonCheckpoints struct {
	context.Context
	remaining int
	cancel    context.CancelFunc
}

func (c *comparisonCheckpoints) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestCompareCancellation(t *testing.T) {
	store := exampleScenarios()
	in := compareInput{Baseline: savedScenario{"P3W5Q4", 11}, Mode: "nominal", Alternative: &savedScenario{"A7H2K6", 7}}
	// The first three-year projection checks once on entry, three times
	// during the year loop and four times during FI discounting.
	for _, checkpoint := range []int{2, 10} {
		ctx, cancel := context.WithCancel(t.Context())
		c := &comparisonCheckpoints{ctx, checkpoint, cancel}
		got, err := comparePlans(c, store, in)
		cancel()
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(got, comparison{}) {
			t.Fatal("returned a canceled or partial comparison")
		}
	}
}

func TestMCPCompareAdmission(t *testing.T) {
	h := mcpHost(t)
	owner, token := mcpToken(t, h, "alice", analysisGrants)
	_, denied := mcpToken(t, h, "bob", storage.PlansRead)
	p := savedMCPPlan(t, owner, true)
	in := compareInput{Baseline: savedScenario{p.ID, p.Revision}, Mode: "real", Deltas: &spendingDeltas{Accumulation: new(int64(500_000))}}
	data := marshalCompare(t, in)
	wire := toolEnvelope("compare_scenarios", string(data))
	before := snapshotOwner(t, owner)
	func() {
		for range cap(projectionSlots) - 1 {
			projectionSlots <- struct{}{}
			defer func() { <-projectionSlots }()
		}
		// Both calculations must complete with only one available slot.
		compareREST(t, owner, data, 200)
		requireOAuthStatus(t, mcpWire(t.Context(), h, token, wire), 200, "ending_worth_delta_cents")
		projectionSlots <- struct{}{}
		defer func() { <-projectionSlots }()
		w := httptest.NewRecorder()
		compareHandler(nil)(w, projectionRequest(t.Context(), "POST", "compare", data))
		for _, res := range []*httptest.ResponseRecorder{w, mcpWire(t.Context(), h, token, wire)} {
			if res.Code != 503 || res.Header().Get("Retry-After") != "1" {
				t.Fatal("missing comparison overload guidance")
			}
		}
		requireOAuthStatus(t, mcpWire(t.Context(), h, denied, wire), 403, "")
	}()
	compareREST(t, owner, data, 200)
	requireOAuthStatus(t, mcpWire(t.Context(), h, token, wire), 200, "ending_worth_delta_cents")
	events, _, err := owner.MCPHistory(t.Context(), "")
	if err != nil || len(events) != 3 {
		t.Fatal("missing MCP comparison activity")
	}
	for i, outcome := range []string{"success", "failed", "success"} {
		if events[i].Tool != "compare_scenarios" || events[i].Outcome != outcome || events[i].ID != events[0].ID {
			t.Fatal("wrong comparison activity")
		}
	}
	if len(projectionSlots) != 0 || !reflect.DeepEqual(snapshotOwner(t, owner), before) {
		t.Fatal("comparison leaked capacity or changed saved state")
	}
}
