package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/pgtest"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestTargetedEdits(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		db, err := storage.Open(":memory:")
		testTargetedEdits(t, db, err)
	})
	t.Run("postgres", func(t *testing.T) {
		db, err := storage.OpenPostgres(pgtest.URL(t))
		testTargetedEdits(t, db, err)
	})
}

func testTargetedEdits(t *testing.T, db *storage.Store, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx := t.Context()
	u, _ := url.Parse(origin)
	anon := client{t: t, handler: Hosted(db, *u, time.Hour, fixture{"https://id.example/login"})}
	c := anon.login("alice")
	key := issueWith(t, c, "Editor", []string{"plans:read", "plans:write"})
	owner, err := db.ForIdentity(ctx, "fixture", "test", "alice")
	if err != nil {
		t.Fatal(err)
	}
	var p finance.Plan
	c.api("POST", "plans", map[string]string{"Name": "Test"}, 200, &p)
	path := "plans/" + p.ID
	p.Year, p.LifeAge = 2027, 86
	p.People = append(p.People, finance.Person{Age: 33, FIAge: 50, RetirementAge: 60, Income: 3500000, Growth: 200, FIIncome: 4000, RetirementIncome: 5000})
	p.Spending, p.FISpending, p.RetirementSpending = 400000, 500000, 600000
	p.Assets = []finance.Asset{{Name: "Duplicate", Type: "equity", Amount: 1100000, Start: 2027, Return: 300}}
	p.Liabilities = []finance.Liability{{Name: "Duplicate", Type: "expense", Amount: 7000, Start: 2029, Duration: 1, Rate: 50}}
	c.api("PUT", path, p, 200, &p)
	var other finance.Plan
	c.api("POST", "plans", map[string]string{"Name": "Selected"}, 200, &other)
	prefs := storage.Preferences{Selected: other.ID, Theme: "dark", Real: true}
	c.api("PUT", "preferences", prefs, 200, nil)
	check := func() {
		t.Helper()
		d, err := owner.GetRevision(ctx, p.ID, p.Revision)
		if err != nil || !reflect.DeepEqual(d.Current, p) || !reflect.DeepEqual(d.Historical, p) {
			t.Fatalf("unexpected inputs or snapshot at revision %d: %v", p.Revision, err)
		}
		got, err := owner.Preferences(ctx)
		if err != nil || got != prefs {
			t.Fatal("edit changed preferences", err)
		}
	}
	type fields = map[string]any
	edit := func(method, suffix string, request, result fields) {
		t.Helper()
		request["Revision"] = p.Revision
		req := bearerRequest(t.Context(), method, base+path+suffix, key.Secret, request)
		var got map[string]json.RawMessage
		checkBearer(t, c.handler, req, 200, &got)
		p.Revision++
		result["Revision"] = p.Revision
		want, _ := json.Marshal(result)
		actual, _ := json.Marshal(got)
		if !bytes.Equal(actual, want) {
			t.Fatalf("%s %s got %s want %s", method, suffix, actual, want)
		}
		check()
		page, err := owner.RevisionPage(ctx, p.ID, 0)
		if err != nil || len(page.Items) < 2 || page.Items[0].Revision != p.Revision || page.Items[1].Revision != p.Revision-1 ||
			page.Items[0].Source != "apiKey" || page.Items[0].KeyID == nil || *page.Items[0].KeyID != key.ID {
			t.Fatal("expected one attributable revision per edit", err)
		}
		// Replay with the original revision, even after removal changed the indices.
		checkBearer(t, c.handler, bearerRequest(t.Context(), method, base+path+suffix, key.Secret, request), 409, nil)
		check()
	}

	a := finance.Asset{Name: "Duplicate", Type: "cash", Amount: 10000, Start: 2027, Return: 150}
	p.Assets = append(p.Assets, a)
	edit("POST", "/assets", fields{"Asset": a}, fields{"Position": 1, "Asset": a})
	l := finance.Liability{Name: "Duplicate", Type: "transfer", Amount: 90000, Start: 2028, Duration: 5, Rate: -100}
	p.Liabilities = append(p.Liabilities, l)
	edit("POST", "/liabilities", fields{"Liability": l}, fields{"Position": 1, "Liability": l})

	// The former last item takes position 1. Replaying either removal must
	// conflict even though the position and name still match.
	lastAsset, lastLiability := a, l
	lastAsset.Amount, lastLiability.Amount = 30000, 40000
	p.Assets = append(p.Assets, lastAsset)
	edit("POST", "/assets", fields{"Asset": lastAsset}, fields{"Position": 2, "Asset": lastAsset})
	p.Liabilities = append(p.Liabilities, lastLiability)
	edit("POST", "/liabilities", fields{"Liability": lastLiability}, fields{"Position": 2, "Liability": lastLiability})
	p.Assets = []finance.Asset{p.Assets[0], lastAsset}
	edit("POST", "/assets/1/remove", fields{}, fields{"Position": 1, "Asset": a})
	p.Liabilities = []finance.Liability{p.Liabilities[0], lastLiability}
	edit("POST", "/liabilities/1/remove", fields{}, fields{"Position": 1, "Liability": l})

	old := p.Revision
	slices.Reverse(p.Assets)
	slices.Reverse(p.Liabilities)
	slices.Reverse(p.People)
	c.api("PUT", path, p, 200, nil)
	p.Revision++
	c.api("PATCH", path+"/assets/1", fields{"Revision": old, "Asset": fields{"Amount": 200}}, 409, nil)
	c.api("POST", path+"/liabilities/1/remove", fields{"Revision": old}, 409, nil)
	c.api("PATCH", path+"/people/1/income", fields{"Revision": old, "Income": 0}, 409, nil)
	check()

	p.Assets[0].Amount, p.Assets[0].Return = 0, 0
	edit("PATCH", "/assets/0", fields{"Asset": fields{"Amount": 0, "Return": 0}}, fields{"Position": 0, "Asset": p.Assets[0]})
	p.Liabilities[0].Rate, p.Liabilities[0].Duration = 0, 4
	edit("PATCH", "/liabilities/0", fields{"Liability": fields{"Rate": 0, "Duration": 4}}, fields{"Position": 0, "Liability": p.Liabilities[0]})
	p.People[0].Income, p.People[0].Growth = 0, 0
	edit("PATCH", "/people/0/income", fields{"Income": 0, "Growth": 0}, fields{"Position": 0, "Person": p.People[0]})
	p.People[1].FIIncome, p.People[1].RetirementIncome = 50000, 140000
	edit("PATCH", "/people/1/income", fields{"FIIncome": 50000, "RetirementIncome": 140000}, fields{"Position": 1, "Person": p.People[1]})
	p.Assets[1].Name, p.Assets[1].Type, p.Assets[1].Start = "Fund", "bonds", 2028
	edit("PATCH", "/assets/1", fields{"Asset": fields{"Name": "Fund", "Type": "bonds", "Start": 2028}}, fields{"Position": 1, "Asset": p.Assets[1]})
	p.Liabilities[1].Type, p.Liabilities[1].Name, p.Liabilities[1].Start, p.Liabilities[1].Amount = "mortgage", "Home", 2030, 80000
	edit("PATCH", "/liabilities/1", fields{"Liability": fields{"Type": "mortgage", "Name": "Home", "Start": 2030, "Amount": 80000}}, fields{"Position": 1, "Liability": p.Liabilities[1]})
	p.Spending = 0
	edit("PATCH", "/spending", fields{"Spending": 0}, fields{"Spending": 0, "FISpending": p.FISpending, "RetirementSpending": p.RetirementSpending})
	a, l = p.Assets[0], p.Liabilities[0]
	p.Assets = p.Assets[1:]
	edit("POST", "/assets/0/remove", fields{}, fields{"Position": 0, "Asset": a})
	p.Liabilities = p.Liabilities[1:]
	edit("POST", "/liabilities/0/remove", fields{}, fields{"Position": 0, "Liability": l})
	// Browser sessions can also make targeted edits using the same view and origin.
	c.api("PATCH", path+"/spending", fields{"Revision": p.Revision, "RetirementSpending": 0, "FISpending": 0}, 200, nil)
	p.RetirementSpending, p.FISpending = 0, 0
	p.Revision++
	check()
	detail, err := owner.GetRevision(ctx, p.ID, p.Revision)
	if err != nil || detail.Metadata.Source != "browser" || detail.Metadata.KeyID != nil {
		t.Fatal("expected a hosted browser edit", err)
	}

	bob := anon.login("bob")
	foreign := issueWith(t, bob, "Editor", []string{"plans:read", "plans:write"})
	for _, id := range []string{p.ID, "missing"} {
		w := checkBearer(t, c.handler, bearerRequest(t.Context(), "POST", base+"plans/"+id+"/assets/0/remove", foreign.Secret, fields{"Revision": p.Revision}), 404, nil)
		if strings.TrimSpace(w.Body.String()) != `{"error":"plan not found"}` {
			t.Fatal("disclosed target plan")
		}
	}
	check()
	for _, competitor := range []string{"edit", "browser", "restore"} {
		t.Run(competitor, func(t *testing.T) { testEditRace(t, db, competitor) })
	}
}

// Ensure both requests finish projection and reach the same CAS before
// releasing either writer. An early revision check alone cannot pass this test.
type competingEdits struct {
	PlanStore
	ready   chan struct{}
	release chan struct{}
}

func (s competingEdits) SaveRevision(ctx context.Context, p finance.Plan, op storage.Operation, rev int64) (finance.Plan, error) {
	s.ready <- struct{}{}
	select {
	case <-s.release:
		return s.PlanStore.SaveRevision(ctx, p, op, rev)
	case <-ctx.Done():
		return finance.Plan{}, ctx.Err()
	}
}

func testEditRace(t *testing.T, db *storage.Store, competitor string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	original, err := db.Create(ctx, "Race")
	if err != nil {
		t.Fatal(err)
	}
	p := original
	p.Spending = 100
	p, err = db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	path := "http://localhost:8080" + base + "plans/" + p.ID
	cash := finance.Asset{Name: "Cash", Type: "cash", Amount: 10000, Start: p.Year}
	payload, _ := json.Marshal(map[string]any{"Revision": p.Revision, "Asset": cash})
	first := httptest.NewRequestWithContext(ctx, "POST", path+"/assets", bytes.NewReader(payload))
	var second *http.Request
	a, b := p, p
	a.Assets = append(slices.Clone(a.Assets), cash)
	switch competitor {
	case "edit":
		second = httptest.NewRequestWithContext(ctx, "POST", path+"/assets", bytes.NewReader(payload))
		b = a
	case "browser":
		b.Spending = 300
		raw, _ := json.Marshal(b)
		second = httptest.NewRequestWithContext(ctx, "PUT", path, bytes.NewReader(raw))
	case "restore":
		b = original
		second = httptest.NewRequestWithContext(ctx, "POST", path+"/revisions/1/restore", strings.NewReader(`{"Revision":2}`))
	}
	store := competingEdits{db, make(chan struct{}, 2), make(chan struct{})}
	handler := New(store, 8080)
	status := [2]int{}
	var wg sync.WaitGroup
	defer wg.Wait()
	for i, req := range []*http.Request{first, second} {
		wg.Go(func() {
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			status[i] = w.Code
		})
	}
	for range 2 {
		select {
		case <-store.ready:
		case <-ctx.Done():
			t.Fatal("both candidates did not reach the commit")
		}
	}
	close(store.release)
	wg.Wait()
	want := a
	if status == [2]int{409, 200} {
		want = b
	} else if status != [2]int{200, 409} {
		t.Fatalf("expected one commit and one conflict, got %v", status)
	}
	want.Revision = p.Revision + 1
	d, err := db.GetRevision(ctx, p.ID, want.Revision)
	if err != nil || !reflect.DeepEqual(d.Current, want) || !reflect.DeepEqual(d.Historical, want) {
		t.Fatal("race corrupted plan or snapshot", err)
	}
	page, err := db.RevisionPage(ctx, p.ID, 0)
	if err != nil || len(page.Items) != 3 {
		t.Fatal("expected original, setup, and exactly one winning revision", err)
	}
}

func TestEditValidation(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx := t.Context()
	p, err := db.Create(ctx, "Synthetic")
	if err != nil {
		t.Fatal(err)
	}
	p.Year, p.Assets[0].Start = 2027, 2027
	p.Liabilities = []finance.Liability{{Name: "Loan", Type: "loan", Duration: 2, Start: 2027}}
	p, err = db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	app := New(db, 8080)
	path := "plans/" + p.ID + "/"
	reject := func(method, suffix, data string) {
		t.Helper()
		w := httptest.NewRecorder()
		app.ServeHTTP(w, projectionRequest(ctx, method, path+suffix, []byte(data)))
		if w.Code != 400 {
			t.Errorf("%s %s %.120s accepted or wrong status %d", method, suffix, data, w.Code)
		}
	}
	for _, data := range []string{
		`{}`, `[]`, `null`, `{`, `{"Revision":2}`, `{"Spending":0}`,
		`{"Revision":0,"Spending":0}`, `{"Revision":-1,"Spending":0}`,
		`{"Revision":null,"Spending":0}`, `{"Revision":"2","Spending":0}`,
		`{"Revision":2,"Revision":2,"Spending":0}`, `{"revision":2,"Spending":0}`,
		`{"Revision":2,"Spending":0,"ID":"forbidden"}`, `{"Revision":2,"Spending":0,"Name":"forbidden"}`,
		`{"Revision":2,"Spending":0,"FIEnabled":false}`, `{"Revision":2,"Spending":0} {}`,
		`{"Revision":2,"Spending":0,"spending":1}`, `{"Revision":2,"Spending":1,"Spending":2}`,
		`{"Revision":2,"Spending":null}`, `{"Revision":2,"Spending":-1}`,
		`{"Revision":2,"Spending":2.1}`, `{"Revision":2,"Spending":1e3}`,
		`{"Revision":2,"Spending":true}`, `{"Revision":2,"Spending":1000000000000001}`,
		`{"Revision":2,"Spending":9223372036854775808}`, strings.Repeat(" ", 1<<20) + `{"Revision":2,"Spending":4}`,
	} {
		reject("PATCH", "spending", data)
	}
	reject("PATCH", "spending?x=y", `{"Revision":2,"Spending":20}`)
	reject("PATCH", "spending?", `{"Revision":2,"Spending":20}`)
	reject("POST", "assets", `{"Revision":2,"Asset":{"Name":"A","Start":2027,"Type":"cash","Amount":0}}`)
	reject("POST", "liabilities", `{"Revision":2,"Liability":{"Name":"B","Start":2027,"Type":"expense","Amount":0,"Duration":1}}`)
	reject("POST", "assets/0/remove", `{"Revision":2,"Position":1}`)
	reject("POST", "liabilities/0/remove", `{"Revision":2,"Liability":null}`)
	for _, patch := range []string{`{}`, `null`, `[]`, `{"Amount":null}`, `{"Amount":1,"\u0041mount":2}`, `{"name":"x"}`, `{"ID":"x"}`,
		`{"Type":"loan"}`, `{"Start":2026}`, `{"Return":10001}`, `{"Name":" "}`, `{"Name":"` + "\xff" + `"}`,
		// The last change passes input validation but makes the FI discount invalid.
		`{"Return":-10000}`,
	} {
		reject("PATCH", "assets/0", `{"Revision":2,"Asset":`+patch+`}`)
	}
	for _, patch := range []string{`{}`, `{"Rate":null}`, `{"Rate":-1}`, `{"Duration":0}`, `{"Type":"cash"}`, `{"Start":99999}`} {
		reject("PATCH", "liabilities/0", `{"Revision":2,"Liability":`+patch+`}`)
	}
	for _, data := range []string{`{"Revision":2}`, `{"Revision":2,"Age":34}`, `{"Revision":2,"Growth":10001}`, `{"Revision":2,"FIIncome":null}`} {
		reject("PATCH", "people/0/income", data)
	}
	for _, position := range []string{"-1", "1", "00", "-0", "+0", "0.0", "x", "99999999999999999999"} {
		reject("PATCH", "assets/"+position, `{"Revision":2,"Asset":{"Amount":0}}`)
		reject("PATCH", "liabilities/"+position, `{"Revision":2,"Liability":{"Rate":0}}`)
		reject("POST", "assets/"+position+"/remove", `{"Revision":2}`)
		reject("POST", "liabilities/"+position+"/remove", `{"Revision":2}`)
		reject("PATCH", "people/"+position+"/income", `{"Revision":2,"Income":0}`)
	}
	if !errors.Is(new(editResult).apply(&p, storage.SavePlan, "", nil), errEdit) {
		t.Fatal("unexpected operation permitted")
	}
	check := func() {
		t.Helper()
		d, err := db.GetRevision(ctx, p.ID, p.Revision)
		if err != nil || !reflect.DeepEqual(d.Current, p) || !reflect.DeepEqual(d.Historical, p) {
			t.Fatalf("failed edit modified revision %d", p.Revision)
		}
		page, err := db.RevisionPage(ctx, p.ID, 0)
		if err != nil || int64(len(page.Items)) != p.Revision {
			t.Fatal("failed edit modified history", err)
		}
	}
	check()

	p.FIEnabled = false
	p.Assets = slices.Repeat(p.Assets, 256)
	p.Liabilities = slices.Repeat(p.Liabilities, 256)
	p, err = db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	reject("PATCH", "spending", `{"Revision":3,"FISpending":-1}`)
	reject("PATCH", "people/0/income", `{"Revision":3,"FIIncome":1000000000000001}`)
	reject("POST", "assets", `{"Revision":3,"Asset":{"Name":"x","Type":"cash","Start":2027,"Amount":0,"Return":0}}`)
	reject("POST", "liabilities", `{"Revision":3,"Liability":{"Name":"x","Type":"loan","Start":2027,"Duration":1,"Rate":0,"Amount":0}}`)
	check()
	// An inactive State is opaque. A narrow edit can exceed the complete
	// document limit even with a small request and short collections.
	p.Assets, p.Liabilities = p.Assets[:1], p.Liabilities[:1]
	largest := p
	largest.Name, largest.Revision = strings.Repeat("&", finance.MaxNameBytes), math.MaxInt64
	b, _ := json.Marshal(largest)
	p.State = strings.Repeat("x", storage.MaxPlanBytes-len(b))
	p, err = db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	reject("POST", "assets", `{"Revision":4,"Asset":{"Name":"x","Type":"cash","Start":2027,"Amount":0,"Return":0}}`)
	check()
}

type cancelEdit struct {
	PlanStore
	cancel context.CancelFunc
}

func (s cancelEdit) Get(ctx context.Context, id string) (finance.Plan, error) {
	p, err := s.PlanStore.Get(ctx, id)
	s.cancel()
	return p, err
}

func TestEditAdmissionAndRollback(t *testing.T) {
	file := filepath.Join(t.TempDir(), "rollback.db")
	db, err := storage.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	u, _ := url.Parse(origin)
	c := client{t: t, handler: Hosted(db, *u, time.Hour, fixture{"https://id.example/login"})}.login("alice")
	edit := issueWith(t, c, "Edit", []string{"plans:read", "plans:write"})
	read := issueWith(t, c, "Read", []string{"plans:read"})
	var p finance.Plan
	c.api("POST", "plans", map[string]string{"Name": "Safe"}, 200, &p)
	path := "plans/" + p.ID + "/spending"
	payload := map[string]int{"Revision": 1, "Spending": 10000}
	call := func(key string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return checkBearer(t, c.handler, bearerRequest(t.Context(), "PATCH", base+path, key, payload), status, nil)
	}
	func() {
		for range cap(projectionSlots) {
			projectionSlots <- struct{}{}
			defer func() { <-projectionSlots }()
		}
		call(read.Secret, 403)
		if call(edit.Secret, 503).Header().Get("Retry-After") != "1" {
			t.Fatal("missing Retry-After")
		}
	}()
	owner, err := db.ForIdentity(t.Context(), "fixture", "test", "alice")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := httptest.NewRecorder()
	body, _ := json.Marshal(payload)
	New(cancelEdit{owner, cancel}, 8080).ServeHTTP(w, projectionRequest(ctx, "PATCH", path, body))
	if w.Code != 408 || len(projectionSlots) != 0 {
		t.Fatal("cancellation or slot leak", w.Code)
	}
	raw, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, raw)
	if _, err := raw.ExecContext(t.Context(), `CREATE TRIGGER reject_edit_activity BEFORE INSERT ON api_key_activity
		WHEN NEW.operation_id='updateSpending' AND NEW.status=200
		BEGIN SELECT RAISE(ABORT, 'PRIVATE'); END`); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(call(edit.Secret, 500).Body.String(), "PRIVATE") {
		t.Fatal("leaked database error")
	}
	d, err := owner.GetRevision(t.Context(), p.ID, 1)
	if err != nil || !reflect.DeepEqual(d.Current, p) || !reflect.DeepEqual(d.Historical, p) {
		t.Fatal("failed edit changed plan", err)
	}
	page, err := owner.RevisionPage(t.Context(), p.ID, 0)
	if err != nil || len(page.Items) != 1 {
		t.Fatal("failed edit persisted history", err)
	}
	if _, err := raw.ExecContext(t.Context(), "DROP TRIGGER reject_edit_activity"); err != nil {
		t.Fatal(err)
	}
	call(edit.Secret, 200)
}

// Each source example starts from the same documented getPlan response.
func TestEditExamples(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	app := New(db, 8080)
	ctx := t.Context()
	example := func(raw json.RawMessage) json.RawMessage {
		t.Helper()
		var value struct {
			Content map[string]struct{ Example json.RawMessage }
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		return value.Content["application/json"].Example
	}
	var ops, edits map[string]operation
	readSource(t, "openapi/operations.json", &ops)
	readSource(t, "openapi/edits.json", &edits)
	var start finance.Plan
	if err := json.Unmarshal(example(ops["GET /api/v1/plans/{id}"].Responses["200"]), &start); err != nil {
		t.Fatal(err)
	}
	for pattern, op := range edits {
		t.Run(op.ID, func(t *testing.T) {
			p, err := db.Create(ctx, start.Name)
			if err != nil {
				t.Fatal(err)
			}
			for p.Revision < start.Revision {
				input := start
				input.ID, input.Revision = p.ID, p.Revision
				p, err = db.Save(ctx, input)
				if err != nil {
					t.Fatal(err)
				}
			}
			method, path, _ := strings.Cut(pattern, " ")
			path = strings.NewReplacer("{id}", p.ID, "{position}", "0").Replace(strings.TrimPrefix(path, base))
			w := httptest.NewRecorder()
			app.ServeHTTP(w, projectionRequest(ctx, method, path, example(op.RequestBody)))
			var got, want any
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || json.Unmarshal(example(op.Responses["200"]), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("edit example returned %d %s, want %+v", w.Code, w.Body, want)
			}
		})
	}
}
