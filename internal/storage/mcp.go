package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// MCPGrant is the public metadata for one connected client.
type MCPGrant struct {
	ID, Client           string
	Grants               GrantSet
	CreatedAt, ExpiresAt time.Time
	LastUsedAt           *time.Time
}

// MCPTokens contains the secrets returned once to the authorized client.
// Only their verifiers are persisted. Expires is the access token deadline.
type MCPTokens struct {
	Access, Refresh string
	Expires         time.Time
	Grants          GrantSet
}

const (
	mcpAccessMS  = int64(15 * time.Minute / time.Millisecond)
	maxRotations = 32768
)

func mcpPermissions(g GrantSet) bool {
	return g.Valid() && g&^(PlansRead|ProjectionsRun) == 0
}

func mcpLifetime(start, end int64) bool {
	return start >= 0 && end <= maxMillis && (end-start)%1000 == 0 && ValidLifetime((end-start)/1000)
}

// ReconcileMCP removes obsolete registrations before serving an enabled
// deployment. Reintroducing a client ID cannot revive its removed grants.
func (s *Store) ReconcileMCP(ctx context.Context, clients []string, resource string) error {
	if resource == "" || len(clients) == 0 || len(clients) > PageSize {
		return ErrInvalid
	}
	args := []any{resource, s.millis()}
	var query strings.Builder
	query.WriteString("DELETE FROM mcp_grants WHERE resource<>$1 OR ends_at<=$2 OR client_id NOT IN (")
	for i, client := range clients {
		if !validKeyID(client) {
			return ErrInvalid
		}
		if i != 0 {
			query.WriteByte(',')
		}
		args = append(args, client)
		query.WriteByte('$')
		query.WriteString(strconv.Itoa(len(args)))
	}
	query.WriteByte(')')
	if _, err := s.db.ExecContext(ctx, query.String(), args...); err != nil {
		return err
	}
	// Startup has no outstanding codes. Discard obsolete versions so changing
	// the registration list never accumulates more than one row per live grant.
	_, err := s.db.ExecContext(ctx, `DELETE FROM mcp_consent_versions WHERE NOT EXISTS
 (SELECT 1 FROM mcp_grants WHERE id=mcp_consent_versions.last_id)`)
	return err
}

// SameOwner compares owner-bound sessions on the same database pool without
// exposing the owner's internal ID. It does not check current access.
func (s *Store) SameOwner(other *Store) bool {
	return s != nil && other != nil && s.db != nil && s.db == other.db && s.owner != "" && s.owner == other.owner
}

// Live and inactive versions are distinct even when the same grant expired
// or was disconnected. Both reads use a single consistent SQL snapshot.
const mcpConsentVersion = `SELECT COALESCE(
 (SELECT id FROM mcp_grants WHERE owner_id=$1 AND client_id=$2 AND auth_version=$3 AND ends_at>$4),
 (SELECT 'inactive:' || last_id FROM mcp_consent_versions WHERE owner_id=$1 AND client_id=$2), '')`

// MCPConsentVersion identifies the owner/client state seen at approval.
func (s *Store) MCPConsentVersion(ctx context.Context, client string) (string, error) {
	var version string
	err := s.db.QueryRowContext(ctx, mcpConsentVersion, s.owner, client, s.authVersion, s.millis()).Scan(&version)
	return version, err
}

// GrantMCP exchanges a verified approval for one connection. Only replace
// the grant seen at consent, so pending codes cannot undo a disconnect or
// overwrite a newer connection, even if both approvals saw no live grant.
func (s *Store) GrantMCP(ctx context.Context, client string, grants GrantSet, approved, expires time.Time, resource, expectedVersion string) (MCPTokens, error) {
	start, end := approved.UnixMilli(), expires.UnixMilli()
	if s.owner == "local" || !validKeyID(client) || resource == "" || !mcpPermissions(grants) || !mcpLifetime(start, end) {
		return MCPTokens{}, ErrInvalid
	}
	id := rand.Text()
	var tokens MCPTokens
	err := s.confirm(ctx, func(tx *sql.Tx) error {
		if err := s.lockActiveOwner(ctx, tx); err != nil {
			return err
		}
		now := s.millis()
		if err := issuanceTime(now, start, end, ErrAccessRevoked); err != nil {
			return err
		}
		var version string
		if err := tx.QueryRowContext(ctx, mcpConsentVersion, s.owner, client, s.authVersion, now).Scan(&version); err != nil {
			return err
		}
		if version != expectedVersion {
			return ErrAccessRevoked
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mcp_grants WHERE owner_id=$1 AND client_id=$2`, s.owner, client); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_consent_versions (owner_id,client_id,last_id) VALUES ($1,$2,$3)
 ON CONFLICT (owner_id,client_id) DO UPDATE SET last_id=excluded.last_id`, s.owner, client, id); err != nil {
			return err
		}
		tokens = newMCPTokens(grants, now, end)
		_, err := tx.ExecContext(ctx, `INSERT INTO mcp_grants
 (id,owner_id,auth_version,client_id,resource,grant_code,created_at,ends_at,issued_at,access_ends,access_verifier,generation)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,0)`, id, s.owner, s.authVersion, client, resource, int64(grants),
			start, end, now, tokens.Expires.UnixMilli(), verifier(tokens.Access))
		if err != nil {
			return err
		}
		return s.saveRefresh(ctx, tx, tokens, id, 0, now)
	})
	return s.deliverMCP(tokens, err)
}

func newMCPTokens(grants GrantSet, now, end int64) MCPTokens {
	return MCPTokens{
		Access:  "mca_" + rand.Text() + rand.Text(),
		Refresh: "mcr_" + rand.Text() + rand.Text(),
		Expires: time.UnixMilli(min(now+mcpAccessMS, end)).UTC(),
		Grants:  grants,
	}
}

func (s *Store) saveRefresh(ctx context.Context, tx *sql.Tx, tokens MCPTokens, id string, generation, issued int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO mcp_refresh (verifier,grant_id,generation) VALUES ($1,$2,$3)`, verifier(tokens.Refresh), id, generation)
	if err != nil {
		return err
	}
	return issuanceTime(s.millis(), issued, tokens.Expires.UnixMilli(), ErrAccessRevoked)
}

func (s *Store) deliverMCP(tokens MCPTokens, err error) (MCPTokens, error) {
	if err != nil {
		return MCPTokens{}, err
	}
	if tokens.Access == "" || s.millis() >= tokens.Expires.UnixMilli() {
		return MCPTokens{}, ErrAccessRevoked
	}
	return tokens, nil
}

// RefreshMCP rotates both secrets. Serialize on the owner first so that a
// concurrent exchange, disconnect or suspension cannot leave a usable token.
func (s *Store) RefreshMCP(ctx context.Context, client, refreshToken, resource string) (MCPTokens, error) {
	var tokens MCPTokens
	digest := verifier(refreshToken)
	err := s.confirm(ctx, func(tx *sql.Tx) error {
		var owner string
		err := tx.QueryRowContext(ctx, `UPDATE users SET auth_version=auth_version WHERE NOT suspended AND
 (id,auth_version)=(SELECT g.owner_id,g.auth_version FROM mcp_grants g JOIN mcp_refresh r ON r.grant_id=g.id
 WHERE r.verifier=$1 AND g.client_id=$2 AND g.resource=$3) RETURNING id`, digest, client, resource).Scan(&owner)
		if err != nil {
			return accessResult(err)
		}

		// Read the generation after obtaining the lock. A spent verifier
		// remains attributable only until this grant is deleted.
		var generation, presented, issued int64
		grant, err := scanMCPGrant(tx.QueryRowContext(ctx, `SELECT `+grantFields+`,g.generation,r.generation,g.issued_at
 FROM mcp_grants g JOIN mcp_refresh r ON r.grant_id=g.id WHERE g.owner_id=$1 AND r.verifier=$2`, owner, digest),
			&generation, &presented, &issued)
		if err != nil {
			return accessResult(err)
		}
		now, end := s.millis(), grant.ExpiresAt.UnixMilli()
		if generation != presented || generation >= maxRotations || now >= end {
			// Commit the revocation. Returning an error here would roll it back.
			_, err := tx.ExecContext(ctx, "DELETE FROM mcp_grants WHERE id=$1", grant.ID)
			return err
		}
		if now < issued || issued < grant.CreatedAt.UnixMilli() {
			return ErrAccessRevoked
		}
		tokens = newMCPTokens(grant.Grants, now, end)
		err = tx.QueryRowContext(ctx, `UPDATE mcp_grants SET access_verifier=$1,issued_at=$2,access_ends=$3,
 generation=generation+1 WHERE id=$4 RETURNING generation`, verifier(tokens.Access), now, tokens.Expires.UnixMilli(), grant.ID).Scan(&generation)
		if err != nil {
			return accessResult(err)
		}
		return s.saveRefresh(ctx, tx, tokens, grant.ID, generation, now)
	})
	return s.deliverMCP(tokens, err)
}

const grantFields = "g.id,g.client_id,g.grant_code,g.created_at,g.ends_at,g.last_used_at"

func scanMCPGrant(row interface{ Scan(...any) error }, extra ...any) (MCPGrant, error) {
	var g MCPGrant
	var mask, last any
	var start, end int64
	fields := []any{&g.ID, &g.Client, &mask, &start, &end, &last}
	if err := row.Scan(append(fields, extra...)...); err != nil {
		return MCPGrant{}, err
	}
	g.Grants, _ = decodeGrants(mask)
	if !validKeyID(g.ID) || !validKeyID(g.Client) || !mcpPermissions(g.Grants) || !mcpLifetime(start, end) {
		return MCPGrant{}, ErrAccessRevoked
	}
	g.CreatedAt, g.ExpiresAt = timestamp(start), timestamp(end)
	if last != nil {
		at := timestamp(last)
		if at.Before(g.CreatedAt) || !at.Before(g.ExpiresAt) {
			return MCPGrant{}, ErrAccessRevoked
		}
		g.LastUsedAt = &at
	}
	return g, nil
}

// AuthenticateMCP binds an opaque credential to the exact configured resource
// (including the issuer origin), the approved scopes and a live owner.
func (s *Store) AuthenticateMCP(ctx context.Context, token, resource string) (*Store, MCPGrant, error) {
	scoped := s.unscoped()
	digest := verifier(token)
	var issued, end int64
	g, err := scanMCPGrant(s.db.QueryRowContext(ctx, `SELECT `+grantFields+`,g.owner_id,g.auth_version,g.issued_at,g.access_ends
 FROM mcp_grants g JOIN users u ON g.owner_id=u.id AND g.auth_version=u.auth_version
 WHERE NOT u.suspended AND g.access_verifier=$1 AND g.resource=$2`, digest, resource),
		&scoped.owner, &scoped.authVersion, &issued, &end)
	if err != nil {
		return nil, MCPGrant{}, accessResult(err)
	}
	now := s.millis()
	if now >= end {
		// Erase the observed credential even if the clock later rolls back.
		// Never clear a concurrent replacement.
		if now >= g.ExpiresAt.UnixMilli() {
			_, err = s.db.ExecContext(ctx, "DELETE FROM mcp_grants WHERE id=$1 AND ends_at<=$2", g.ID, now)
		} else {
			_, err = s.db.ExecContext(ctx, "UPDATE mcp_grants SET access_verifier=NULL WHERE id=$1 AND access_verifier=$2", g.ID, digest)
		}
		return nil, MCPGrant{}, errors.Join(ErrAccessRevoked, err)
	}
	if issued < g.CreatedAt.UnixMilli() || now < issued || end > g.ExpiresAt.UnixMilli() || end-issued > mcpAccessMS {
		return nil, MCPGrant{}, ErrAccessRevoked
	}
	scoped.mcpID, scoped.acceptedAt = g.ID, now
	return scoped, g, nil
}

// MCPGrants lists this owner's active connections, one per registered client.
func (s *Store) MCPGrants(ctx context.Context) ([]MCPGrant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantFields+` FROM mcp_grants g
 WHERE g.owner_id=$1 AND g.auth_version=$2 AND g.created_at<=$3 AND g.ends_at>$3
 ORDER BY g.created_at DESC,g.id LIMIT $4`, s.owner, s.authVersion, s.millis(), PageSize)
	return collect(rows, err, func(g *MCPGrant) error {
		var e error
		*g, e = scanMCPGrant(rows)
		return e
	})
}

// DisconnectMCP invalidates a connection and its complete refresh history.
func (s *Store) DisconnectMCP(ctx context.Context, id string) error {
	return s.confirm(ctx, func(tx *sql.Tx) error {
		if err := s.lockActiveOwner(ctx, tx); err != nil {
			return err
		}
		return missing(tx.QueryRowContext(ctx, `DELETE FROM mcp_grants WHERE id=$1 AND owner_id=$2 AND ends_at>$3 RETURNING id`,
			id, s.owner, s.millis()).Scan(&id))
	})
}
