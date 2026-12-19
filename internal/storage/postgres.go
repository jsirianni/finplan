package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const migrationLockID = 0x66696e706c616e // "finplan"

// OpenPostgres opens a bounded pool and initializes the same schema as SQLite.
// Driver errors may contain credentials or connection details. Report the stage
// that failed without returning those errors to the startup logger.
func OpenPostgres(raw string) (*Store, error) {
	config, err := postgresConfig(raw)
	if err != nil {
		return nil, err
	}
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(10)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close() // Keep the original failure and redact driver details.
		return nil, errors.New("cannot connect to PostgreSQL: check FINPLAN_DATABASE_URL, credentials, TLS and network access")
	}
	s := &Store{db: db, postgres: true, owner: "local", limits: DefaultLimits()}
	if err := s.initializePostgres(ctx, migrations); err != nil {
		_ = db.Close() // Keep the original failure and redact driver details.
		if errors.Is(err, errUnsupported) {
			return nil, err
		}
		return nil, errors.New("PostgreSQL migration failed: check schema permissions, existing tables and locks")
	}
	return s, nil
}

func (s *Store) initializePostgres(ctx context.Context, files fs.FS) error {
	// Goose's inner lock skips version reads and the no-pending path.
	// Reserve one pool connection solely for the lock. Goose and seeding
	// commit on another connection while this transaction holds the lock.
	return s.transact(ctx, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLockID); err != nil {
			return err
		}
		return s.initialize(ctx, goose.DialectPostgres, files)
	})
}

func postgresConfig(raw string) (*pgx.ConnConfig, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		u.Hostname() == "" || strings.TrimSpace(u.User.Username()) == "" ||
		strings.Trim(u.Path, "/ ") == "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: FINPLAN_DATABASE_URL needs a postgres URL with user, host and database", ErrInvalid)
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid FINPLAN_DATABASE_URL query", ErrInvalid)
	}
	for key, values := range q {
		switch key {
		case "sslmode", "sslrootcert", "sslcert", "sslkey", "search_path":
			if len(values) == 1 && values[0] != "" {
				continue
			}
		}
		return nil, fmt.Errorf("%w: unsupported, empty or repeated FINPLAN_DATABASE_URL parameter", ErrInvalid)
	}
	switch q.Get("sslmode") {
	case "":
		q.Set("sslmode", "verify-full")
	case "verify-full", "require", "disable":
	default:
		return nil, fmt.Errorf("%w: FINPLAN_DATABASE_URL sslmode must be verify-full, require or disable", ErrInvalid)
	}
	u.RawQuery = q.Encode()
	config, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, fmt.Errorf("%w: check FINPLAN_DATABASE_URL port and TLS settings", ErrInvalid)
	}
	config.ConnectTimeout = 5 * time.Second
	config.RuntimeParams["statement_timeout"] = "30000"
	// UPDATE ... WHERE revision=... must recheck the winner's revision after
	// a row lock wait. Get explicitly requests a consistent multi-query snapshot.
	config.RuntimeParams["default_transaction_isolation"] = "read committed"
	return config, nil
}
