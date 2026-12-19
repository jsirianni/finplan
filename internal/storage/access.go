package storage

import (
	"context"
	"database/sql"
	"errors"
)

// ErrAccessRevoked covers disabled accounts and sessions from an older login generation.
var ErrAccessRevoked = errors.New("sign in required")

// ErrUnknownOwner indicates an unprovisioned external identity.
var ErrUnknownOwner = errors.New("unknown owner")

func accessResult(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccessRevoked
	}
	return err
}

// CheckAccess revalidates a browser session against the current owner state.
func (s *Store) CheckAccess(ctx context.Context) error {
	var active bool
	return accessResult(s.db.QueryRowContext(ctx, "SELECT TRUE FROM users WHERE id=$1 AND NOT suspended AND auth_version=$2", s.owner, s.authVersion).Scan(&active))
}

// Serialize credential issuance with suspension, including across processes.
func (s *Store) lockActiveOwner(ctx context.Context, tx *sql.Tx) error {
	var id string
	return accessResult(tx.QueryRowContext(ctx, `UPDATE users SET auth_version=auth_version
            WHERE id=$1 AND NOT suspended AND auth_version=$2 RETURNING id`, s.owner, s.authVersion).Scan(&id))
}

// SetSuspended disables or enables an existing external owner. Re-enabling
// never restores keys or the generation recorded by earlier sessions.
func (s *Store) SetSuspended(ctx context.Context, provider, issuer, subject string, suspend bool) error {
	if provider == "local" || provider == "" || issuer == "" || subject == "" {
		return ErrInvalid
	}
	return s.confirm(ctx, func(tx *sql.Tx) error {
		return s.setSuspended(ctx, tx, provider, issuer, subject, suspend)
	})
}

func (s *Store) setSuspended(ctx context.Context, tx *sql.Tx, provider, issuer, subject string, suspend bool) error {
	var owner string
	err := tx.QueryRowContext(ctx, `UPDATE users SET suspended=$1,
            auth_version=auth_version+CASE WHEN $1 THEN 1 ELSE 0 END
            WHERE provider=$2 AND issuer=$3 AND subject=$4 RETURNING id`, suspend, provider, issuer, subject).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnknownOwner
	}
	if err != nil || !suspend {
		return err
	}
	if err := s.closeKeys(ctx, tx, owner, "", true); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM mcp_grants WHERE owner_id=$1", owner)
	return err
}
