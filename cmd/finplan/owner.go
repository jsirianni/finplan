package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"finplan/internal/config"
	"finplan/internal/storage"
)

func manageOwner(ctx context.Context, operation, subject string, d config.Database, logs runtimeLogs) error {
	db, label, err := openOwnerDatabase(d) //nolint:contextcheck // Schema setup completes independently. Cancellation applies to SetSuspended below.
	if err != nil {
		return logs.failure(err.Error())
	}
	defer logs.closeResource(db, "database")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = db.SetSuspended(ctx, "google", "https://accounts.google.com", subject, operation == "suspend")
	if errors.Is(err, storage.ErrUnknownOwner) {
		return logs.failure("unknown Google subject in this database")
	}
	if err != nil {
		return logs.failure("cannot update owner access")
	}
	logs.out.Info("owner access updated", "operation", operation, "database", label)
	return nil
}

func openOwnerDatabase(d config.Database) (*storage.Store, string, error) {
	if d.Driver == "postgres" {
		return openPostgres(d.URL)
	}
	path := d.Path
	missing := errors.New("set FINPLAN_DATABASE_PATH to the existing SQLite database")
	if path == "" {
		return nil, "", missing
	}
	dir, name := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", missing
	}
	defer func() { _ = root.Close() }() // Read-only directory handle, no writes to flush.
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", missing
	}
	return openSQLite(path)
}
