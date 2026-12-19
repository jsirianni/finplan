//go:build unix

package storage

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
)

// SQLite opens files by name. Only use a directory where other users cannot
// replace checked entries between creation and the driver's subsequent opens.
func sqliteFile(path string) (string, error) {
	return prepareSQLiteFile(path, filepath.Abs, os.OpenRoot, (*os.File).Close)
}

// Pass these operations per call so tests can exercise failures without
// changing the working directory or racing another process.
func prepareSQLiteFile(path string, abs func(string) (string, error), openRoot func(string) (*os.Root, error), closeFile func(*os.File) error) (string, error) {
	absolute, err := abs(path)
	if err != nil {
		return "", err
	}
	dir, name := filepath.Dir(absolute), filepath.Base(absolute)
	parent, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	owner, ok := parent.Sys().(*syscall.Stat_t)
	if !ok || (owner.Uid != 0 && int(owner.Uid) != os.Geteuid()) || !parent.IsDir() || parent.Mode().Perm()&0022 != 0 {
		return "", ErrSQLitePermissions
	}
	root, err := openRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }() // Read-only directory handle, no writes to flush.

	if entry, err := root.Lstat(name); err == nil && !entry.Mode().IsRegular() {
		return "", ErrSQLitePermissions
	}
	// O_EXCL never opens an existing file or follows a final symlink.
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err = closeFile(f); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}

	for _, file := range SQLiteFiles(name) {
		info, err := root.Lstat(file)
		if file != name && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 ||
			int(stat.Uid) != os.Geteuid() || stat.Nlink != 1 {
			return "", ErrSQLitePermissions
		}
	}

	// Disable automatic creation by SQLite, including on later pool opens.
	u := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=rw&" + sqlitePragmas}
	return u.String(), nil
}
