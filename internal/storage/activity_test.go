package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finplan/internal/testutil"
)

func allowIssue() error { return nil }

func issueKey(t *testing.T, owner *Store, seconds int64) (APIKey, string) {
	t.Helper()
	key, secret, err := owner.CreateAPIKey(t.Context(), "Example", 63, seconds, allowIssue)
	check(t, err)
	if key.Status != "active" || !key.LastUsedAt.IsZero() || key.ExpiresAt.Sub(key.CreatedAt) != time.Duration(seconds)*time.Second {
		t.Fatal("issuance metadata")
	}
	return key, secret
}

func admit(t *testing.T, db *Store, secret string) *Store {
	t.Helper()
	s, _, err := db.ForAPIKey(t.Context(), secret)
	check(t, err)
	return s
}

func TestKeyLifetimeAndHistory(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		now := time.UnixMilli(1800000000123)
		clock := func() time.Time { return now }
		db := open().WithKeyClock(clock).WithLimits(Limits{Plans: 5, Keys: 1})
		alice := func() *Store {
			a, err := db.ForIdentity(ctx, "test", "issuer", "alice")
			check(t, err)
			return a
		}
		owner := alice()
		for _, seconds := range []int64{900, 3600, 86400, 604800, 2592000, 7776000} {
			key, secret := issueKey(t, owner, seconds)
			now = key.CreatedAt.Add(-time.Millisecond)
			_, _, err := db.ForAPIKey(ctx, secret)
			expect(t, err, ErrAPIKeyNotFound)
			now = key.CreatedAt
			early := admit(t, db, secret)
			now = key.ExpiresAt.Add(-time.Millisecond)
			last := admit(t, db, secret)
			_, _, err = owner.CreateAPIKey(ctx, "Extra", 1, 900, allowIssue)
			expect(t, err, ErrKeyLimit)
			now = key.ExpiresAt
			_, _, err = db.ForAPIKey(ctx, secret)
			expect(t, err, ErrAPIKeyNotFound)
			expect(t, owner.RevokeAPIKey(ctx, key.ID), ErrAPIKeyNotFound)
			check(t, last.RecordAPIKeyUse(ctx, ListPlans, 200))
			check(t, early.RecordAPIKeyUse(ctx, "", 403))
			keys, err := owner.APIKeys(ctx)
			check(t, err)
			if keys[0].Status != "expired" || keys[0].LastUsedAt.UnixMilli() != last.acceptedAt {
				t.Fatal("expiry or last use changed")
			}
			events, _, err := owner.APIKeyActivityPage(ctx, "")
			check(t, err)
			if events[0].Type != "expired" || events[0].At != key.ExpiresAt || events[1].Outcome != "success" {
				t.Fatal("unexpected history")
			}
		}
		key, secret := issueKey(t, owner, 900)
		saved := admit(t, db, secret)
		_, err := saved.Create(ctx, "Accepted")
		check(t, err)
		check(t, owner.RevokeAPIKey(ctx, key.ID))
		expect(t, owner.RevokeAPIKey(ctx, key.ID), ErrAPIKeyNotFound)
		check(t, saved.RecordAPIKeyUse(ctx, GetPlan, 404))
		_, secret = issueKey(t, owner, 900)
		inflight := admit(t, db, secret)
		check(t, db.SetSuspended(ctx, "test", "issuer", "alice", true))
		check(t, inflight.SetPreferences(ctx, prefs(t, owner)))
		check(t, db.SetSuspended(ctx, "test", "issuer", "alice", false))
		check(t, db.Close())
		db = open().WithKeyClock(clock)
		owner = alice()
		_, _, err = db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
		events, _, err := owner.APIKeyActivityPage(ctx, "")
		check(t, err)
		seen := map[string]int{}
		for _, e := range events {
			seen[e.Type]++
			if e.Type == "operation" {
				seen[e.Outcome]++
			}
		}
		if seen["suspended"] != 1 || seen["revoked"] != 1 || seen["expired"] != 1 || seen["failed"] != 1 || seen["success"] != 3 {
			t.Fatal(seen)
		}
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE verifier IS NOT NULL", 0)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE end_kind<>'expiry' AND name IS NULL AND last_used_at IS NULL AND grant_code IS NULL", 2)
		now = now.Add(30 * 24 * time.Hour)
		events, _, err = owner.APIKeyActivityPage(ctx, "")
		check(t, err)
		if len(events) != 0 {
			t.Fatal("cutoff included")
		}
		check(t, db.CleanupAPIKeys(ctx))
		assertCount(t, db.db, "SELECT count(*) FROM api_keys", 0)
		assertCount(t, db.db, "SELECT count(*) FROM api_key_activity", 0)
	})
}

func TestActivityBounds(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		now := time.UnixMilli(1800000000000)
		db := open().WithKeyClock(func() time.Time { return now })
		owner, err := db.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		_, secret := issueKey(t, owner, 7776000)
		scoped := admit(t, db, secret)
		// Equal timestamps force the sequence and key ID tie breakers.
		runSQL(t, db.db, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000)
 INSERT INTO api_key_activity SELECT owner_id,i,id,created_at,'getPlan',404 FROM api_keys CROSS JOIN n`)
		runSQL(t, db.db, "UPDATE users SET activity_seq=10000 WHERE subject='alice'")
		check(t, scoped.RecordAPIKeyUse(ctx, EstimateBenefit, 200))
		assertCount(t, db.db, "SELECT count(*) FROM api_key_activity WHERE seq=1", 0)
		assertCount(t, db.db, "SELECT count(*) FROM api_key_activity", 10000)
		// Inspect the indexed activity plan on populated databases.
		if testing.Verbose() {
			prefix := "EXPLAIN QUERY PLAN "
			if db.postgres {
				prefix = "EXPLAIN "
			}
			rows, err := db.db.QueryContext(ctx, prefix+history, owner.owner, db.millis()-retentionMS, db.millis(), db.millis(), 3, 0, "")
			check(t, err)
			defer func() { check(t, rows.Close()) }()
			for rows.Next() {
				var detail string
				var a, b, c int
				if db.postgres {
					check(t, rows.Scan(&detail))
				} else {
					check(t, rows.Scan(&a, &b, &c, &detail))
				}
				t.Log(detail)
			}
			check(t, rows.Err())
		}
		page, cursor, err := owner.APIKeyActivityPage(ctx, "")
		check(t, err)
		if len(page) != 100 || *page[0].OperationID != EstimateBenefit || cursor == nil {
			t.Fatal("first page")
		}
		other, _, err := db.APIKeyActivityPage(ctx, *cursor)
		check(t, err)
		if len(other) != 0 {
			t.Fatal("cross-owner seek")
		}
		check(t, scoped.RecordAPIKeyUse(ctx, ProjectPlan, 503))
		page, next, err := owner.APIKeyActivityPage(ctx, *cursor)
		check(t, err)
		pos, err := parsePosition(*next)
		check(t, err)
		if len(page) != 100 || pos.seq != 9802 {
			t.Fatal("page drift", pos)
		}
		runSQL(t, db.db, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1999)
 INSERT INTO api_keys (id,owner_id,ends_at,end_kind) SELECT 'old_'||i,owner_id,created_at-2000+i,'revoked' FROM api_keys CROSS JOIN n`)
		_, _, err = owner.CreateAPIKey(ctx, "Rejected", 1, 900, func() error { return ErrInvalid })
		expect(t, err, ErrInvalid)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE id='old_1'", 1)
		issueKey(t, owner, 900)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE id='old_1'", 0)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys", 2000)
		now = now.Add(30 * 24 * time.Hour)
		check(t, db.CleanupAPIKeys(ctx))
		assertCount(t, db.db, "SELECT count(*) FROM api_key_activity", 9936)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys", 1936)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE end_kind='expiry' AND verifier IS NULL", 1)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE last_used_at IS NOT NULL", 1)
		admit(t, db, secret)
	})
}

func TestBadActivity(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	for _, cursor := range []string{"!", strings.Repeat("a", 257), "n.1.1.key", "-1.0.0.key", "1.1.0.key", "1.3.0.id", "01.0.0.key", "1.1.1.bad!"} {
		_, _, err := db.APIKeyActivityPage(ctx, base64.RawURLEncoding.EncodeToString([]byte(cursor)))
		expect(t, err, ErrInvalid)
	}
	key, secret := issueKey(t, db, 900)
	s := admit(t, db, secret)
	expect(t, s.RecordAPIKeyUse(ctx, SavePlan, 200), ErrActivityInvariant)
	expect(t, s.RecordAPIKeyUse(ctx, "bogus", 200), ErrActivityInvariant)
	expect(t, s.RecordAPIKeyUse(ctx, DeletePlan, 503), ErrActivityInvariant)
	expect(t, s.RecordAPIKeyUse(ctx, GetPlan, 201), ErrActivityInvariant)
	check(t, s.RecordAPIKeyUse(ctx, GetPlan, 200))
	runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON")
	for _, q := range []string{"operation_id=''", "operation_id='private'", "key_id='?'"} {
		runSQL(t, db.db, "UPDATE api_key_activity SET "+q)
		_, _, err := db.APIKeyActivityPage(ctx, "")
		expect(t, err, ErrActivityInvariant)
	}
	runSQL(t, db.db, "UPDATE api_keys SET last_used_at=ends_at")
	_, _, err := db.ForAPIKey(ctx, secret)
	expect(t, err, ErrAPIKeyNotFound)
	keys, err := db.APIKeys(ctx)
	check(t, err)
	if !keys[0].InvalidLastUse || keys[0].Status != "invalid" {
		t.Fatal("unsafe last use")
	}
	runSQL(t, db.db, "PRAGMA ignore_check_constraints=OFF")
	check(t, db.WithKeyClock(func() time.Time { return key.ExpiresAt }).CleanupAPIKeys(ctx))
	assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE name IS NULL AND verifier IS NULL", 1)
	runSQL(t, db.db, "UPDATE users SET activity_seq=9223372036854775807")
	expect(t, s.RecordAPIKeyUse(ctx, GetPlan, 200), ErrActivityInvariant)
	check(t, db.Close())
	_, _, err = db.APIKeyActivityPage(ctx, "")
	if err == nil || db.CleanupAPIKeys(ctx) == nil {
		t.Fatal("closed db")
	}
}

func TestActivityRollback(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	key, secret := issueKey(t, db, 3600)
	scoped := admit(t, db, secret)
	p := load(t, db, prefs(t, db).Selected)
	for _, stage := range []string{"UPDATE ON users", "INSERT ON api_key_activity", "UPDATE OF last_used_at ON api_keys", "DELETE ON api_key_activity"} {
		if strings.HasPrefix(stage, "DELETE") {
			runSQL(t, db.db, "UPDATE users SET activity_seq=10000")
			runSQL(t, db.db, "INSERT INTO api_key_activity VALUES ('local',1,'prior',0,NULL,403)")
		}
		runSQL(t, db.db, fmt.Sprintf("CREATE TRIGGER fail BEFORE %s BEGIN SELECT RAISE(ABORT,'blocked'); END", stage))
		_, err := scoped.Save(ctx, p)
		expect(t, err, ErrActivityUnavailable)
		if strings.HasSuffix(stage, "users") && db.RevokeAPIKey(ctx, key.ID) == nil {
			t.Fatal("failed lock")
		}
		runSQL(t, db.db, "DROP TRIGGER fail")
		expectPlan(t, db, p)
		assertCount(t, db.db, "SELECT count(*) FROM api_key_activity WHERE seq>1", 0)
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE last_used_at IS NOT NULL", 0)
	}
	runSQL(t, db.db, "DROP TABLE api_key_activity")
	check(t, db.RevokeAPIKey(ctx, key.ID))

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(scoped.RecordAPIKeyUse(canceled, GetPlan, 404), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestIssueClock(t *testing.T) {
	db := mustOpen(t, ":memory:")
	for _, tc := range []struct {
		start, check, delivery int64
		want                   error
	}{
		{maxMillis, 0, 0, errClock}, {1, 0, 1, errClock}, {0, 900000, 0, ErrInvalid}, {0, 0, 900000, ErrKeyExpired},
	} {
		samples := []int64{tc.start, tc.check, tc.delivery}
		clock := db.WithKeyClock(func() time.Time { v := samples[0]; samples = samples[1:]; return time.UnixMilli(v) })
		_, secret, err := clock.CreateAPIKey(t.Context(), "test", 1, 900, allowIssue)
		expect(t, err, tc.want)
		if secret != "" {
			t.Fatal("disclosed secret")
		}
	}
	assertCount(t, db.db, "SELECT count(*) FROM api_keys", 1)
}

func TestActivitySchemaFaults(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	owner, err := db.ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	runSQL(t, db.db, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<2000)
 INSERT INTO api_keys (id,owner_id,ends_at,end_kind) SELECT 'old_'||i,id,0,'revoked' FROM users CROSS JOIN n WHERE subject='alice'`)
	for _, mode := range []string{"ABORT,'blocked'", "IGNORE"} {
		runSQL(t, db.db, "CREATE TRIGGER stop BEFORE DELETE ON api_keys BEGIN SELECT RAISE("+mode+"); END")
		_, secret, err := owner.CreateAPIKey(ctx, "Too many", 1, 900, allowIssue)
		if err == nil || secret != "" {
			t.Fatal("unbounded key history")
		}
		runSQL(t, db.db, "DROP TRIGGER stop")
	}
	// Simulate unreadable identities in a damaged schema.
	runSQL(t, db.db, `DROP TABLE api_keys;
 CREATE TABLE api_keys AS SELECT NULL AS id,'local' AS owner_id,'test' AS name,0 AS created_at,
 7776000000 AS ends_at,'expiry' AS end_kind,1 AS grant_code,'test' AS verifier,NULL AS last_used_at`)
	clock := db.WithKeyClock(func() time.Time { return time.UnixMilli(1) })
	if _, err := clock.APIKeys(ctx); err == nil {
		t.Fatal("unreadable key")
	}
	if _, _, err := clock.APIKeyActivityPage(ctx, ""); err == nil {
		t.Fatal("unreadable event")
	}
}

func TestActivityAtomicity(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		db := open()
		owner, err := db.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		_, _, err = owner.CreateAPIKey(ctx, "Bad", 1, 901, allowIssue)
		expect(t, err, ErrInvalid)
		k, secret := issueKey(t, owner, 900)
		bearer := admit(t, db, secret)
		p, err := owner.Create(ctx, "fixture")
		check(t, err)
		settings := prefs(t, owner)
		runSQL(t, db.db, "ALTER TABLE api_key_activity RENAME TO offline")
		_, err = bearer.Create(ctx, "lost")
		expect(t, err, ErrActivityUnavailable)
		_, err = bearer.Duplicate(ctx, p.ID, "lost")
		expect(t, err, ErrActivityUnavailable)
		_, err = bearer.Save(ctx, p)
		expect(t, err, ErrActivityUnavailable)
		expect(t, bearer.Delete(ctx, p.ID), ErrActivityUnavailable)
		next := settings
		next.Real = !next.Real
		expect(t, bearer.SetPreferences(ctx, next), ErrActivityUnavailable)
		expectPlan(t, owner, p)
		assertCount(t, db.db, "SELECT count(*) FROM users WHERE activity_seq<>0", 0)
		assertCount(t, db.db, "SELECT count(*) FROM plan_revisions", 3) // Two Baselines and the fixture.
		if prefs(t, owner) != settings {
			t.Fatal("selection changed")
		}
		runSQL(t, db.db, "ALTER TABLE offline RENAME TO api_key_activity")
		check(t, bearer.Delete(ctx, p.ID))
		events, _, err := owner.APIKeyActivityPage(ctx, "")
		check(t, err)
		if len(events) != 2 || *events[0].Status != 204 {
			t.Fatal("delete audit")
		}
		runSQL(t, db.db, "ALTER TABLE api_keys RENAME TO unavailable")
		if db.SetSuspended(ctx, "test", "issuer", "alice", true) == nil || owner.RevokeAPIKey(ctx, k.ID) == nil {
			t.Fatal("closure without lifecycle")
		}
		check(t, owner.CheckAccess(ctx))
		runSQL(t, db.db, "ALTER TABLE unavailable RENAME TO api_keys")
		admit(t, db, secret)
		runSQL(t, db.db, "DROP TABLE api_key_activity")
		check(t, db.SetSuspended(ctx, "test", "issuer", "alice", true))
	})
}

func TestConcurrentExpirySlot(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		ctx := t.Context()
		now := time.Now()
		limits := Limits{Keys: 1, Plans: 3}
		pool := func() *Store { return open().WithLimits(limits).WithKeyClock(func() time.Time { return now }) }
		first, second := pool(), pool()
		a, err := first.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		b, err := second.ForIdentity(ctx, "test", "issuer", "alice")
		check(t, err)
		key, secret := issueKey(t, a, 900)
		now = key.ExpiresAt
		issue := func(s *Store) func() (string, error) {
			return func() (string, error) {
				_, token, err := s.CreateAPIKey(ctx, "Replacement", 1, 900, allowIssue)
				return token, err
			}
		}
		replacement := raceForSlot(t, ErrKeyLimit, issue(a), issue(b))
		admit(t, first, replacement)
		now = now.Add(time.Millisecond)
		_, _, err = second.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
	})
}

// Simulate loss of acknowledgement after a real commit on a separate pool.
type lostAckConnector struct {
	drv driver.Driver
	dsn string
}
type lostAckConn struct{ ownerConn }
type lostAckTx struct{ driver.Tx }

func (c lostAckConnector) Driver() driver.Driver { return c.drv }
func (c lostAckConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return lostAckConn{conn.(ownerConn)}, nil
}
func (c lostAckConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.ownerConn.BeginTx(ctx, opts)
	return lostAckTx{tx}, err
}
func (tx lostAckTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return errors.New("lost acknowledgement")
}

func TestLostAcknowledgement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ack.db")
	db := mustOpen(t, path)
	_, secret := issueKey(t, db, 900)
	s := admit(t, db, secret)
	dsn, err := sqliteFile(path)
	check(t, err)
	s.db = sql.OpenDB(lostAckConnector{db.db.Driver(), dsn})
	defer testutil.Close(t, s.db)
	_, err = s.Create(t.Context(), "committed")
	expect(t, err, ErrCommitUnknown)
	assertCount(t, db.db, "SELECT count(*) FROM plans WHERE name='committed'", 1)
	assertCount(t, db.db, "SELECT count(*) FROM api_key_activity WHERE status=200", 1)
}

// Hold an external writer until the optional audit times out. Synchronize
// on the driver's sequence UPDATE so the unrelated browser read really
// queues behind the audit on SQLite's single connection.
func TestSQLiteOptionalRecordingContention(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "contention.db")
	db := mustOpen(t, path)
	owner, err := db.ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	_, secret := issueKey(t, owner, 900)
	unrelated, err := db.ForIdentity(ctx, "test", "issuer", "bob")
	check(t, err)
	bearer := admit(t, db, secret)
	dsn, err := sqliteFile(path)
	check(t, err)
	update := make(chan struct{})
	pool := sql.OpenDB(competingConnector{db.db.Driver(), func(context.Context) (driver.Conn, error) {
		return db.db.Driver().Open(dsn)
	}, update})
	defer testutil.Close(t, pool)
	pool.SetMaxOpenConns(1)
	bearer.db, unrelated.db = pool, pool
	check(t, pool.PingContext(ctx))

	tx, err := db.db.BeginTx(ctx, nil)
	check(t, err)
	defer func() { _ = tx.Rollback() }() // Fallback on early exit. Commit or explicit rollback reports completion.
	_, err = tx.ExecContext(ctx, "UPDATE users SET activity_seq=activity_seq WHERE id=$1", owner.owner)
	check(t, err)
	budget, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- bearer.RecordAPIKeyUse(budget, ListPlans, 200) }()
	select {
	case <-update:
	case err := <-done:
		t.Fatalf("audit ended before sequence update: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	start := time.Now()
	check(t, unrelated.CheckAccess(ctx))
	_, err = unrelated.List(ctx)
	check(t, err)
	stats := pool.Stats()
	t.Logf("access and list during blocked audit: %s, waits %d, pool wait %s", time.Since(start), stats.WaitCount, stats.WaitDuration)
	if stats.WaitCount == 0 {
		t.Fatal("read did not overlap the audit")
	}
	expect(t, <-done, ErrActivityUnavailable)
	check(t, tx.Rollback())
	assertCount(t, db.db, "SELECT count(*) FROM api_key_activity", 0)
	assertCount(t, db.db, "SELECT count(*) FROM users WHERE activity_seq<>0", 0)
}

func TestCleanupContention(t *testing.T) {
	withDatabases(t, func(t *testing.T, open func() *Store) {
		db, other := open(), open()
		key, secret := issueKey(t, db, 900)
		bearer := admit(t, other, secret)
		tx, err := db.db.BeginTx(t.Context(), nil)
		check(t, err)
		defer func() { _ = tx.Rollback() }() // Fallback on early exit. Commit or explicit rollback reports completion.
		_, err = tx.ExecContext(t.Context(), "UPDATE api_keys SET name=name WHERE id=$1", key.ID)
		check(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		start := time.Now()
		expired := other.WithKeyClock(func() time.Time { return key.ExpiresAt })
		err = expired.CleanupAPIKeys(ctx)
		t.Logf("cleanup with locked key: %s", time.Since(start))
		if db.postgres {
			check(t, err)
		} else if err == nil {
			t.Fatal("SQLite allowed second writer")
		}
		check(t, tx.Rollback())
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE verifier IS NOT NULL", 1)
		check(t, expired.CleanupAPIKeys(t.Context()))
		check(t, bearer.RecordAPIKeyUse(t.Context(), ListPlans, 200))
		assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE verifier IS NULL AND last_used_at IS NOT NULL", 1)
	})
}

func TestDamagedKeyTiming(t *testing.T) {
	db := mustOpen(t, ":memory:")
	ctx := t.Context()
	owner, err := db.WithLimits(Limits{Plans: 5, Keys: 1}).ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	for _, damage := range []string{"created_at='broken'", "ends_at=created_at-1", "ends_at=created_at+900000.5", "ends_at=created_at+1", "end_kind='unknown'", "last_used_at=ends_at"} {
		k, secret := issueKey(t, owner, 900)
		runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON; UPDATE api_keys SET "+damage+" WHERE verifier IS NOT NULL; PRAGMA ignore_check_constraints=OFF")
		_, _, err = db.ForAPIKey(ctx, secret)
		expect(t, err, ErrAPIKeyNotFound)
		_, _, err = owner.CreateAPIKey(ctx, "extra", 1, 900, allowIssue)
		expect(t, err, ErrKeyLimit)
		keys, err := owner.APIKeys(ctx)
		check(t, err)
		if len(keys) != 1 || keys[0].Status != "invalid" {
			t.Fatal("damaged timing not visible")
		}
		check(t, owner.RevokeAPIKey(ctx, k.ID))
	}
	k, _ := issueKey(t, owner, 900)
	runSQL(t, db.db, "PRAGMA ignore_check_constraints=ON; UPDATE api_keys SET grant_code=0 WHERE verifier IS NOT NULL; PRAGMA ignore_check_constraints=OFF")
	expired := owner.WithKeyClock(func() time.Time { return k.ExpiresAt })
	expect(t, expired.RevokeAPIKey(ctx, k.ID), ErrAPIKeyNotFound)
	issueKey(t, expired, 900)
	check(t, expired.SetSuspended(ctx, "test", "issuer", "alice", true))
	assertCount(t, db.db, "SELECT count(*) FROM api_keys WHERE end_kind='expiry' AND name IS NULL AND verifier IS NULL", 1)
}
