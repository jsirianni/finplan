package main

import (
	"errors"
	"os"
	"path/filepath"

	"finplan/internal/storage"
)

// openDatabase selects exactly one backend before creating any directories.
// Only the returned label is suitable for the startup log.
func openDatabase(path string) (*storage.Store, string, error) {
	raw, err := postgresURL(path)
	if err != nil {
		return nil, "", err
	}
	if raw != "" {
		return openPostgres(raw)
	}
	if err := storage.ValidateSQLitePath(path); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, "", errors.New("cannot create SQLite directory, check FINPLAN_DB_PATH and permissions")
	}
	return openSQLite(path)
}

// postgresURL validates the backend settings and returns an empty URL for SQLite.
func postgresURL(path string) (string, error) {
	driver := os.Getenv("FINPLAN_DB_DRIVER")
	raw := os.Getenv("FINPLAN_DB_URL")
	switch driver {
	case "postgres":
		if path != "" {
			return "", errors.New("omit --db and clear FINPLAN_DB_PATH when using PostgreSQL (Docker: -e FINPLAN_DB_PATH=)")
		}
		if raw == "" {
			return "", errors.New("FINPLAN_DB_URL is required for PostgreSQL")
		}
	case "", "sqlite":
		if raw != "" {
			return "", errors.New("FINPLAN_DB_URL requires FINPLAN_DB_DRIVER=postgres")
		}
	default:
		return "", errors.New("FINPLAN_DB_DRIVER must be sqlite or postgres")
	}
	return raw, nil
}

func openPostgres(raw string) (*storage.Store, string, error) {
	store, err := storage.OpenPostgres(raw)
	return store, "PostgreSQL", err
}

func openSQLite(path string) (*storage.Store, string, error) {
	store, err := storage.Open(path)
	if errors.Is(err, storage.ErrSQLitePermissions) {
		return nil, "", storage.ErrSQLitePermissions
	}
	if err != nil {
		return nil, "", errors.New("cannot open SQLite database, check FINPLAN_DB_PATH, schema version and permissions")
	}
	return store, "SQLite", nil
}
