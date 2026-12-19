package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

type heldResponse struct {
	*httptest.ResponseRecorder
	started chan struct{}
	release chan struct{}
}

func (w heldResponse) Write(p []byte) (int, error) {
	w.started <- struct{}{}
	<-w.release
	return w.ResponseRecorder.Write(p)
}

func projectionRequest(ctx context.Context, method, path string, body []byte) *http.Request {
	r := httptest.NewRequestWithContext(ctx, method, "http://localhost:8080"+base+path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestProjectionAdmission(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx := t.Context()
	p, err := db.Create(ctx, "Saved")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	app := New(db, 8080)
	started := make(chan struct{}, cap(projectionSlots))
	release := make(chan struct{})
	var wg sync.WaitGroup
	finish := sync.OnceFunc(func() { close(release); wg.Wait() })
	defer finish()
	for range cap(projectionSlots) {
		wg.Go(func() {
			w := heldResponse{httptest.NewRecorder(), started, release}
			app.ServeHTTP(w, projectionRequest(ctx, "POST", "project", data))
			if w.Code != 200 {
				t.Errorf("held preview returned %d", w.Code)
			}
		})
	}
	for range cap(projectionSlots) {
		<-started
	}
	// A different mux must see the same budget, even during response writes.
	other := New(db, 8080)
	call := func(method, path string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		other.ServeHTTP(w, projectionRequest(ctx, method, path, data))
		if w.Code != status || (status == 503 && w.Header().Get("Retry-After") != "1") {
			t.Fatal(path, w.Code, w.Header())
		}
	}
	call("PUT", "plans/"+p.ID, 503)
	call("POST", "project", 503)
	call("GET", "session", 200)
	call("GET", "plans", 200)
	call("GET", "plans/"+p.ID, 200)
	finish()
	call("PUT", "plans/"+p.ID, 200)
	call("PUT", "plans/"+p.ID, 409)
	call("POST", "project", 200)
	if len(projectionSlots) != 0 {
		t.Fatal("leaked capacity")
	}
}

func TestCancelledProjectionResponse(t *testing.T) {
	checkRequestLeaks(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	handle := withProjectionSlot(endpoint(func(*http.Request) (any, error) {
		calls++
		cancel()
		return finance.Default(2026), nil
	}))
	for range 2 {
		w := httptest.NewRecorder()
		handle(w, projectionRequest(ctx, "POST", "project", nil))
		if w.Code != http.StatusRequestTimeout || w.Body.Len() != 0 || len(projectionSlots) != 0 {
			t.Fatal(w.Code, w.Body.Len())
		}
	}
	if calls != 1 {
		t.Fatal("ran work for a cancelled request")
	}
}

func fullPreviewPlan() finance.Plan {
	p := finance.Default(2026)
	p.People[0].Age = 18
	p.LifeAge = 120
	p.Assets = nil
	for i := range 256 {
		p.Assets = append(p.Assets, finance.Asset{Name: fmt.Sprintf("Portfolio %d", i), Type: "equity", Amount: 1000000, Start: p.Year, Return: 300})
		p.Liabilities = append(p.Liabilities, finance.Liability{Name: fmt.Sprintf("Loan %d", i), Type: "loan", Amount: 10000, Start: p.Year, Rate: 200, Duration: 103})
	}
	return p
}

func BenchmarkFullPlanPreview(b *testing.B) {
	data, err := json.Marshal(fullPreviewPlan())
	if err != nil {
		b.Fatal(err)
	}
	app := New(nil, 8080)
	b.ReportAllocs()
	var size int
	for b.Loop() {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, projectionRequest(b.Context(), "POST", "project?real=true", data))
		if w.Code != 200 {
			b.Fatal(w.Code, w.Body.String())
		}
		size = w.Body.Len()
	}
	b.ReportMetric(float64(size), "response-bytes/op")
}
