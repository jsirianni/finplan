// Package storage persists plan inputs and preferences, never projections.
package storage

import (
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
	ErrInvalid = errors.New("invalid input")
)

//go:embed 001_initial.sql
var initialSchema string

// Store persists plans and preferences in a local database.
type Store struct{ db *sql.DB }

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
	if path == "" || strings.Contains(path, "?") || strings.HasPrefix(path, "file:") {
		return nil, fmt.Errorf("%w: expected a database file path", ErrInvalid)
	}
	return open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
}

func open(driver, dsn string) (*Store, error) {
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	// Serialize reads and writes for a single local user and support :memory:.
	db.SetMaxOpenConns(1)
	s := &Store{db}
	if err = s.transaction(migrate); err != nil {
		return nil, fmt.Errorf("initialize database: %w", errors.Join(err, db.Close()))
	}
	return s, nil
}

// Close releases the database connection.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) transaction(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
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
		if _, err := insert(tx, finance.Default(time.Now().Year()), "Baseline"); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO schema_migrations (version) VALUES (1)")
		return err
	case 1:
		return nil
	default:
		return fmt.Errorf("unsupported database version %d", version)
	}
}

// Preferences reads the current selection and display settings.
func (s *Store) Preferences() (Preferences, error) {
	var p Preferences
	err := s.db.QueryRow("SELECT selected,theme,real_terms FROM preferences WHERE singleton=1").Scan(&p.Selected, &p.Theme, &p.Real)
	return p, err
}

// SetPreferences saves display settings and selects an existing plan.
func (s *Store) SetPreferences(p Preferences) error {
	if p.Theme != "dark" && p.Theme != "light" {
		return fmt.Errorf("%w: theme must be dark or light", ErrInvalid)
	}
	return missing(s.db.QueryRow(`UPDATE preferences SET selected=?,theme=?,real_terms=?
        WHERE singleton=1 AND EXISTS (SELECT 1 FROM plans WHERE id=?) RETURNING selected`,
		p.Selected, p.Theme, p.Real, p.Selected).Scan(&p.Selected))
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
		if err := tx.QueryRow("DELETE FROM plans WHERE id=? RETURNING id", id).Scan(&id); err != nil {
			return missing(err)
		}
		// ON DELETE SET NULL only unsets the selection for the active plan.
		var selected sql.NullString
		err := tx.QueryRow(`UPDATE preferences
            SET selected=COALESCE(selected,(SELECT id FROM plans ORDER BY name,id LIMIT 1))
            WHERE singleton=1 RETURNING selected`).Scan(&selected)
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
		p, err = insert(tx, p, name)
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

func insert(tx *sql.Tx, p finance.Plan, name string) (finance.Plan, error) {
	p.ID, p.Name, p.Revision = rand.Text(), strings.TrimSpace(name), 1
	if err := validate(p); err != nil {
		return finance.Plan{}, err
	}
	if _, err := tx.Exec(`INSERT INTO plans (id,name,revision,start_year,life_age,fi_enabled,gross,state,
        inflation,withdrawal_rate,debt_rate,spending,fi_spending,retirement_spending)
        VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Name, p.Revision, p.Year, p.LifeAge, p.FIEnabled, p.Gross,
		p.State, p.Inflation, p.WithdrawalRate, p.DebtRate, p.Spending, p.FISpending, p.RetirementSpending); err != nil {
		return finance.Plan{}, err
	}
	if err := addChildren(tx, p); err != nil {
		return finance.Plan{}, err
	}
	_, err := tx.Exec("UPDATE preferences SET selected=? WHERE singleton=1", p.ID)
	return p, err
}

// Save atomically replaces a plan whose revision still matches the stored version.
func (s *Store) Save(p finance.Plan) (finance.Plan, error) {
	p.Name = strings.TrimSpace(p.Name)
	if err := validate(p); err != nil {
		return finance.Plan{}, err
	}
	err := s.transaction(func(tx *sql.Tx) error {
		err := tx.QueryRow(`UPDATE plans SET name=?,start_year=?,life_age=?,fi_enabled=?,gross=?,state=?,
            inflation=?,withdrawal_rate=?,debt_rate=?,spending=?,fi_spending=?,retirement_spending=?,revision=revision+1
            WHERE id=? AND revision=? RETURNING revision`, p.Name, p.Year, p.LifeAge, p.FIEnabled, p.Gross,
			p.State, p.Inflation, p.WithdrawalRate, p.DebtRate, p.Spending, p.FISpending, p.RetirementSpending,
			p.ID, p.Revision).Scan(&p.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			var revision int64
			if e := tx.QueryRow("SELECT revision FROM plans WHERE id=?", p.ID).Scan(&revision); e != nil {
				return missing(e)
			}
			return ErrConflict
		}
		if err != nil {
			return err
		}
		for _, query := range []string{
			"DELETE FROM people WHERE plan_id=?",
			"DELETE FROM assets WHERE plan_id=?",
			"DELETE FROM liabilities WHERE plan_id=?",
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
            income,fi_income,retirement_income) VALUES (?,?,?,?,?,?,?,?,?)`, p.ID, i, a.Age, a.FIAge, a.RetirementAge,
			a.Growth, a.Income, a.FIIncome, a.RetirementIncome); err != nil {
			return err
		}
	}
	for i, a := range p.Assets {
		if _, err := tx.Exec(`INSERT INTO assets (plan_id,position,name,type,amount,start_year,expected_return)
            VALUES (?,?,?,?,?,?,?)`, p.ID, i, a.Name, a.Type, a.Amount, a.Start, a.Return); err != nil {
			return err
		}
	}
	for i, l := range p.Liabilities {
		if _, err := tx.Exec(`INSERT INTO liabilities (plan_id,position,name,type,amount,start_year,duration,rate)
            VALUES (?,?,?,?,?,?,?,?)`, p.ID, i, l.Name, l.Type, l.Amount, l.Start, l.Duration, l.Rate); err != nil {
			return err
		}
	}
	return nil
}
