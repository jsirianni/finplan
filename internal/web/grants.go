package web

import (
	"net/http"
	"time"

	"finplan/internal/storage"
)

// The wire order is stable even when the caller supplied a different order.
var grantNames = []struct {
	name string
	bit  storage.GrantSet
}{
	{"plans:read", storage.PlansRead},
	{"projections:run", storage.ProjectionsRun},
	{"plans:write", storage.PlansWrite},
	{"plans:delete", storage.PlansDelete},
	{"preferences:read", storage.PreferencesRead},
	{"preferences:write", storage.PreferencesWrite},
}

func parseGrants(names []string) (storage.GrantSet, error) {
	if len(names) == 0 || len(names) > len(grantNames) {
		return 0, storage.ErrInvalid
	}
	var grants storage.GrantSet
	for _, name := range names {
		var bit storage.GrantSet
		for _, grant := range grantNames {
			if grant.name == name {
				bit = grant.bit
				break
			}
		}
		if bit == 0 || grants&bit != 0 {
			return 0, storage.ErrInvalid
		}
		grants |= bit
	}
	return grants, nil
}

type keyMetadata struct {
	ID, Name, Masked                 string
	CreatedAt, ExpiresAt, LastUsedAt *time.Time
	Status                           string
	InvalidLastUse                   bool `json:",omitempty"`
	Grants                           []string
	InvalidPermissions               bool `json:",omitempty"`
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func grantedNames(grants storage.GrantSet) []string {
	names := []string{}
	for _, grant := range grantNames {
		if grants&grant.bit != 0 {
			names = append(names, grant.name)
		}
	}
	return names
}

func publicKey(key storage.APIKey) keyMetadata {
	return keyMetadata{
		ID: key.ID, Name: key.Name, Masked: key.Masked, Status: key.Status, Grants: grantedNames(key.Grants),
		CreatedAt: optionalTime(key.CreatedAt), ExpiresAt: optionalTime(key.ExpiresAt), LastUsedAt: optionalTime(key.LastUsedAt),
		InvalidPermissions: key.InvalidPermissions, InvalidLastUse: key.InvalidLastUse,
	}
}

// Match registrations, not request paths. Create and duplicate select the
// new plan. Delete may select a fallback. Checking selection first would
// disclose state and race concurrent changes.
var bearerPolicy = map[string]struct {
	need storage.GrantSet
	op   storage.Operation
}{
	"POST " + base + "plans/{id}/assets":                        {storage.PlansRead | storage.PlansWrite, storage.AddAsset},
	"PATCH " + base + "plans/{id}/assets/{position}":            {storage.PlansRead | storage.PlansWrite, storage.UpdateAsset},
	"POST " + base + "plans/{id}/assets/{position}/remove":      {storage.PlansRead | storage.PlansWrite, storage.RemoveAsset},
	"POST " + base + "plans/{id}/liabilities":                   {storage.PlansRead | storage.PlansWrite, storage.AddLiability},
	"PATCH " + base + "plans/{id}/liabilities/{position}":       {storage.PlansRead | storage.PlansWrite, storage.UpdateLiability},
	"POST " + base + "plans/{id}/liabilities/{position}/remove": {storage.PlansRead | storage.PlansWrite, storage.RemoveLiability},
	"PATCH " + base + "plans/{id}/people/{position}/income":     {storage.PlansRead | storage.PlansWrite, storage.UpdateIncome},
	"PATCH " + base + "plans/{id}/spending":                     {storage.PlansRead | storage.PlansWrite, storage.UpdateSpending},
	"POST " + base + "compare":                                  {storage.PlansRead | storage.ProjectionsRun, storage.CompareScenarios},
	"GET " + base + "plans":                                     {storage.PlansRead, storage.ListPlans},
	"GET " + base + "plans/{id}":                                {storage.PlansRead, storage.GetPlan},
	"POST " + base + "plans":                                    {storage.PlansWrite | storage.PreferencesWrite, storage.CreatePlan},
	"POST " + base + "plans/{id}/duplicate":                     {storage.PlansRead | storage.PlansWrite | storage.PreferencesWrite, storage.DuplicatePlan},
	"PUT " + base + "plans/{id}":                                {storage.PlansWrite, storage.SavePlan},
	"DELETE " + base + "plans/{id}":                             {storage.PlansDelete | storage.PreferencesWrite, storage.DeletePlan},
	"GET " + base + "preferences":                               {storage.PreferencesRead, storage.GetPreferences},
	"PUT " + base + "preferences":                               {storage.PreferencesWrite, storage.SavePreferences},
	"GET " + base + "benefit":                                   {storage.ProjectionsRun, storage.EstimateBenefit},
	"POST " + base + "project":                                  {storage.ProjectionsRun, storage.ProjectPlan},
}

type bearerRoutes struct {
	mux    routeRegistrar
	grants storage.GrantSet
}

// Wrap the entire handler, including body decoding and projection admission.
// ServeMux also sends HEAD requests through the corresponding GET wrapper.
func (b bearerRoutes) HandleFunc(pattern string, next func(http.ResponseWriter, *http.Request)) {
	policy := bearerPolicy[pattern]
	protected := authorizeKey(b.grants, policy.need, next)
	b.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if a, ok := w.(*activityWriter); ok {
			a.matched = true
			a.op = policy.op
		}
		protected(w, r)
	})
}

func authorizeKey(have, need storage.GrantSet, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !need.Valid() || !have.Valid() || have&need != need {
			http.Error(w, "insufficient API key permissions", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
