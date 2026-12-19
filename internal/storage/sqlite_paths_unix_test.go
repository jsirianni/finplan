//go:build unix

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

// Snapshot the whole fixture, including the parent and the second name of
// each hard link. New files (in particular a migration lock) also fail this check.
func assertSQLiteRefused(t *testing.T, dir string) {
	t.Helper()
	type entry struct {
		mode            os.FileMode
		uid, gid, links uint64
		contents        string
	}
	snapshot := func() map[string]entry {
		t.Helper()
		result := make(map[string]entry)
		check(t, filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			stat := info.Sys().(*syscall.Stat_t)
			var data []byte
			if !info.IsDir() {
				data, err = os.ReadFile(path) // #nosec G304 G122 -- Walk only this test's private SQLite directory.
				if err != nil {
					return err
				}
			}
			links := uint64(stat.Nlink) //nolint:unconvert // Nlink is uint32 on linux/arm64 and uint64 on linux/amd64.
			result[path] = entry{info.Mode(), uint64(stat.Uid), uint64(stat.Gid), links, string(data)}
			return nil
		}))
		return result
	}
	before := snapshot()
	s, err := Open(filepath.Join(dir, "plans.db"))
	if s != nil {
		check(t, s.Close())
	}
	expect(t, err, ErrSQLitePermissions)
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("SQLite initialization changed rejected paths: before %+v, after %+v", before, after)
	}
}

func TestSQLiteParentMode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    os.FileMode
		allowed bool
	}{
		{"private", 0700, true},
		{"group writable", 0720, false},
		{"world writable", 0702, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep even the writable cases inside a private ancestor.
			dir := filepath.Join(t.TempDir(), "data")
			check(t, os.Mkdir(dir, 0700))
			check(t, os.Chmod(dir, tc.mode))
			if tc.allowed {
				_ = prefs(t, mustOpen(t, filepath.Join(dir, "plans.db")))
				return
			}
			assertSQLiteRefused(t, dir)
		})
	}
}

func TestSQLiteHardLinks(t *testing.T) {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm", ".migrate.lock"} {
		t.Run("plans.db"+suffix, func(t *testing.T) {
			dir := t.TempDir()
			db := filepath.Join(dir, "plans.db")
			if suffix != "" {
				check(t, os.WriteFile(db, nil, 0600))
			}
			check(t, os.WriteFile(db+suffix, []byte("untouched"), 0600))
			check(t, os.Link(db+suffix, filepath.Join(dir, "other")))
			assertSQLiteRefused(t, dir)
		})
	}
}

func TestSQLiteForeignOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires permission to assign a foreign UID in the temporary fixture")
	}
	for _, name := range []string{".", "plans.db", "plans.db-wal"} {
		t.Run("owner-"+name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			check(t, os.Mkdir(dir, 0700))
			check(t, os.WriteFile(filepath.Join(dir, "plans.db"), nil, 0600))
			if name != "." {
				check(t, os.WriteFile(filepath.Join(dir, name), []byte("untouched"), 0600))
			}
			err := os.Chown(filepath.Join(dir, name), 1, -1)
			if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EINVAL) {
				t.Skip("cannot assign a foreign UID in this environment")
			}
			check(t, err)
			assertSQLiteRefused(t, dir)
		})
	}
}
