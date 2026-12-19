package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"finplan/internal/finance"
	"finplan/internal/storage"
	"finplan/internal/testutil"
)

// The JSON decoder first reads the request body after acquiring a slot.
// Pause at that boundary so no projection needs to be artificially expensive.
type pausedPreview struct {
	io.ReadCloser
	wait func()
}

func (p pausedPreview) Read(b []byte) (int, error) {
	p.wait()
	return p.ReadCloser.Read(b)
}

func TestProjectionCapacityOverHTTP(t *testing.T) {
	db, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	saved, err := db.Create(ctx, "Original")
	if err != nil {
		t.Fatal(err)
	}
	draft := saved
	draft.Name, draft.Spending = "Updated", 12345
	data, err := json.Marshal(draft)
	if err != nil {
		t.Fatal(err)
	}

	const slots = 4
	reading := make(chan struct{}, slots)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	server := httptest.NewUnstartedServer(nil)
	app := New(db, server.Listener.Addr().(*net.TCPAddr).Port)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("hold") {
			r.Body = pausedPreview{r.Body, sync.OnceFunc(func() {
				reading <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
				}
			})}
		}
		app.ServeHTTP(w, r)
	})
	server.Start()
	defer server.Close()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer resume()

	// Each request uses its own connection to the same live listener.
	request := func(method, path string, status int, out any) {
		t.Helper()
		var body io.Reader
		if method != "GET" {
			body = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, server.URL+base+path, body)
		if err != nil {
			t.Error(err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		if resp.StatusCode != status || resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: got %s (%s), want %d JSON", method, path, resp.Status, resp.Header.Get("Content-Type"), status)
			return
		}
		if status == 503 {
			var failure map[string]string
			if resp.Header.Get("Retry-After") != "1" || json.NewDecoder(resp.Body).Decode(&failure) != nil ||
				len(failure) != 1 || failure["error"] != "Projections are busy. Please retry in one second." {
				t.Errorf("%s %s: unexpected busy response %v, retry after %q", method, path, failure, resp.Header.Get("Retry-After"))
			}
			return
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Errorf("%s %s: %v", method, path, err)
		}
	}

	for range slots {
		wg.Go(func() { request("POST", "project?hold", 200, new(finance.Projection)) })
	}
	for range slots {
		select {
		case <-reading:
		case <-ctx.Done():
			t.Fatal("four previews never reached body decoding")
		}
	}
	path := "plans/" + saved.ID
	checkPlan := func(want finance.Plan) {
		t.Helper()
		var got finance.Plan
		request("GET", path, 200, &got)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("stored plan %+v, want %+v", got, want)
		}
	}
	request("POST", "project", 503, nil)
	request("PUT", path, 503, nil)
	request("GET", "session", 200, new(sessionInfo))
	checkPlan(saved)

	resume()
	wg.Wait()
	var preview finance.Projection
	request("POST", "project", 200, &preview)
	if len(preview.Rows) < 2 || preview.Rows[1].Living != draft.Spending {
		t.Fatal("preview did not recover with the edited spending")
	}
	var updated finance.Plan
	request("PUT", path, 200, &updated)
	draft.Revision++
	if !reflect.DeepEqual(updated, draft) {
		t.Fatalf("retry returned %+v, want %+v", updated, draft)
	}
	checkPlan(draft)
}
