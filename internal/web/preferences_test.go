package web

import (
	"encoding/json"
	"fmt"
	"testing"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

func TestReplacePreferences(t *testing.T) {
	for _, mode := range []string{"browser", "bearer"} {
		t.Run(mode, func(t *testing.T) {
			h := testServer(t)
			c := client{t: t, handler: boundary(h.serve)}.login("alice")
			var initial storage.Preferences
			c.api("GET", "preferences", nil, 200, &initial)
			var other finance.Plan
			c.api("POST", "plans", map[string]string{"Name": "Other"}, 200, &other)
			api := c.api
			if mode == "bearer" {
				key := issue(t, c, "Preferences")
				api = func(method, path string, payload any, status int, result any) {
					t.Helper()
					checkBearer(t, c.handler, bearerRequest(t.Context(), method, base+path, key.Secret, payload), status, result)
				}
			}

			// Change all three fields so even a partial write is visible.
			saved := storage.Preferences{Selected: initial.Selected, Theme: "dark", Real: true}
			updated := storage.Preferences{Selected: other.ID, Theme: "light", Real: false}
			for _, tc := range []struct {
				name, body string
				status     int
				want       storage.Preferences
			}{
				{"explicit true", fmt.Sprintf(`{"Selected":%q,"Theme":"dark","Real":true}`, initial.Selected), 200, saved},
				{"missing Real", fmt.Sprintf(`{"Selected":%q,"Theme":"light"}`, other.ID), 400, saved},
				{"null Real", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":null}`, other.ID), 400, saved},
				{"string Real", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":"false"}`, other.ID), 400, saved},
				{"lowercase real", fmt.Sprintf(`{"Selected":%q,"Theme":"light","real":false}`, other.ID), 400, saved},
				{"null with alias", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":null,"real":false}`, other.ID), 400, saved},
				{"boolean with alias", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":true,"real":false}`, other.ID), 400, saved},
				{"duplicate Real", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":true,"Real":false}`, other.ID), 400, saved},
				{"duplicate Theme", fmt.Sprintf(`{"Selected":%q,"Theme":"dark","Theme":"light","Real":false}`, other.ID), 400, saved},
				{"lowercase selected", fmt.Sprintf(`{"selected":%q,"Theme":"light","Real":false}`, other.ID), 400, saved},
				{"unknown field", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":false,"Other":0}`, other.ID), 400, saved},
				{"empty Selected", `{"Selected":"","Theme":"light","Real":false}`, 400, saved},
				{"missing Selected", `{"Theme":"light","Real":false}`, 400, saved},
				{"null Selected", `{"Selected":null,"Theme":"light","Real":false}`, 400, saved},
				{"missing Theme", fmt.Sprintf(`{"Selected":%q,"Real":false}`, other.ID), 400, saved},
				{"null Theme", fmt.Sprintf(`{"Selected":%q,"Theme":null,"Real":false}`, other.ID), 400, saved},
				{"explicit false", fmt.Sprintf(`{"Selected":%q,"Theme":"light","Real":false}`, other.ID), 200, updated},
			} {
				t.Log(tc.name)
				api("PUT", "preferences", json.RawMessage(tc.body), tc.status, nil)
				var got storage.Preferences
				api("GET", "preferences", nil, 200, &got)
				if got != tc.want {
					t.Fatalf("%s: read back %+v, want %+v", tc.name, got, tc.want)
				}
			}
		})
	}
}
