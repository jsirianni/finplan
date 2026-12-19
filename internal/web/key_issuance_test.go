package web

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"finplan/internal/storage"
	"finplan/internal/testutil"
)

func TestAPIKeyIssuance(t *testing.T) {
	h := testServer(t)
	h.store = h.store.WithLimits(storage.Limits{Plans: 2, Keys: 2})
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	first := issueWith(t, c, "First", []string{"plans:read"})
	list := func() []listedKey {
		var keys []listedKey
		c.api("GET", "api-keys", nil, 200, &keys)
		return keys
	}
	before := list()
	if !reflect.DeepEqual(before, []listedKey{first.listedKey}) {
		t.Fatal("missing initial key")
	}
	send := func(body, query, media string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", origin+base+"api-keys"+query, strings.NewReader(body))
		r.AddCookie(c.cookie)
		r.Header.Set("X-Finplan-View", c.view)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", media)
		w := httptest.NewRecorder()
		c.handler.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("key creation got %d, want %d with JSON and no-store", w.Code, status)
		}
		if status != 200 && (strings.Contains(w.Body.String(), "Secret") || strings.Contains(w.Body.String(), "fp_") || !reflect.DeepEqual(before, list())) {
			t.Fatal("failed issuance returned a secret or changed keys")
		}
		return w
	}
	const valid = `{"LifetimeSeconds":3600,"Name":" Review ","Grants":["projections:run","plans:read"]}`
	for _, body := range []string{
		"", "null", "[]", "1", "{}", "{", valid + " {}", valid + " !",
		`{"Name":"Old"}`, `{"LifetimeSeconds":3600,"Grants":["plans:read"]}`, `{"LifetimeSeconds":3600,"name":"x","Grants":["plans:read"]}`, `{"LifetimeSeconds":3600,"Name":null,"Grants":["plans:read"]}`,
		`{"LifetimeSeconds":3600,"Name":{},"Grants":["plans:read"]}`, `{"LifetimeSeconds":3600,"Name":1,"Grants":["plans:read"]}`, `{"LifetimeSeconds":3600,"Name":"x","grants":["plans:read"]}`,
		`{"LifetimeSeconds":3600,"Name":"x","Grants":["plans:read"],"Scopes":["plans:write"]}`, `{"LifetimeSeconds":3600,"Name":"x","Grants":["plans:read"],"grants":["plans:read"]}`,
		`{"LifetimeSeconds":3600,"Name":"x","Name":"x","Grants":["plans:read"]}`, `{"LifetimeSeconds":3600,"Name":"x","name":"x","Grants":["plans:read"]}`,
		`{"LifetimeSeconds":3600,"Name":"x","N\u0061me":"x","Grants":["plans:read"]}`, `{"LifetimeSeconds":3600,"Name":"x","Grants":["plans:read"],"Grants":["plans:read"]}`,
		`{"LifetimeSeconds":3600,"Name":"x","Grants":["plans:read"],"Gr\u0061nts":["plans:read"]}`, strings.Replace(valid, "Review", "\xff", 1),
		strings.Repeat(" ", 1<<20) + valid,
	} {
		send(body, "", "application/json", 400)
	}
	for _, value := range []string{"[]", "null", "1", "true", "{}", "\"\"", "[null]", "[1]", "[[]]", "[{}]",
		`[""]`, `["plans:read","plans:read"]`, `["plans:read","plans:\u0072ead"]`,
		`["Plans:read"]`, `["plans:read "]`, `[" plans:read"]`, `["plans:read","unknown"]`} {
		send(`{"LifetimeSeconds":3600,"Name":"test","Grants":`+value+"}", "", "application/json", 400)
	}
	for _, bad := range []string{"null", "0", "-1", "true", `"900"`, "900.0", "9e2", "901", "9223372036854775808", `900,"Lifetime\u0053econds":900`} {
		send(strings.Replace(valid, "3600", bad, 1), "", "application/json", 400)
	}
	send(strings.Replace(valid, `"LifetimeSeconds":3600,`, "", 1), "", "application/json", 400)
	send(strings.Replace(valid, "LifetimeSeconds", "lifetimeseconds", 1), "", "application/json", 400)
	send(valid, "?", "application/json", 400)
	send(valid, "?Grants=plans:write", "application/json", 400)
	send(valid, "", "text/plain", 400)
	w := send(valid, "", "application/json", 200)
	var key issuedKey
	var fields map[string]json.RawMessage
	if json.Unmarshal(w.Body.Bytes(), &key) != nil || json.Unmarshal(w.Body.Bytes(), &fields) != nil || len(fields) != 9 ||
		key.Name != "Review" || key.Secret == "" || key.ID == "" || key.Masked == "" || key.CreatedAt.IsZero() ||
		!slices.Equal(key.Grants, []string{"plans:read", "projections:run"}) {
		t.Fatal("invalid creation metadata")
	}
	before = list()
	if len(before) != 2 || !slices.ContainsFunc(before, func(k listedKey) bool { return reflect.DeepEqual(k, key.listedKey) }) {
		t.Fatal("lost final key")
	}
	send(valid, "", "application/json", 409)
}

func TestAPIKeyCorruptPermissions(t *testing.T) {
	h := testServer(t)
	file := filepath.Join(t.TempDir(), "keys.db")
	db, err := storage.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	h.store = db
	c := client{t: t, handler: boundary(h.serve)}.login("alice")
	bad := issueWith(t, c, "Damaged", []string{"plans:read"})
	good := issueWith(t, c, "Healthy", []string{"plans:read"})
	checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", bad.Secret, nil), 200, nil)
	// Limit the fault injection to a separate connection in a disposable database.
	raw, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	defer testutil.Close(t, raw)
	if _, err = raw.ExecContext(t.Context(), "PRAGMA ignore_check_constraints=ON"); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(t.Context(), "UPDATE api_keys SET grant_code=0 WHERE id=$1", bad.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(t.Context(), "PRAGMA ignore_check_constraints=OFF"); err != nil {
		t.Fatal(err)
	}
	if err = raw.Close(); err != nil {
		t.Fatal(err)
	}
	w := checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", bad.Secret, nil), 401, nil)
	if w.Body.String() != "invalid API key\n" {
		t.Fatal("corruption disclosed")
	}
	checkBearer(t, c.handler, bearerRequest(t.Context(), "GET", base+"plans", good.Secret, nil), 200, nil)
	w = c.request("GET", base+"api-keys", nil, 200)
	var keys []listedKey
	bad.Grants = []string{}
	bad.InvalidPermissions = true
	bad.Status = "invalid"
	if json.Unmarshal(w.Body.Bytes(), &keys) != nil {
		t.Fatal("key response")
	}
	for _, k := range keys {
		if k.LastUsedAt == nil {
			t.Fatal("missing last use")
		}
		if k.ID == good.ID {
			good.LastUsedAt = k.LastUsedAt
		} else {
			bad.LastUsedAt = k.LastUsedAt
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &keys) != nil || len(keys) != 2 || !slices.ContainsFunc(keys, func(k listedKey) bool { return reflect.DeepEqual(k, bad.listedKey) }) || strings.Contains(w.Body.String(), "grant_code") || strings.Contains(w.Body.String(), "Secret") {
		t.Fatal("invalid key not safely listed")
	}
	c.api("DELETE", "api-keys/"+bad.ID, nil, 204, nil)
	c.api("GET", "api-keys", nil, 200, &keys)
	if !reflect.DeepEqual(keys, []listedKey{good.listedKey}) {
		t.Fatal("wrong key removed")
	}
}
