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
	ID, Name, Masked   string
	CreatedAt          time.Time
	Grants             GrantSet `json:"-"`
	InvalidPermissions bool     `json:"-"`
}

func keyPrefix(id string) string {
	return "fp_" + id[:min(8, len(id))]
}

func keyInfo(id, name string, created int64, grants GrantSet) APIKey {
	return APIKey{Grants: grants, ID: id, Name: name, Masked: keyPrefix(id) + "…", CreatedAt: time.UnixMilli(created).UTC()}
}

func verifier(secret string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(secret)))
}

// CreateAPIKey returns the secret once. Only its SHA-256 digest goes to SQL.
// authorize checks the issuing session immediately before commit.
func (s *Store) CreateAPIKey(ctx context.Context, name string, grants GrantSet, authorize func() error) (APIKey, string, error) {
	if !grants.Valid() {
		return APIKey{}, "", ErrInvalid
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return APIKey{}, "", fmt.Errorf("%w: enter a key name of 1–80 printable characters", ErrInvalid)
	}
	id, created := rand.Text(), time.Now().UnixMilli()
	// Each independent rand.Text call supplies at least 128 random bits.
	secret := keyPrefix(id) + "_" + rand.Text() + rand.Text()
	err := s.transact(ctx, nil, func(tx *sql.Tx) error {
		// Serialize issuance with suspension, even if this request passed
		// browser authentication before the operator revoked access.
		var idCheck string
		if err := tx.QueryRowContext(ctx, `UPDATE users SET auth_version=auth_version
            WHERE id=$1 AND NOT suspended AND auth_version=$2 RETURNING id`, s.owner, s.authVersion).Scan(&idCheck); err != nil {
			return accessResult(err)
		}
		// The owner row is locked above, so competing issuers cannot
		// both consume the last slot, even across server processes.
		if s.owner != "local" {
			var full bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE owner_id=$1 LIMIT 1 OFFSET $2)`, s.owner, s.limits.Keys-1).Scan(&full); err != nil {
				return err
			}
			if full {
				return ErrKeyLimit
			}
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO api_keys (id,owner_id,name,created_at,verifier,grant_code) VALUES ($1,$2,$3,$4,$5,$6)", id, s.owner, name, created, verifier(secret), int64(grants))
		if err != nil {
			return err
		}
		return authorize()
	})
	if err != nil {
		return APIKey{}, "", err
	}
	return keyInfo(id, name, created, grants), secret, nil
}

// APIKeys returns the first page of this owner's keys.
func (s *Store) APIKeys(ctx context.Context) ([]APIKey, error) {
	return s.APIKeysPage(ctx, 0)
}

// APIKeysPage returns at most PageSize active keys, newest first.
func (s *Store) APIKeysPage(ctx context.Context, offset int) ([]APIKey, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,created_at,grant_code FROM api_keys WHERE owner_id=$1 ORDER BY created_at DESC,id LIMIT $2 OFFSET $3", s.owner, PageSize, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []APIKey{}
	for rows.Next() {
		var id, name string
		var created int64
		var code any
		if err := rows.Scan(&id, &name, &created, &code); err != nil {
			return nil, err
		}
		grants, valid := decodeGrants(code)
		key := keyInfo(id, name, created, grants)
		key.InvalidPermissions = !valid
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// RevokeAPIKey takes effect at the next credential lookup.
func (s *Store) RevokeAPIKey(ctx context.Context, id string) error {
	err := s.db.QueryRowContext(ctx, "DELETE FROM api_keys WHERE id=$1 AND owner_id=$2 RETURNING id", id, s.owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAPIKeyNotFound
	}
	return err
}

// ForAPIKey resolves the owner on every request, without a credential cache.
func (s *Store) ForAPIKey(ctx context.Context, secret string) (*Store, GrantSet, error) {
	var code any
	scoped := &Store{db: s.db, limits: s.limits}
	err := s.db.QueryRowContext(ctx, `SELECT u.id,u.auth_version,k.grant_code FROM api_keys k JOIN users u ON k.owner_id=u.id
        WHERE k.verifier=$1 AND NOT u.suspended`, verifier(secret)).Scan(&scoped.owner, &scoped.authVersion, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrAPIKeyNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	grants, valid := decodeGrants(code)
	if !valid {
		return nil, 0, ErrAPIKeyNotFound
	}
	return scoped, grants, nil
}
