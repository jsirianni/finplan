package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrAPIKeyNotFound covers revoked, unknown and other owners' keys.
var ErrAPIKeyNotFound = errors.New("API key not found")

// GrantSet contains the individual permissions of an API key.
type GrantSet uint8

// These bits are persisted. Keep their meanings fixed.
const (
	PlansRead        GrantSet = 1
	ProjectionsRun   GrantSet = 2
	PlansWrite       GrantSet = 4
	PlansDelete      GrantSet = 8
	PreferencesRead  GrantSet = 16
	PreferencesWrite GrantSet = 32
	knownGrants               = PlansRead | ProjectionsRun | PlansWrite | PlansDelete | PreferencesRead | PreferencesWrite
)

// Valid reports whether at least one permission and no unknown bits are set.
func (g GrantSet) Valid() bool { return g != 0 && g&^knownGrants == 0 }

// Check the driver's original value before narrowing. SQLite can return
// non-integer values even for a column declared SMALLINT.
func decodeGrants(raw any) (GrantSet, bool) {
	mask, ok := raw.(int64)
	if !ok || mask < 1 || mask > int64(knownGrants) {
		return 0, false
	}
	return GrantSet(mask), true
}

// APIKey contains only public metadata. The prefix identifies the key in a
// secret manager without revealing any of the random credential material.
type APIKey struct {
	ID, Name, Masked                 string
	CreatedAt, ExpiresAt, LastUsedAt time.Time
	Status                           string
	InvalidLastUse                   bool
	Grants                           GrantSet `json:"-"`
	InvalidPermissions               bool     `json:"-"`
}

func keyPrefix(id string) string {
	return "fp_" + id[:min(8, len(id))]
}

func verifier(secret string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(secret)))
}

var (
	// ErrKeyRetirement is still an authentication failure. Only the server
	// should learn that erasing an expired verifier failed.
	ErrKeyRetirement = fmt.Errorf("could not retire verifier: %w", ErrAPIKeyNotFound)
	// ErrKeyExpired means the key committed but elapsed before disclosure.
	ErrKeyExpired = errors.New("API key expired before delivery")
	errClock      = errors.New("invalid key clock")
)

const (
	maxMillis   int64 = 253402300799999
	retentionMS       = 30 * 24 * 60 * 60 * 1000
	maxKeys           = 2000
)

func (s *Store) unscoped() *Store {
	return &Store{db: s.db, limits: s.limits, postgres: s.postgres, keyClock: s.keyClock}
}

// WithKeyClock returns a copy with an independent credential clock.
func (s *Store) WithKeyClock(now func() time.Time) *Store {
	scoped := *s
	scoped.keyClock = now
	return &scoped
}

func (s *Store) millis() int64 {
	now := s.keyClock
	if now == nil {
		now = time.Now
	}
	return now().UnixMilli()
}

func validLifetime(seconds int64) bool {
	switch seconds {
	case 900, 3600, 86400, 604800, 2592000, 7776000:
		return true
	}
	return false
}

func timestamp(value any) time.Time {
	ms, ok := value.(int64)
	if !ok || ms < 0 || ms > maxMillis {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

type keyRow struct {
	id                                   string
	name, created, end, last, code, kind any
	present                              bool
}

func (row keyRow) metadata(now int64) (APIKey, error) {
	if !validKeyID(row.id) {
		return APIKey{}, ErrActivityInvariant
	}
	name, _ := row.name.(string)
	key := APIKey{ID: row.id, Name: name, Masked: keyPrefix(row.id) + "…", CreatedAt: timestamp(row.created), ExpiresAt: timestamp(row.end), Status: "invalid"}
	grants, ok := decodeGrants(row.code)
	key.Grants, key.InvalidPermissions = grants, !ok
	start, end := key.CreatedAt.UnixMilli(), key.ExpiresAt.UnixMilli()
	duration := end - start
	scheduled := row.kind == "expiry" && start >= 0 && end >= 0 && duration%1000 == 0 && validLifetime(duration/1000)
	if !scheduled {
		key.ExpiresAt = time.Time{}
	}
	if row.last != nil {
		last := timestamp(row.last)
		if scheduled && last.UnixMilli() >= start && last.UnixMilli() < end {
			key.LastUsedAt = last
		} else {
			key.InvalidLastUse = true
		}
	}
	switch {
	// A cleared verifier on a valid schedule records a previous expiry,
	// even when the current clock is behind that observation.
	case scheduled && (!row.present || end <= now):
		key.Status = "expired"
	case scheduled && start <= now && ok && name != "" && !key.InvalidLastUse:
		key.Status = "active"
	}
	return key, nil
}

// CreateAPIKey returns the secret once. Only its SHA-256 digest goes to SQL.
// authorize checks the issuing session immediately before commit.
func (s *Store) CreateAPIKey(ctx context.Context, name string, grants GrantSet, lifetimeSeconds int64, authorize func() error) (APIKey, string, error) {
	if !grants.Valid() || !validLifetime(lifetimeSeconds) {
		return APIKey{}, "", ErrInvalid
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return APIKey{}, "", fmt.Errorf("%w: enter a key name of 1–80 printable characters", ErrInvalid)
	}
	row := keyRow{id: rand.Text(), name: name, code: int64(grants), kind: "expiry", present: true}
	var start, end int64
	// Each independent rand.Text call supplies at least 128 random bits.
	secret := keyPrefix(row.id) + "_" + rand.Text() + rand.Text()
	err := s.confirm(ctx, func(tx *sql.Tx) error {
		// Serialize issuance with suspension, even if this request passed
		// browser authentication before the operator revoked access.
		var idCheck string
		if err := tx.QueryRowContext(ctx, `UPDATE users SET auth_version=auth_version
            WHERE id=$1 AND NOT suspended AND auth_version=$2 RETURNING id`, s.owner, s.authVersion).Scan(&idCheck); err != nil {
			return accessResult(err)
		}
		start = s.millis()
		end = start + lifetimeSeconds*1000
		if start < 0 || start > maxMillis || end > maxMillis {
			return errClock
		}
		row.created, row.end = start, end
		if s.owner != "local" {
			if err := s.reserveKey(ctx, tx, start); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code,ends_at,end_kind)
 VALUES ($1,$2,$3,$4,$5,$6,$7,'expiry')`, row.id, s.owner, name, start, verifier(secret), int64(grants), end)
		if err != nil {
			return err
		}
		if err = authorize(); err != nil {
			return err
		}
		return issuanceTime(s.millis(), start, end, ErrInvalid)
	})
	if err == nil {
		err = issuanceTime(s.millis(), start, end, ErrKeyExpired)
	}
	var key APIKey
	if err == nil {
		key, err = row.metadata(start)
	}
	if err != nil {
		return APIKey{}, "", err
	}
	return key, secret, nil
}

func issuanceTime(now, start, end int64, elapsed error) error {
	if now < start || now > maxMillis {
		return errClock
	}
	if now >= end {
		return elapsed
	}
	return nil
}

// Shared by quota, lifecycle projection and pruning. Never infer expiration
// from an untrusted SQLite value or from the permission mask.
const validStart = `(created_at IS NOT NULL AND created_at BETWEEN 0 AND 253402300799999 AND created_at=CAST(created_at AS BIGINT))`
const validEnd = `(ends_at BETWEEN 0 AND 253402300799999 AND ends_at=CAST(ends_at AS BIGINT))`
const scheduled = `(end_kind='expiry' AND ` + validStart + ` AND ` + validEnd + `
 AND ends_at-created_at IN (900000,3600000,86400000,604800000,2592000000,7776000000))`
const closed = `(end_kind IN ('revoked','suspended') AND ` + validEnd + `)`

// For quota and closure $2 is the instant sampled under the owner lock.
const expired = `(` + scheduled + ` AND (verifier IS NULL OR ends_at<=$2))`

// The issuer already holds the owner lock. Cleanup may only decrease the count.
func (s *Store) reserveKey(ctx context.Context, tx *sql.Tx, now int64) error {
	const ended = closed + ` OR ` + expired
	var total, active int
	err := tx.QueryRowContext(ctx, `SELECT count(*), count(CASE WHEN `+ended+` THEN NULL ELSE 1 END)
 FROM api_keys WHERE owner_id=$1`, s.owner, now).Scan(&total, &active)
	if err != nil {
		return err
	}
	if active >= s.limits.Keys {
		return ErrKeyLimit
	}
	if total >= maxKeys {
		_, err = tx.ExecContext(ctx, `DELETE FROM api_keys WHERE owner_id=$1 AND id=(
 SELECT id FROM api_keys WHERE owner_id=$1 AND (`+ended+`) ORDER BY ends_at,id LIMIT 1)`, s.owner, now)
		if err == nil {
			err = tx.QueryRowContext(ctx, "SELECT count(*) FROM api_keys WHERE owner_id=$1", s.owner).Scan(&total)
		}
		if err != nil {
			return err
		}
		if total >= maxKeys {
			return ErrActivityInvariant
		}
	}
	return nil
}

// APIKeys returns the first page of this owner's keys.
func (s *Store) APIKeys(ctx context.Context) ([]APIKey, error) {
	return s.APIKeysPage(ctx, 0)
}

// APIKeysPage includes recent expirations and damaged keys pending removal.
func (s *Store) APIKeysPage(ctx context.Context, offset int) ([]APIKey, error) {
	now := s.millis()
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,created_at,ends_at,last_used_at,grant_code,end_kind,verifier IS NOT NULL
 FROM api_keys WHERE owner_id=$1 AND NOT `+closed+` AND NOT (`+scheduled+` AND (ends_at<=$2 OR name IS NULL))
 ORDER BY created_at DESC,id LIMIT $3 OFFSET $4`, s.owner, now-retentionMS, PageSize, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []APIKey{}
	for rows.Next() {
		var k keyRow
		if err := rows.Scan(&k.id, &k.name, &k.created, &k.end, &k.last, &k.code, &k.kind, &k.present); err != nil {
			return nil, err
		}
		key, err := k.metadata(now)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// RevokeAPIKey takes effect at the next credential lookup.
func (s *Store) RevokeAPIKey(ctx context.Context, id string) error {
	return s.confirm(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE users SET auth_version=auth_version WHERE id=$1", s.owner); err != nil {
			return err
		}
		return s.closeKeys(ctx, tx, s.owner, id, false)
	})
}

const healthyDetails = `(name IS NOT NULL AND grant_code BETWEEN 1 AND 63 AND grant_code=CAST(grant_code AS BIGINT)
 AND (last_used_at IS NULL OR (last_used_at=CAST(last_used_at AS BIGINT) AND last_used_at>=created_at AND last_used_at<ends_at)))`

// Cleanup and elapsed lookups erase the same fields. Preserve the
// original deadline and all healthy display metadata.
const retireVerifier = `UPDATE api_keys SET verifier=NULL,
 name=CASE WHEN ` + healthyDetails + ` THEN name END,
 grant_code=CASE WHEN ` + healthyDetails + ` THEN grant_code END,
 last_used_at=CASE WHEN ` + healthyDetails + ` THEN last_used_at END`

// Closure and the owner's generation change share a transaction. Elapsed
// schedules keep their original reason even if their display fields are bad.
func (s *Store) closeKeys(ctx context.Context, tx *sql.Tx, owner, id string, suspend bool) error {
	now := s.millis()
	const keep = expired + ` AND ` + healthyDetails
	const update = `UPDATE api_keys SET verifier=NULL,
 created_at=CASE WHEN ` + validStart + ` THEN created_at END,
 name=CASE WHEN ` + keep + ` THEN name END,
 grant_code=CASE WHEN ` + keep + ` THEN grant_code END,
 last_used_at=CASE WHEN ` + keep + ` THEN last_used_at END,
 ends_at=CASE WHEN ` + expired + ` THEN ends_at ELSE $2 END,
 end_kind=CASE WHEN ` + expired + ` THEN 'expiry' ELSE $3 END
 WHERE owner_id=$1 AND NOT ` + closed
	if suspend {
		_, err := tx.ExecContext(ctx, update, owner, now, "suspended")
		return err
	}
	err := tx.QueryRowContext(ctx, update+` AND id=$4 AND NOT `+expired+` RETURNING id`, owner, now, "revoked", id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAPIKeyNotFound
	}
	return err
}

// ForAPIKey resolves the owner and immutable admission instant on every request.
func (s *Store) ForAPIKey(ctx context.Context, secret string) (*Store, GrantSet, error) {
	scoped := s.unscoped()
	digest := verifier(secret)
	var k keyRow
	err := s.db.QueryRowContext(ctx, `SELECT u.id,u.auth_version,k.id,k.name,k.created_at,k.ends_at,k.last_used_at,k.grant_code,k.end_kind
 FROM api_keys k JOIN users u ON k.owner_id=u.id WHERE k.verifier=$1 AND NOT u.suspended AND k.end_kind='expiry'`, digest).
		Scan(&scoped.owner, &scoped.authVersion, &k.id, &k.name, &k.created, &k.end, &k.last, &k.code, &k.kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrAPIKeyNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	scoped.keyID, scoped.acceptedAt = k.id, s.millis()
	k.present = true
	key, err := k.metadata(scoped.acceptedAt)
	if err != nil {
		return nil, 0, ErrAPIKeyNotFound
	}
	switch key.Status {
	case "active":
		return scoped, key.Grants, nil
	case "expired":
		// Recheck the exact credential in case another request has
		// already revoked, suspended or removed it since our SELECT.
		_, err = s.db.ExecContext(ctx, retireVerifier+` WHERE id=$1 AND owner_id=$2 AND verifier=$3 AND ends_at=$4 AND `+scheduled,
			k.id, scoped.owner, digest, k.end)
		if err != nil {
			return nil, 0, ErrKeyRetirement
		}
	}
	return nil, 0, ErrAPIKeyNotFound
}
