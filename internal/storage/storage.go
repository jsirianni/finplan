// Package storage persists plan inputs and preferences, never projections.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"finplan/internal/finance"

	"github.com/gofrs/flock"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // Register the SQLite driver with database/sql.
)

var (
	// ErrNotFound indicates that the requested plan does not exist.
	ErrNotFound = errors.New("plan not found")
	// ErrConflict signals that a newer revision has already been saved.
	ErrConflict = errors.New("plan has changed in another window")
	// ErrInvalid indicates an invalid input or operation.
	ErrInvalid     = errors.New("invalid input")
	errUnsupported = errors.New("unsupported database version")
)

// Store is bound to one owner for its lifetime. All owners share a connection pool.
type Store struct {
	db          *sql.DB
	owner       string
	authVersion int64
	limits      Limits
	postgres    bool
	keyClock    func() time.Time
	keyID       string
	mcpID       string
	acceptedAt  int64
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

// ErrSQLitePermissions is safe to report without exposing file paths.
var ErrSQLitePermissions = errors.New("unsafe SQLite permissions: use a trusted directory, verify ownership and links, then set the database and any sidecar files to mode 0600")

const sqlitePragmas = "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
const sqliteLockSuffix = ".migrate.lock"

// SQLiteFiles lists the database and sidecars reserved by a file-backed store.
func SQLiteFiles(path string) []string {
	return []string{path, path + "-journal", path + "-wal", path + "-shm", path + sqliteLockSuffix}
}

// ValidateSQLitePath checks the original spelling before Dir or Abs can
// collapse a symlink followed by ".." to a different database location.
func ValidateSQLitePath(path string) error {
	if strings.TrimSpace(path) == "" || strings.Contains(path, "://") || strings.Contains(path, "?") || strings.HasPrefix(path, "file:") {
		return fmt.Errorf("%w: expected a database file path", ErrInvalid)
	}
	for part := range strings.SplitSeq(filepath.ToSlash(path), "/") {
		if part == ".." {
			return fmt.Errorf("%w: specify the intended SQLite file directly without '..' path components", ErrInvalid)
		}
	}
	return nil
}

// Open creates or reopens a Finplan database. The parent directory must exist.
func Open(path string) (*Store, error) {
	return open(context.Background(), "sqlite", path, migrations)
}

func sqliteDSN(path string) (string, error) {
	if err := ValidateSQLitePath(path); err != nil {
		return "", err
	}
	if path == ":memory:" {
		return path + "?" + sqlitePragmas, nil
	}
	return sqliteFile(path)
}

func open(ctx context.Context, driver, path string, files fs.FS) (*Store, error) {
	dsn, err := sqliteDSN(path)
	if err != nil {
		return nil, err
	}
	if path != ":memory:" {
		// SQLite serializes writes, but Goose decides what to run before
		// beginning a write transaction. Serialize that decision across pools
		// and processes. Never unlink the sidecar while others may be waiting.
		guard := flock.New(path + sqliteLockSuffix)
		wait, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if _, err := guard.TryLockContext(wait, 25*time.Millisecond); err != nil {
			return nil, fmt.Errorf("lock SQLite migrations: %w", err)
		}
		defer func() { _ = guard.Close() }() // Release the migration lock on exit. No writes are buffered.
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	// Serialize SQLite transactions and support :memory:.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, owner: "local", limits: DefaultLimits()}
	if err = s.initialize(ctx, goose.DialectSQLite3, files); err != nil {
		return nil, fmt.Errorf("initialize database: %w", errors.Join(err, db.Close()))
	}
	return s, nil
}

// Close releases the database connection.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) transact(ctx context.Context, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // Preserve the operation error. Rollback after Commit returns sql.ErrTxDone.
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ForIdentity returns a view of this database for a verified external identity.
// The caller keeps the original Store open and closes it once at shutdown.
func (s *Store) ForIdentity(ctx context.Context, provider, issuer, subject string) (*Store, error) {
	if provider == "" || provider == "local" || issuer == "" || subject == "" {
		return nil, fmt.Errorf("%w: incomplete or reserved identity", ErrInvalid)
	}
	scoped := s.unscoped()
	err := s.transact(ctx, nil, func(tx *sql.Tx) error {
		var err error
		scoped.owner, err = user(ctx, tx, rand.Text(), provider, issuer, subject)
		if err != nil {
			return err
		}
		return accessResult(tx.QueryRowContext(ctx, "SELECT auth_version FROM users WHERE id=$1 AND NOT suspended", scoped.owner).Scan(&scoped.authVersion))
	})
	if err != nil {
		return nil, err
	}
	return scoped, nil
}

// Claim the identity before seeding it, in the same transaction. Concurrent
// logins can only create one user, one preferences row and one Baseline.
func user(ctx context.Context, tx *sql.Tx, id, provider, issuer, subject string) (string, error) {
	err := tx.QueryRowContext(ctx, `INSERT INTO users (id,provider,issuer,subject) VALUES ($1,$2,$3,$4)
        ON CONFLICT (provider,issuer,subject) DO NOTHING RETURNING id`, id, provider, issuer, subject).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE provider=$1 AND issuer=$2 AND subject=$3", provider, issuer, subject).Scan(&id)
		return id, err
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO preferences (owner_id,theme,real_terms) VALUES ($1,'light',false)", id); err != nil {
		return "", err
	}
	_, err = insert(ctx, tx, id, finance.Default(time.Now().Year()), "Baseline", Revision{Source: "baseline"})
	return id, err
}

// Preferences reads the current selection and display settings.
func (s *Store) Preferences(ctx context.Context) (Preferences, error) {
	var p Preferences
	err := s.db.QueryRowContext(ctx, "SELECT selected,theme,real_terms FROM preferences WHERE owner_id=$1", s.owner).Scan(&p.Selected, &p.Theme, &p.Real)
	return p, err
}

// SetPreferences saves display settings and selects an existing plan.
func (s *Store) SetPreferences(ctx context.Context, p Preferences) error {
	if p.Theme != "dark" && p.Theme != "light" {
		return fmt.Errorf("%w: theme must be dark or light", ErrInvalid)
	}
	return s.withSelectionLock(ctx, SavePreferences, func(tx *sql.Tx) error {
		return missing(tx.QueryRowContext(ctx, `UPDATE preferences SET selected=$1,theme=$2,real_terms=$3
            WHERE owner_id=$4 AND EXISTS (SELECT 1 FROM plans WHERE id=$5 AND owner_id=$6) RETURNING selected`,
			p.Selected, p.Theme, p.Real, s.owner, p.Selected, s.owner).Scan(&p.Selected))
	})
}

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Lock the owner's row in a separate statement. Under Read Committed the next
// statement then sees any deletion that committed while we waited. Concurrent
// deletes must also agree on which plans remain available for selection.
func (s *Store) withSelectionLock(ctx context.Context, op Operation, fn func(*sql.Tx) error) error {
	return s.mutate(ctx, op, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE preferences SET selected=selected WHERE owner_id=$1", s.owner); err != nil {
			return err
		}
		return fn(tx)
	})
}

// Delete removes a plan and its children. There must be at least one remaining plan.
func (s *Store) Delete(ctx context.Context, id string) error {
	return s.withSelectionLock(ctx, DeletePlan, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "DELETE FROM plans WHERE id=$1 AND owner_id=$2 RETURNING id", id, s.owner).Scan(&id); err != nil {
			return missing(err)
		}
		// ON DELETE SET NULL only unsets the selection for the active plan.
		var selected sql.NullString
		err := tx.QueryRowContext(ctx, `UPDATE preferences
            SET selected=COALESCE(selected,(SELECT id FROM plans WHERE owner_id=$1 ORDER BY name,id LIMIT 1))
            WHERE owner_id=$2 RETURNING selected`, s.owner, s.owner).Scan(&selected)
		if err == nil && !selected.Valid {
			return fmt.Errorf("%w: keep at least one plan", ErrInvalid)
		}
		return err
	})
}

// Create adds a new default plan and makes it the active selection.
func (s *Store) Create(ctx context.Context, name string) (finance.Plan, error) {
	return s.create(ctx, CreatePlan, finance.Default(time.Now().Year()), name)
}

// Duplicate copies a consistent snapshot into a new active plan with a separate ID.
func (s *Store) Duplicate(ctx context.Context, id, name string) (finance.Plan, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return finance.Plan{}, err
	}
	return s.create(ctx, DuplicatePlan, p, name)
}

func (s *Store) create(ctx context.Context, op Operation, p finance.Plan, name string) (finance.Plan, error) {
	// The selection lock serializes creates and duplicates across connections.
	// A separate statement sees the previous writer's commit on PostgreSQL.
	err := s.withSelectionLock(ctx, op, func(tx *sql.Tx) error {
		if s.owner != "local" {
			var full bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM plans WHERE owner_id=$1 LIMIT 1 OFFSET $2)`, s.owner, s.limits.Plans-1).Scan(&full); err != nil {
				return err
			}
			if full {
				return ErrPlanLimit
			}
		}
		var err error
		p, err = insert(ctx, tx, s.owner, p, name, s.revisionSource(0))
		return err
	})
	return p, err
}

func validate(p finance.Plan) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	return nil
}

func insert(ctx context.Context, tx *sql.Tx, owner string, p finance.Plan, name string, source Revision) (finance.Plan, error) {
	p.ID, p.Name, p.Revision = rand.Text(), strings.TrimSpace(name), 1
	if err := validate(p); err != nil {
		return finance.Plan{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO plans (owner_id,id,name,revision,start_year,life_age,fi_enabled,gross,state,
        inflation,withdrawal_rate,debt_rate,spending,fi_spending,retirement_spending)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`, owner, p.ID, p.Name, p.Revision, p.Year, p.LifeAge, p.FIEnabled, p.Gross,
		p.State, p.Inflation, p.WithdrawalRate, p.DebtRate, p.Spending, p.FISpending, p.RetirementSpending); err != nil {
		return finance.Plan{}, err
	}
	if err := writeInputs(ctx, tx, p, source); err != nil {
		return finance.Plan{}, err
	}
	_, err := tx.ExecContext(ctx, "UPDATE preferences SET selected=$1 WHERE owner_id=$2", p.ID, owner)
	return p, err
}

// Save atomically replaces a plan whose revision still matches the stored version.
func (s *Store) Save(ctx context.Context, p finance.Plan) (finance.Plan, error) {
	return s.SaveRevision(ctx, p, SavePlan, 0)
}

// SaveRevision commits a complete candidate and its history under one revision
// check. A positive restoreRevision identifies the older inputs to verify.
func (s *Store) SaveRevision(ctx context.Context, p finance.Plan, op Operation, restoreRevision int64) (finance.Plan, error) {
	if !op.savesPlan() || restoreRevision < 0 || restoreRevision > 0 && (op != SavePlan || !s.canReadRevisions() || restoreRevision >= p.Revision) {
		return finance.Plan{}, ErrInvalid
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Assets == nil {
		p.Assets = []finance.Asset{}
	}
	if p.Liabilities == nil {
		p.Liabilities = []finance.Liability{}
	}
	if err := validate(p); err != nil {
		return finance.Plan{}, err
	}
	err := s.mutate(ctx, op, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE plans SET name=$1,start_year=$2,life_age=$3,fi_enabled=$4,gross=$5,state=$6,
            inflation=$7,withdrawal_rate=$8,debt_rate=$9,spending=$10,fi_spending=$11,retirement_spending=$12,revision=revision+1
            WHERE id=$13 AND revision=$14 AND owner_id=$15 AND (NOT $16 OR name=$1) RETURNING revision`, p.Name, p.Year, p.LifeAge, p.FIEnabled, p.Gross,
			p.State, p.Inflation, p.WithdrawalRate, p.DebtRate, p.Spending, p.FISpending, p.RetirementSpending,
			p.ID, p.Revision, s.owner, restoreRevision > 0).Scan(&p.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			var revision int64
			if e := tx.QueryRowContext(ctx, "SELECT revision FROM plans WHERE id=$1 AND owner_id=$2", p.ID, s.owner).Scan(&revision); e != nil {
				return missing(e)
			}
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if restoreRevision > 0 {
			if err := verifyRestore(ctx, tx, p, restoreRevision); err != nil {
				return err
			}
		}
		for _, query := range []string{
			"DELETE FROM people WHERE plan_id=$1",
			"DELETE FROM assets WHERE plan_id=$1",
			"DELETE FROM liabilities WHERE plan_id=$1",
		} {
			if _, err = tx.ExecContext(ctx, query, p.ID); err != nil {
				return err
			}
		}
		return writeInputs(ctx, tx, p, s.revisionSource(restoreRevision))
	})
	return p, err
}

func addChildren(ctx context.Context, tx *sql.Tx, p finance.Plan) error {
	if err := insertRows(ctx, tx, `INSERT INTO people (plan_id,position,age,fi_age,retirement_age,income_growth,
        income,fi_income,retirement_income)`, p.People, func(i int, person finance.Person) []any {
		return []any{p.ID, i, person.Age, person.FIAge, person.RetirementAge, person.Growth,
			person.Income, person.FIIncome, person.RetirementIncome}
	}); err != nil {
		return err
	}
	if err := insertRows(ctx, tx, `INSERT INTO assets (plan_id,position,name,type,amount,start_year,expected_return)`,
		p.Assets, func(i int, a finance.Asset) []any {
			return []any{p.ID, i, a.Name, a.Type, a.Amount, a.Start, a.Return}
		}); err != nil {
		return err
	}
	return insertRows(ctx, tx, `INSERT INTO liabilities (plan_id,position,name,type,amount,start_year,duration,rate)`,
		p.Liabilities, func(i int, l finance.Liability) []any {
			return []any{p.ID, i, l.Name, l.Type, l.Amount, l.Start, l.Duration, l.Rate}
		})
}

// Plan validation bounds each table to at most 256 rows (2,048 parameters).
// Only the placeholders are generated. All input values stay in the argument list.
func insertRows[T any](ctx context.Context, tx *sql.Tx, statement string, rows []T, values func(int, T) []any) error {
	if len(rows) == 0 {
		return nil
	}
	var query strings.Builder
	query.WriteString(statement)
	query.WriteString(" VALUES ")
	var args []any
	for i, row := range rows {
		if i > 0 {
			query.WriteByte(',')
		}
		query.WriteByte('(')
		for j, value := range values(i, row) {
			if j > 0 {
				query.WriteByte(',')
			}
			args = append(args, value)
			fmt.Fprintf(&query, "$%d", len(args))
		}
		query.WriteByte(')')
	}
	_, err := tx.ExecContext(ctx, query.String(), args...)
	return err
}
