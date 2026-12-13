// Package storage persists plan inputs and preferences, never projections.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"finplan/internal/finance"

	_ "modernc.org/sqlite" // Register the SQLite driver with database/sql.
)

var (
	// ErrNotFound indicates that the requested plan does not exist.
	ErrNotFound = errors.New("plan not found")
	// ErrConflict signals that a newer revision has already been saved.
	ErrConflict = errors.New("plan has changed in another window")
	// ErrInvalid indicates an invalid input or operation.
	ErrInvalid     = errors.New("invalid input")
	errUnowned     = errors.New("unowned development schema v1: back up the database and initialize a fresh one")
	errUnsupported = errors.New("unsupported database version")
)

//go:embed 001_initial.sql
var initialSchema string

// Store is bound to one owner for its lifetime. All owners share a connection pool.
type Store struct {
	db    *sql.DB
	owner string
}

// Summary identifies a plan and its latest revision in the plan list.
type Summary struct {
	ID, Name string
	Revision int64
}

// Preferences holds the active plan and display settings.
type Preferences struct {
	Selected string
	Theme    string
	Real     bool
}

// Open creates or reopens a Finplan database. The parent directory must exist.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" || strings.Contains(path, "://") || strings.Contains(path, "?") || strings.HasPrefix(path, "file:") {
		return nil, fmt.Errorf("%w: expected a database file path", ErrInvalid)
	}
	return open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
}

func open(driver, dsn string) (*Store, error) {
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	// Serialize SQLite transactions and support :memory:.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, owner: "local"}
	if err = s.transaction(migrate); err != nil {
		return nil, fmt.Errorf("initialize database: %w", errors.Join(err, db.Close()))
	}
	return s, nil
}

// Close releases the database connection.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) transaction(fn func(*sql.Tx) error) error {
	return s.transact(context.Background(), nil, fn)
}

func (s *Store) transact(ctx context.Context, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func migrate(tx *sql.Tx) error {
	if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)"); err != nil {
		return err
	}
	var version int
	if err := tx.QueryRow("SELECT COALESCE(MAX(version),0) FROM schema_migrations").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if _, err := tx.Exec(initialSchema); err != nil {
			return err
		}
		if _, err := user(tx, "local", "local", "local", "local"); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO schema_migrations (version) VALUES (2)")
		return err
	case 1:
		return errUnowned
	case 2:
		return nil
	default:
		return fmt.Errorf("%w %d", errUnsupported, version)
	}
}

// ForIdentity returns a view of this database for a verified external identity.
// The caller keeps the original Store open and closes it once at shutdown.
func (s *Store) ForIdentity(provider, issuer, subject string) (*Store, error) {
	if provider == "" || provider == "local" || issuer == "" || subject == "" {
		return nil, fmt.Errorf("%w: incomplete or reserved identity", ErrInvalid)
	}
	scoped := &Store{db: s.db}
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		scoped.owner, err = user(tx, rand.Text(), provider, issuer, subject)
		return err
	})
	if err != nil {
		return nil, err
	}
	return scoped, nil
}

// Claim the identity before seeding it, in the same transaction. Concurrent
// logins can only create one user, one preferences row and one Baseline.
func user(tx *sql.Tx, id, provider, issuer, subject string) (string, error) {
	err := tx.QueryRow(`INSERT INTO users (id,provider,issuer,subject) VALUES ($1,$2,$3,$4)
        ON CONFLICT (provider,issuer,subject) DO NOTHING RETURNING id`, id, provider, issuer, subject).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow("SELECT id FROM users WHERE provider=$1 AND issuer=$2 AND subject=$3", provider, issuer, subject).Scan(&id)
		return id, err
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO preferences (owner_id,theme,real_terms) VALUES ($1,'light',false)", id); err != nil {
		return "", err
	}
	_, err = insert(tx, id, finance.Default(time.Now().Year()), "Baseline")
	return id, err
}

// Preferences reads the current selection and display settings.
func (s *Store) Preferences() (Preferences, error) {
	var p Preferences
	err := s.db.QueryRow("SELECT selected,theme,real_terms FROM preferences WHERE owner_id=$1", s.owner).Scan(&p.Selected, &p.Theme, &p.Real)
	return p, err
}

// SetPreferences saves display settings and selects an existing plan.
func (s *Store) SetPreferences(p Preferences) error {
	if p.Theme != "dark" && p.Theme != "light" {
		return fmt.Errorf("%w: theme must be dark or light", ErrInvalid)
	}
	return missing(s.db.QueryRow(`UPDATE preferences SET selected=$1,theme=$2,real_terms=$3
        WHERE owner_id=$4 AND EXISTS (SELECT 1 FROM plans WHERE id=$5 AND owner_id=$6) RETURNING selected`,
		p.Selected, p.Theme, p.Real, s.owner, p.Selected, s.owner).Scan(&p.Selected))
}

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Delete removes a plan and its children. There must be at least one remaining plan.
func (s *Store) Delete(id string) error {
	return s.transaction(func(tx *sql.Tx) error {
		// Lock this owner's selection before deleting. Two concurrent deletes
		// must not each count the other's uncommitted plan as a survivor.
		if _, err := tx.Exec("UPDATE preferences SET selected=selected WHERE owner_id=$1", s.owner); err != nil {
			return err
		}
		if err := tx.QueryRow("DELETE FROM plans WHERE id=$1 AND owner_id=$2 RETURNING id", id, s.owner).Scan(&id); err != nil {
			return missing(err)
		}
		// ON DELETE SET NULL only unsets the selection for the active plan.
		var selected sql.NullString
		err := tx.QueryRow(`UPDATE preferences
            SET selected=COALESCE(selected,(SELECT id FROM plans WHERE owner_id=$1 ORDER BY name,id LIMIT 1))
            WHERE owner_id=$2 RETURNING selected`, s.owner, s.owner).Scan(&selected)
		if err == nil && !selected.Valid {
			return fmt.Errorf("%w: keep at least one plan", ErrInvalid)
		}
		return err
	})
}

// Create adds a new default plan and makes it the active selection.
func (s *Store) Create(name string) (finance.Plan, error) {
	return s.create(finance.Default(time.Now().Year()), name)
}

// Duplicate copies a consistent snapshot into a new active plan with a separate ID.
func (s *Store) Duplicate(id, name string) (finance.Plan, error) {
	p, err := s.Get(id)
	if err != nil {
		return finance.Plan{}, err
	}
	return s.create(p, name)
}

func (s *Store) create(p finance.Plan, name string) (finance.Plan, error) {
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		p, err = insert(tx, s.owner, p, name)
		return err
	})
	return p, err
}

func validate(p finance.Plan) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

func insert(tx *sql.Tx, owner string, p finance.Plan, name string) (finance.Plan, error) {
	p.ID, p.Name, p.Revision = rand.Text(), strings.TrimSpace(name), 1
	if err := validate(p); err != nil {
		return finance.Plan{}, err
	}
	if _, err := tx.Exec(`INSERT INTO plans (owner_id,id,name,revision,start_year,life_age,fi_enabled,gross,state,
        inflation,withdrawal_rate,debt_rate,spending,fi_spending,retirement_spending)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, owner, p.ID, p.Name, p.Revision, p.Year, p.LifeAge, p.FIEnabled, p.Gross,
		p.State, p.Inflation, p.WithdrawalRate, p.DebtRate, p.Spending, p.FISpending, p.RetirementSpending); err != nil {
		return finance.Plan{}, err
	}
	if err := addChildren(tx, p); err != nil {
		return finance.Plan{}, err
	}
	_, err := tx.Exec("UPDATE preferences SET selected=$1 WHERE owner_id=$2", p.ID, owner)
	return p, err
}

// Save atomically replaces a plan whose revision still matches the stored version.
func (s *Store) Save(p finance.Plan) (finance.Plan, error) {
	p.Name = strings.TrimSpace(p.Name)
	if err := validate(p); err != nil {
		return finance.Plan{}, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		err := tx.QueryRow(`UPDATE plans SET name=$1,start_year=$2,life_age=$3,fi_enabled=$4,gross=$5,state=$6,
            inflation=$7,withdrawal_rate=$8,debt_rate=$9,spending=$10,fi_spending=$11,retirement_spending=$12,revision=revision+1
            WHERE id=$13 AND revision=$14 AND owner_id=$15 RETURNING revision`, p.Name, p.Year, p.LifeAge, p.FIEnabled, p.Gross,
			p.State, p.Inflation, p.WithdrawalRate, p.DebtRate, p.Spending, p.FISpending, p.RetirementSpending,
			p.ID, p.Revision, s.owner).Scan(&p.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			var revision int64
			if e := tx.QueryRow("SELECT revision FROM plans WHERE id=$1 AND owner_id=$2", p.ID, s.owner).Scan(&revision); e != nil {
				return missing(e)
			}
			return ErrConflict
		}
		if err != nil {
			return err
		}
		for _, query := range []string{
			"DELETE FROM people WHERE plan_id=$1",
			"DELETE FROM assets WHERE plan_id=$1",
			"DELETE FROM liabilities WHERE plan_id=$1",
		} {
			if _, err = tx.Exec(query, p.ID); err != nil {
				return err
			}
		}
		return addChildren(tx, p)
	})
	return p, err
}

func addChildren(tx *sql.Tx, p finance.Plan) error {
	for i, a := range p.People {
		if _, err := tx.Exec(`INSERT INTO people (plan_id,position,age,fi_age,retirement_age,income_growth,
            income,fi_income,retirement_income) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, p.ID, i, a.Age, a.FIAge, a.RetirementAge,
			a.Growth, a.Income, a.FIIncome, a.RetirementIncome); err != nil {
			return err
		}
	}
	for i, a := range p.Assets {
		if _, err := tx.Exec(`INSERT INTO assets (plan_id,position,name,type,amount,start_year,expected_return)
            VALUES ($1,$2,$3,$4,$5,$6,$7)`, p.ID, i, a.Name, a.Type, a.Amount, a.Start, a.Return); err != nil {
			return err
		}
	}
	for i, l := range p.Liabilities {
		if _, err := tx.Exec(`INSERT INTO liabilities (plan_id,position,name,type,amount,start_year,duration,rate)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, p.ID, i, l.Name, l.Type, l.Amount, l.Start, l.Duration, l.Rate); err != nil {
			return err
		}
	}
	return nil
}
