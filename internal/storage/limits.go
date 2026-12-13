package storage

import "errors"

// Limits caps the number of plans and active keys for each hosted owner.
type Limits struct {
	Plans, Keys int
}

// DefaultLimits includes the automatically created Baseline in the plan count.
func DefaultLimits() Limits { return Limits{Plans: 50, Keys: 10} }

// WithLimits returns a view with the deployment's validated hosted limits.
// The original store retains ownership of the shared connection pool.
func (s Store) WithLimits(limits Limits) *Store {
	s.limits = limits
	return &s
}

// PageSize bounds both list queries, including pre-existing larger collections.
const PageSize = 100

var (
	// ErrPlanLimit marks a rejected create or duplicate.
	ErrPlanLimit = errors.New("plan limit reached. Delete a plan before creating another")
	// ErrKeyLimit marks a rejected key issuance.
	ErrKeyLimit = errors.New("API key limit reached. Revoke a key before creating another")
)
