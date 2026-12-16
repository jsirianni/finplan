package storage

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

// initialize uses the store's pool. Closing the provider would close that pool.
func (s *Store) initialize(ctx context.Context, dialect goose.Dialect, files fs.FS, options ...goose.ProviderOption) error {
	dir, err := fs.Sub(files, "migrations")
	if err != nil {
		return err
	}
	// Keep driver errors and SQL out of the process logs.
	options = append(options, goose.WithDisableGlobalRegistry(true), goose.WithSlog(slog.New(slog.DiscardHandler)))
	provider, err := goose.NewProvider(dialect, s.db, dir, options...)
	if err != nil {
		return err
	}
	current, target, err := provider.GetVersions(ctx)
	if err != nil {
		return err
	}
	if current > target {
		return fmt.Errorf("%w %d (maximum %d)", errUnsupported, current, target)
	}
	if _, err := provider.Up(ctx); err != nil {
		return err
	}

	// Seed against the current schema. A failed seed can be retried on the next
	// open, and an existing identity keeps its original plan and preferences.
	return s.transact(ctx, nil, func(tx *sql.Tx) error {
		_, err := user(ctx, tx, "local", "local", "local", "local")
		return err
	})
}
