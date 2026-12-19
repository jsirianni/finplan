package main

import (
	"errors"
	"os"
	"path/filepath"

	"finplan/internal/config"
	"finplan/internal/storage"
)

// Only the returned label is suitable for the startup log.
func openDatabase(d config.Database) (*storage.Store, string, error) {
	if d.Driver == "postgres" {
		return openPostgres(d.URL)
	}
	if err := os.MkdirAll(filepath.Dir(d.Path), 0700); err != nil {
		return nil, "", errors.New("cannot create SQLite directory, check FINPLAN_DATABASE_PATH and permissions")
	}
	return openSQLite(d.Path)
}

func openPostgres(raw string) (*storage.Store, string, error) {
	store, err := storage.OpenPostgres(raw)
	return store, "PostgreSQL", err
}

func openSQLite(path string) (*storage.Store, string, error) {
	store, err := storage.Open(path)
	if err != nil {
		return nil, "", sqliteOpenError(err)
	}
	return store, "SQLite", nil
}

// Report actionable permissions advice without exposing paths from the driver.
func sqliteOpenError(err error) error {
	if errors.Is(err, storage.ErrSQLitePermissions) {
		return storage.ErrSQLitePermissions
	}
	return errors.New("cannot open SQLite database, check FINPLAN_DATABASE_PATH, schema version and permissions")
}
