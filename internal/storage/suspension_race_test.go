package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finplan/internal/pgtest"
	"finplan/internal/testutil"

	"github.com/jackc/pgx/v5/stdlib"
)

// Observe only the competing pool. A checked-out connection alone doesn't
// establish overlap: BeginTx must have succeeded and the UPDATE must reach
// the driver while the first transaction still holds the owner lock.
type competingConnector struct {
	drv     driver.Driver
	connect func(context.Context) (driver.Conn, error)
	update  chan struct{}
}

func (c competingConnector) Driver() driver.Driver { return c.drv }

func (c competingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	raw, ok := conn.(ownerConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("driver does not support observing owner updates")
	}
	return &competingConn{ownerConn: raw, update: c.update}, nil
}

type ownerConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.QueryerContext
	driver.ExecerContext
}

type competingConn struct {
	ownerConn
	update chan struct{}
	begun  bool
}

func (c *competingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.ownerConn.BeginTx(ctx, opts)
	c.begun = err == nil
	return tx, err
}

func (c *competingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.begun && strings.HasPrefix(query, "UPDATE users SET ") {
		select {
		case c.update <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c.ownerConn.QueryContext(ctx, query, args)
}

func TestConcurrentIssueAndSuspend(t *testing.T) {
	for _, ordering := range []string{"issue first", "suspend first"} {
		t.Run(ordering, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "plans.db")
				dsn, err := sqliteFile(path)
				check(t, err)
				open := func() *Store { return mustOpen(t, path) }
				db := open()
				testIssueAndSuspend(t, db, open, ordering == "issue first", func(context.Context) (driver.Conn, error) {
					return db.db.Driver().Open(dsn)
				})
			})
			t.Run("postgres", func(t *testing.T) {
				url := pgtest.URL(t)
				cfg, err := postgresConfig(url)
				check(t, err)
				open := func() *Store {
					s, err := OpenPostgres(url)
					check(t, err)
					t.Cleanup(func() { check(t, s.Close()) })
					return s
				}
				testIssueAndSuspend(t, open(), open, ordering == "issue first", stdlib.GetConnector(*cfg).Connect)
			})
		})
	}
}

func testIssueAndSuspend(t *testing.T, issuer *Store, open func() *Store, issueFirst bool, connect func(context.Context) (driver.Conn, error)) {
	t.Helper()
	admin := open()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	alice, err := issuer.ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	bob, err := issuer.ForIdentity(ctx, "test", "issuer", "bob")
	check(t, err)
	plan, err := alice.Create(ctx, "Saved work")
	check(t, err)
	settings := Preferences{Selected: plan.ID, Theme: "dark", Real: true}
	check(t, alice.SetPreferences(ctx, settings))
	authorize := func() error { return nil }
	issue := func(owner *Store) string {
		t.Helper()
		_, secret, err := owner.CreateAPIKey(ctx, "Integration", PlansRead, 3600, authorize)
		if err != nil || secret == "" {
			t.Fatal("expected a successful issuance")
		}
		return secret
	}
	old := []string{issue(alice), issue(alice)}
	other := issue(bob)

	update := make(chan struct{})
	competitor := sql.OpenDB(competingConnector{issuer.db.Driver(), connect, update})
	defer testutil.Close(t, competitor)
	competitor.SetMaxOpenConns(1)
	done := make(chan error, 1)
	overlap := func(owner *Store, write func(*Store) error) error {
		otherPool := *owner
		otherPool.db = competitor
		go func() { done <- write(&otherPool) }()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return errors.Join(err, errors.New("competing write returned before reaching the owner update"))
		case <-update:
			return nil
		}
	}
	wait := func() error {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if issueFirst {
		_, secret, err := alice.CreateAPIKey(ctx, "Concurrent", PlansRead, 3600, func() error {
			return overlap(admin, func(otherPool *Store) error {
				return otherPool.SetSuspended(ctx, "test", "issuer", "alice", true)
			})
		})
		check(t, err)
		if secret == "" {
			t.Fatal("first commit returned no key")
		}
		old = append(old, secret)
		check(t, wait())
	} else {
		check(t, admin.transact(ctx, nil, func(tx *sql.Tx) error {
			if err := alice.setSuspended(ctx, tx, "test", "issuer", "alice", true); err != nil {
				return err
			}
			return overlap(alice, func(otherPool *Store) error {
				_, secret, err := otherPool.CreateAPIKey(ctx, "Concurrent", PlansRead, 3600, authorize)
				if secret != "" {
					return errors.New("stale issuer received a secret")
				}
				return err
			})
		}))
		expect(t, wait(), ErrAccessRevoked)
	}

	checkRevoked := func() {
		t.Helper()
		expect(t, alice.CheckAccess(ctx), ErrAccessRevoked)
		for _, secret := range old {
			_, _, err := admin.ForAPIKey(ctx, secret)
			expect(t, err, ErrAPIKeyNotFound)
		}
		keys, err := alice.APIKeys(ctx)
		check(t, err)
		if len(keys) != 0 {
			t.Fatal("suspension retained active keys")
		}
		unaffected, _, err := admin.ForAPIKey(ctx, other)
		check(t, err)
		if unaffected.owner != bob.owner {
			t.Fatal("wrong owner for unaffected key")
		}
	}
	checkRevoked()
	check(t, admin.SetSuspended(ctx, "test", "issuer", "alice", false))
	check(t, admin.Close())
	admin = open()
	checkRevoked()
	_, secret, err := alice.CreateAPIKey(ctx, "Stale", PlansRead, 3600, authorize)
	expect(t, err, ErrAccessRevoked)
	if secret != "" {
		t.Fatal("stale owner issued a key after re-enabling")
	}
	fresh, err := admin.ForIdentity(ctx, "test", "issuer", "alice")
	check(t, err)
	replacement, _, err := issuer.ForAPIKey(ctx, issue(fresh))
	check(t, err)
	if replacement.owner != alice.owner || prefs(t, replacement) != settings {
		t.Fatal("wrong owner or lost settings after fresh login")
	}
	expectPlan(t, replacement, plan)

	// Exercise both ways of minting MCP credentials under the same two
	// independent pools. The credential clock is sampled under the owner lock.
	for _, flow := range []string{"exchange", "refresh"} {
		t.Run(flow, func(t *testing.T) {
			owner := mcpOwnerContext(ctx, t, issuer, flow)
			first := connectMCPContext(ctx, t, owner, "app", PlansRead)
			expectedVersion, err := owner.MCPConsentVersion(ctx, "app")
			check(t, err)
			now := time.Now()
			issueTokens := func(s *Store) (MCPTokens, error) {
				if flow == "refresh" {
					return s.RefreshMCP(ctx, "app", first.Refresh, testResource)
				}
				return s.GrantMCP(ctx, "app", PlansRead, now, now.Add(time.Hour), testResource, expectedVersion)
			}
			if issueFirst {
				observed := false
				tokens, err := issueTokens(owner.WithKeyClock(func() time.Time {
					if !observed {
						observed = true
						check(t, overlap(admin, func(other *Store) error {
							return other.SetSuspended(ctx, "test", "issuer", flow, true)
						}))
					}
					return now
				}))
				check(t, err)
				check(t, wait())
				rejectMCPContext(ctx, t, admin, tokens, "app")
			} else {
				check(t, admin.transact(ctx, nil, func(tx *sql.Tx) error {
					if err := owner.setSuspended(ctx, tx, "test", "issuer", flow, true); err != nil {
						return err
					}
					return overlap(owner, func(other *Store) error {
						tokens, err := issueTokens(other)
						if tokens != (MCPTokens{}) {
							return errors.New("stale session received tokens")
						}
						return err
					})
				}))
				expect(t, wait(), ErrAccessRevoked)
			}
			check(t, admin.SetSuspended(ctx, "test", "issuer", flow, false))
			rejectMCPContext(ctx, t, admin, first, "app")
			expect(t, owner.CheckAccess(ctx), ErrAccessRevoked)
		})
	}
}
