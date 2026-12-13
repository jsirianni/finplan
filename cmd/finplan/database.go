package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"finplan/internal/storage"
)

// openDatabase selects exactly one backend before creating any directories.
// Only the returned label is suitable for the startup banner.
func openDatabase(flagPath string, configDir func() (string, error)) (*storage.Store, string, error) {
	driver := os.Getenv("FINPLAN_DB_DRIVER")
	path := os.Getenv("FINPLAN_DB_PATH")
	raw := os.Getenv("FINPLAN_DB_URL")
	switch driver {
	case "postgres":
		if flagPath != "" || path != "" {
			return nil, "", errors.New("remove --db and FINPLAN_DB_PATH when using PostgreSQL")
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

	if flagPath != "" {
		path = flagPath
	}
	if path == "" {
		root, err := configDir()
		if err != nil {
			return nil, "", err
		}
		path = filepath.Join(root, "finplan", "finplan.db")
	}
	if strings.TrimSpace(path) == "" || strings.Contains(path, "://") || strings.Contains(path, "?") || strings.HasPrefix(path, "file:") {
		return nil, "", errors.New("FINPLAN_DB_PATH or --db must be a SQLite file path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, "", err
	}
	store, err := storage.Open(path)
	return store, path, err
}
