package web

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestPlanWritesOverHTTP(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx := t.Context()
	p, err := db.Create(ctx, "Editing")
	if err != nil {
		t.Fatal(err)
	}
	p.People[0].Income = 50000
	p.Assets[0].Amount = 30000
	p.Liabilities = []finance.Liability{{Name: "Loan", Type: "loan", Start: p.Year, Amount: 9000, Duration: 3}}
	saved, err := db.Save(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := db.Create(ctx, "Selected")
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = New(db, server.Listener.Addr().(*net.TCPAddr).Port)
	server.Start()
	defer server.Close()
	path := server.URL + base + "plans/" + p.ID
	reader := server.Client()
	reader.Timeout = 5 * time.Second
	get := func(url string, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := reader.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		if resp.StatusCode != 200 {
			t.Fatal(url, resp.Status)
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(want finance.Plan) {
		t.Helper()
		var got finance.Plan
		var prefs storage.Preferences
		get(path, &got)
		get(server.URL+base+"preferences", &prefs)
		if !reflect.DeepEqual(got, want) || prefs.Selected != selected.ID {
			t.Fatalf("stored plan %+v, want %+v, selected %q, want %q", got, want, prefs.Selected, selected.ID)
		}
	}

	type result struct {
		status int
		body   []byte
	}
	put := func(body string) result {
		// Each writer gets an independent connection pool.
		writer := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
		defer writer.CloseIdleConnections()
		req, err := http.NewRequestWithContext(ctx, "PUT", path, strings.NewReader(body))
		if err != nil {
			t.Error(err)
			return result{}
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := writer.Do(req)
		if err != nil {
			t.Error(err)
			return result{}
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("expected JSON response, got %q, read error %v", resp.Header.Get("Content-Type"), err)
		}
		return result{resp.StatusCode, data}
	}
	checkError := func(r result, status int, message string) {
		t.Helper()
		var fields map[string]string
		if r.status != status || json.Unmarshal(r.body, &fields) != nil || len(fields) != 1 || fields["error"] != message {
			t.Fatalf("got %d %s, want %d %q", r.status, r.body, status, message)
		}
	}
	marshal := func(plan finance.Plan) string {
		t.Helper()
		b, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	edit := func(amount int64) finance.Plan {
		var draft finance.Plan
		get(path, &draft)
		draft.Spending = amount
		draft.People[0].Income += amount
		draft.Assets[0].Amount += amount
		draft.Liabilities[0].Amount += amount
		return draft
	}
	a, b := edit(100), edit(200)
	raw := marshal(a)
	const incomplete = "invalid input: send a complete plan with every field present exactly once and no null values"
	for _, tc := range []struct{ name, body, message string }{
		{"malformed", raw[:len(raw)-1], "invalid input: expected a single JSON object"},
		{"unknown", `{"Extra":1,` + raw[1:], incomplete},
		{"duplicate", `{"Spending":100,` + raw[1:], incomplete},
		{"wrong type", strings.Replace(raw, `"Income":50100`, `"Income":"50100"`, 1), incomplete},
		{"incomplete", strings.Replace(raw, `"Duration":3,`, "", 1), incomplete},
		{"projection", strings.Replace(raw, `"Return":800`, `"Return":-10000`, 1), "invalid input: FI discount rate must be above −100%"},
	} {
		t.Log(tc.name)
		checkError(put(tc.body), 400, tc.message)
		verify(saved)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var results [2]result
	for i, body := range []string{raw, marshal(b)} {
		wg.Go(func() {
			<-start
			results[i] = put(body)
		})
	}
	close(start)
	wg.Wait()
	winner, loser, want := results[0], results[1], a
	if loser.status == 200 {
		winner, loser, want = loser, winner, b
	}
	checkError(loser, 409, "plan has changed in another window")
	want.Revision = saved.Revision + 1
	var got finance.Plan
	if winner.status != 200 || json.Unmarshal(winner.body, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("winner got %d %s, want %+v", winner.status, winner.body, want)
	}
	verify(want)
}
