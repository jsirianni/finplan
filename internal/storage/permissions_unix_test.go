//go:build unix

package storage

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func checkSQLiteMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	check(t, err)
	if info.Mode() != want {
		t.Fatalf("%s mode %v, want %v", path, info.Mode(), want)
	}
}

func TestSQLitePrivateFiles(t *testing.T) {
	// Umask is process-wide. Keep this test serial.
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)

	// Match the image's /data/finplan.db layout on an existing volume.
	dir := filepath.Join(t.TempDir(), "data")
	check(t, os.Mkdir(dir, 0o755))
	path := filepath.Join(dir, "finplan.db")
	s := mustOpen(t, path)
	checkSQLiteMode(t, path, 0o600)
	checkSQLiteMode(t, path+sqliteLockSuffix, 0o600)
	before := prefs(t, s)

	// A rollback journal normally disappears at commit or rollback.
	runSQL(t, s.db, "PRAGMA journal_mode=DELETE")
	tx, err := s.db.BeginTx(t.Context(), nil)
	check(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(t.Context(), "UPDATE preferences SET theme='dark'")
	check(t, err)
	checkSQLiteMode(t, path+"-journal", 0o600)
	check(t, tx.Rollback())

	runSQL(t, s.db, "PRAGMA journal_mode=WAL")
	runSQL(t, s.db, "UPDATE preferences SET theme='dark'")
	checkSQLiteMode(t, path+"-wal", 0o600)
	checkSQLiteMode(t, path+"-shm", 0o600)
	check(t, s.Close())

	reopened := mustOpen(t, path)
	before.Theme = "dark"
	if got := prefs(t, reopened); got != before {
		t.Fatalf("reopened preferences %+v, want %+v", got, before)
	}
	checkSQLiteMode(t, path, 0o600)
	checkSQLiteMode(t, dir, os.ModeDir|0o755)
}

func TestSQLiteRejectsUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []os.FileMode{0o640, 0o644, 0o660} {
		path := filepath.Join(dir, mode.String()+".db")
		check(t, os.WriteFile(path, nil, 0o600))
		check(t, os.Chmod(path, mode))
		_, err := Open(path)
		expect(t, err, ErrSQLitePermissions)
		checkSQLiteMode(t, path, mode)
		info, err := os.Stat(path)
		check(t, err)
		if info.Size() != 0 {
			t.Fatal("initialized a database with unsafe permissions")
		}
	}

	target := filepath.Join(dir, "private.db")
	link := filepath.Join(dir, "link.db")
	check(t, os.WriteFile(target, nil, 0o600))
	check(t, os.Symlink(target, link))
	_, err := Open(link)
	expect(t, err, ErrSQLitePermissions)
	got, err := os.Readlink(link)
	check(t, err)
	info, err := os.Stat(target)
	check(t, err)
	if got != target || info.Size() != 0 || info.Mode() != 0o600 {
		t.Fatal("modified the link or its target")
	}
}

func TestSQLiteRejectsLinkedSidecars(t *testing.T) {
	for _, suffix := range []string{"-journal", "-wal", "-shm", sqliteLockSuffix} {
		path := filepath.Join(t.TempDir(), "accounts.db")
		check(t, os.WriteFile(path, nil, 0600))
		check(t, os.Symlink("elsewhere", path+suffix))
		_, err := Open(path)
		expect(t, err, ErrSQLitePermissions)
	}
}

func TestSQLiteSymlinkParentTraversal(t *testing.T) {
	app, data := t.TempDir(), t.TempDir()
	live := filepath.Join(data, "live")
	check(t, os.Mkdir(live, 0700))
	link := filepath.Join(app, "current")
	check(t, os.Symlink(live, link))
	original := filepath.Join(data, "plans.db")
	db := mustOpen(t, original)
	before := prefs(t, db)
	check(t, db.Close())

	// Joining or cleaning the suffix here would erase the ambiguity.
	_, err := Open(link + "/../plans.db")
	expect(t, err, ErrInvalid)
	if _, err := os.Lstat(filepath.Join(app, "plans.db")); !os.IsNotExist(err) {
		t.Fatal("created a database in the lexical parent", err)
	}
	if got := prefs(t, mustOpen(t, original)); got != before {
		t.Fatal("original database changed")
	}
}
