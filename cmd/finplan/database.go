package main

import (
	"errors"
	"os"
	"path/filepath"

	"finplan/internal/storage"
)

// openDatabase selects exactly one backend before creating any directories.
// Only the returned label is suitable for the startup banner.
func openDatabase(path string) (*storage.Store, string, error) {
	driver := os.Getenv("FINPLAN_DB_DRIVER")
	raw := os.Getenv("FINPLAN_DB_URL")
	switch driver {
	case "postgres":
		if path != "" {
			return nil, "", errors.New("omit --db and clear FINPLAN_DB_PATH when using PostgreSQL (Docker: -e FINPLAN_DB_PATH=)")
		}
		if raw == "" {
			return nil, "", errors.New("FINPLAN_DB_URL is required for PostgreSQL")
		}
		store, err := storage.OpenPostgres(raw)
		return store, "PostgreSQL", err
	case "", "sqlite":
		if raw != "" {
			return nil, "", errors.New("FINPLAN_DB_URL requires FINPLAN_DB_DRIVER=postgres")
		}
	default:
		return nil, "", errors.New("FINPLAN_DB_DRIVER must be sqlite or postgres")
	}

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, "", errors.New("cannot create SQLite directory, check FINPLAN_DB_PATH and permissions")
	}
	store, err := storage.Open(path)
	if err != nil {
		return nil, "", errors.New("cannot open SQLite database, check FINPLAN_DB_PATH, schema version and permissions")
	}
	return store, "SQLite", nil
}
