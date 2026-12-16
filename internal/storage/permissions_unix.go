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
	absolute, err := filepath.Abs(path)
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
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()

	if entry, err := root.Lstat(name); err == nil && !entry.Mode().IsRegular() {
		return "", ErrSQLitePermissions
	}
	// O_EXCL never opens an existing file or follows a final symlink.
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}

	for _, suffix := range []string{"", "-journal", "-wal", "-shm", sqliteLockSuffix} {
		info, err := root.Lstat(name + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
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
