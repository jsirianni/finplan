package web

import (
	"bytes"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

var updateOpenAPI = flag.Bool("update-openapi", false, "write the generated OpenAPI document")

// Capture the same patterns the server gives to http.ServeMux. Standard
// ServeMux has no route enumeration API.
type routeSet map[string]bool

func (routes routeSet) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	if _, path, ok := strings.Cut(pattern, " "); ok && strings.HasPrefix(path, base) {
		routes[pattern] = true
	}
}

type operation struct {
	Tags        []string                   `json:"tags"`
	ID          string                     `json:"operationId"`
	Summary     string                     `json:"summary"`
	Description string                     `json:"description"`
	Security    []map[string][]string      `json:"security"`
	Parameters  []json.RawMessage          `json:"parameters,omitempty"`
	RequestBody json.RawMessage            `json:"requestBody,omitempty"`
	Responses   map[string]json.RawMessage `json:"responses"`
}

// TestOpenAPIDocument regenerates in memory on every normal test run.
// Only go generate passes the flag to update the embedded file.
func TestOpenAPIDocument(t *testing.T) {
	var doc struct {
		Version    string                          `json:"openapi"`
		Info       json.RawMessage                 `json:"info"`
		Servers    json.RawMessage                 `json:"servers"`
		Paths      map[string]map[string]operation `json:"paths"`
		Components json.RawMessage                 `json:"components"`
	}
	readSource(t, "openapi/reference.json", &doc)
	doc.Paths = make(map[string]map[string]operation)
	ops := operationSources(t)

	// Logout is handled by the hosted middleware before session dispatch.
	browser := routeSet{logoutRoute: true}
	browserRoutes(browser, nil, nil)
	new(hosted).keyRoutes(browser, nil, "")
	new(hosted).mcpRoutes(browser, nil)
	bearer := routeSet{}
	dataRoutes(bearer, nil)
	for pattern := range browser {
		method, path, _ := strings.Cut(pattern, " ")
		op, ok := ops[pattern]
		if !ok {
			t.Fatalf("add %q to openapi/operations.json and run make generate-api", pattern)
		}
		delete(ops, pattern)
		if len(op.Security) != 0 {
			t.Fatalf("%s: security is generated from route registrations", pattern)
		}
		if bearer[pattern] {
			op.Security = append(op.Security, map[string][]string{"BearerAuth": {}})
			delete(bearer, pattern)
		}
		session := map[string][]string{"BrowserSession": {}}
		if path != base+"session" {
			session["View"] = []string{}
		}
		op.Security = append(op.Security, session)
		if op.ID == "compareScenarios" {
			compareSchemas(t, &op)
		}
		if op.ID == "projectPlan" || op.ID == "estimateBenefit" {
			calculationExample(t, method, path, op)
		}
		if doc.Paths[path] == nil {
			doc.Paths[path] = make(map[string]operation)
		}
		doc.Paths[path][strings.ToLower(method)] = op
	}
	for pattern := range ops {
		t.Fatalf("remove unregistered %q from openapi/operations.json and run make generate-api", pattern)
	}
	for pattern := range bearer {
		t.Fatalf("unexpected bearer-only route %q", pattern)
	}

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	const target = "static/openapi.json"
	if *updateOpenAPI {
		if err := os.WriteFile(target, out.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	committed, err := files.ReadFile(target)
	if err != nil || !bytes.Equal(committed, out.Bytes()) {
		t.Fatal("OpenAPI is stale. Run make generate-api and commit internal/web/static/openapi.json.")
	}
}

func operationSources(t *testing.T) map[string]operation {
	t.Helper()
	ops := map[string]operation{}
	for _, file := range []string{"operations", "edits", "revisions", "compare"} {
		var part map[string]operation
		readSource(t, "openapi/"+file+".json", &part)
		for key, op := range part {
			if _, ok := ops[key]; ok {
				t.Fatal("duplicate operation", key)
			}
			ops[key] = op
		}
	}
	return ops
}

func readSource(t *testing.T, path string, dst any) {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- Test reads repository fixtures.
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(b) {
		t.Fatalf("invalid JSON in %s", path)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		t.Fatalf("invalid %s: %v", path, err)
	}
}

// Render deterministic examples through the real calculation handlers, using
// fictional inputs. Neither endpoint requires a database or network access.
func calculationExample(t *testing.T, method, path string, op operation) {
	t.Helper()
	var input struct {
		Content map[string]struct{ Example json.RawMessage }
	}
	if op.RequestBody != nil {
		if err := json.Unmarshal(op.RequestBody, &input); err != nil {
			t.Fatal(err)
		}
	}
	query := url.Values{}
	for _, raw := range op.Parameters {
		var param struct {
			Name    string
			Example json.RawMessage
		}
		if err := json.Unmarshal(raw, &param); err != nil {
			t.Fatal(err)
		}
		query.Set(param.Name, string(param.Example))
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path+"?"+query.Encode(), bytes.NewReader(input.Content["application/json"].Example))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	dataRoutes(mux, nil)
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("invalid example for %s: %s", path, w.Body)
	}
	var response struct {
		Description string                                `json:"description"`
		Content     map[string]map[string]json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(op.Responses["200"], &response); err != nil {
		t.Fatal(err)
	}
	media := response.Content["application/json"]
	if media == nil {
		t.Fatalf("%s needs application/json response metadata", path)
	}
	media["example"] = json.RawMessage(w.Body.Bytes())
	raw, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	op.Responses["200"] = raw
}
