package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"finplan/internal/storage"
)

func manageOwner(ctx context.Context, args []string, logs runtimeLogs) error {
	if len(args) != 2 || (args[0] != "suspend" && args[0] != "enable") || strings.TrimSpace(args[1]) == "" {
		return logs.failure("usage: finplan owner suspend|enable GOOGLE_SUBJECT")
	}
	db, label, err := openOwnerDatabase(os.Getenv("FINPLAN_DB_PATH"))
	if err != nil {
		return logs.failure(err.Error())
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = db.SetSuspended(ctx, "google", "https://accounts.google.com", args[1], args[0] == "suspend")
	if errors.Is(err, storage.ErrUnknownOwner) {
		return logs.failure("unknown Google subject in this database")
	}
	if err != nil {
		return logs.failure("cannot update owner access")
	}
	logs.out.Info("owner access updated", "operation", args[0], "database", label)
	return nil
}

func openOwnerDatabase(path string) (*storage.Store, string, error) {
	raw, err := postgresURL(path)
	if err != nil {
		return nil, "", err
	}
	if raw != "" {
		return openPostgres(raw)
	}
	missing := errors.New("set FINPLAN_DB_PATH to the existing SQLite database")
	if slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "..") {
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
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", missing
	}
	return openSQLite(path)
}
