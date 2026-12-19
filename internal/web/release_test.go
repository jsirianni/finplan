package web

import (
	"encoding/json"
	"reflect"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

// Exercise both transports with real credentials for the same hosted owner.
func TestEditCompareRestore(t *testing.T) {
	h := mcpHost(t)
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	owner, token := mcpToken(t, h, "alice", analysisGrants)
	other, _ := mcpToken(t, h, "bob", analysisGrants)
	untouched := snapshotOwner(t, other)
	key := issue(t, c, "Release fixture")
	var original finance.Plan
	c.api("POST", "plans", map[string]string{"Name": "Recovery"}, 200, &original)
	path := base + "plans/" + original.ID
	history := path + "/revisions"
	read := func() storage.RevisionPage {
		t.Helper()
		var out storage.RevisionPage
		c.api("GET", "plans/"+original.ID+"/revisions", nil, 200, &out)
		return out
	}
	check := func(method, url string, payload any, status int, out any) {
		t.Helper()
		checkBearer(t, c.handler, bearerRequest(t.Context(), method, url, key.Secret, payload), status, out)
	}
	asset := matrixAsset(original.Year)
	check("POST", path+"/assets", map[string]any{"Revision": 1, "Asset": asset}, 200, nil)
	want := original
	want.Assets = append(want.Assets, asset)
	want.Revision = 2
	var d storage.RevisionDetail
	c.api("GET", "plans/"+original.ID+"/revisions/1", nil, 200, &d)
	if !reflect.DeepEqual(d.Current, want) || !reflect.DeepEqual(d.Historical, original) {
		t.Fatal("unexpected snapshots")
	}
	before, versions := snapshotOwner(t, owner), read()
	if len(versions.Items) != 2 || versions.Items[0].KeyID == nil || *versions.Items[0].KeyID != key.ID {
		t.Fatal("missing edit attribution")
	}
	args := matrixComparison(original.ID, 2)
	var rest map[string]any
	check("POST", base+"compare", args, 200, &rest)
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	wire := mcpWire(t.Context(), h, token, toolEnvelope("compare_scenarios", string(raw)))
	var reply struct {
		Result struct{ StructuredContent map[string]any }
	}
	if wire.Code != 200 || json.Unmarshal(wire.Body.Bytes(), &reply) != nil || rest["differences"] == nil || !reflect.DeepEqual(rest, reply.Result.StructuredContent) {
		t.Fatal("REST and MCP comparison mismatch", wire.Code)
	}
	if !reflect.DeepEqual(before, snapshotOwner(t, owner)) || !reflect.DeepEqual(versions, read()) {
		t.Fatal("comparison changed saved state")
	}
	check("PATCH", path+"/spending", map[string]int{"Revision": 2, "RetirementSpending": 1}, 200, nil)
	c.api("GET", "plans/"+original.ID+"/revisions/2", nil, 200, &d)
	if !reflect.DeepEqual(d.Historical, want) || d.Current.Revision != 3 || d.Current.RetirementSpending != 1 {
		t.Fatal("restore preview")
	}
	var restored finance.Plan
	c.api("POST", "plans/"+original.ID+"/revisions/2/restore", map[string]int{"Revision": 3}, 200, &restored)
	want.Revision = 4
	if !reflect.DeepEqual(restored, want) {
		t.Fatal("restore changed unrelated inputs")
	}
	after := snapshotOwner(t, owner)
	versions = read()
	if len(versions.Items) != 4 || versions.Items[0].RestoredFrom == nil || *versions.Items[0].RestoredFrom != 2 {
		t.Fatal("incorrect restore attribution")
	}
	check("POST", path+"/assets", map[string]any{"Revision": 3, "Asset": asset}, 409, nil)
	check("POST", base+"compare", matrixComparison(original.ID, 3), 409, nil)
	check("GET", history, nil, 403, nil)
	check("GET", history+"/2", nil, 403, nil)
	check("POST", history+"/2/restore", map[string]int{"Revision": 4}, 403, nil)
	if !reflect.DeepEqual(after, snapshotOwner(t, owner)) || !reflect.DeepEqual(versions, read()) {
		t.Fatal("stale or denied request mutated data")
	}
	var duplicate finance.Plan
	c.api("POST", "plans/"+original.ID+"/duplicate", map[string]string{"Name": "Independent"}, 200, &duplicate)
	c.api("DELETE", "plans/"+original.ID, nil, 204, nil)
	c.api("GET", "plans/"+original.ID+"/revisions", nil, 404, nil)
	entries, err := owner.RevisionPage(t.Context(), duplicate.ID, 0)
	if err != nil || len(entries.Items) != 1 || entries.Items[0].Revision != 1 || !reflect.DeepEqual(untouched, snapshotOwner(t, other)) {
		t.Fatal("history isolation", err)
	}
}
