package storage

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

// Activity errors distinguish a known rollback from an uncertain commit.
var (
	ErrCommitUnknown       = errors.New("commit outcome unknown")
	ErrActivityUnavailable = errors.New("activity could not be recorded")
	ErrActivityInvariant   = errors.New("invalid activity")
)

const maxUses = 10000

// Operation identifies a registered data operation. The empty value represents
// an authenticated denial without a matching operation.
type Operation string

// Stable operation IDs shared with the API reference.
const (
	AddAsset         Operation = "addAsset"
	UpdateAsset      Operation = "updateAsset"
	RemoveAsset      Operation = "removeAsset"
	AddLiability     Operation = "addLiability"
	UpdateLiability  Operation = "updateLiability"
	RemoveLiability  Operation = "removeLiability"
	UpdateIncome     Operation = "updateIncome"
	UpdateSpending   Operation = "updateSpending"
	CompareScenarios Operation = "compareScenarios"
	ListPlans        Operation = "listPlans"
	GetPlan          Operation = "getPlan"
	CreatePlan       Operation = "createPlan"
	DuplicatePlan    Operation = "duplicatePlan"
	SavePlan         Operation = "savePlan"
	DeletePlan       Operation = "deletePlan"
	GetPreferences   Operation = "getPreferences"
	SavePreferences  Operation = "savePreferences"
	EstimateBenefit  Operation = "estimateBenefit"
	ProjectPlan      Operation = "projectPlan"
)

func (op Operation) savesPlan() bool {
	switch op {
	case SavePlan, AddAsset, UpdateAsset, RemoveAsset, AddLiability, UpdateLiability, RemoveLiability, UpdateIncome, UpdateSpending:
		return true
	}
	return false
}

// Mutation reports whether a success is recorded with the business change.
func (op Operation) Mutation() bool {
	return op.savesPlan() || op == CreatePlan || op == DuplicatePlan || op == DeletePlan || op == SavePreferences
}

func (op Operation) valid(status int) bool {
	switch op {
	case "":
		return status == 403
	case ListPlans, GetPlan, GetPreferences, EstimateBenefit, ProjectPlan, CompareScenarios:
	default:
		if !op.Mutation() {
			return false
		}
	}
	switch status {
	case 200:
		return op != DeletePlan
	case 204:
		return op == DeletePlan
	case 400, 403, 404, 408, 409, 500, 504:
		return true
	case 503:
		return op == ProjectPlan || op == CompareScenarios || op.savesPlan()
	}
	return false
}

var publicID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func validKeyID(id string) bool { return publicID.MatchString(id) }

// Only failures before the callback succeeds are known rollbacks. Don't
// retry or manufacture a failed event after losing commit acknowledgement.
func (s *Store) confirm(ctx context.Context, fn func(*sql.Tx) error) error {
	ready := false
	err := s.transact(ctx, nil, func(tx *sql.Tx) error {
		e := fn(tx)
		ready = e == nil
		return e
	})
	if ready && err != nil {
		return ErrCommitUnknown
	}
	return err
}

func (s *Store) mutate(ctx context.Context, op Operation, fn func(*sql.Tx) error) error {
	if s.keyID == "" {
		return s.transact(ctx, nil, fn)
	}
	status := 200
	if op == DeletePlan {
		status = 204
	}
	return s.record(ctx, op, status, fn)
}

// RecordAPIKeyUse records a non-mutating result or a known failure once
// business work has released its connection.
func (s *Store) RecordAPIKeyUse(ctx context.Context, op Operation, status int) error {
	if op.Mutation() && status < 400 {
		return ErrActivityInvariant
	}
	return s.record(ctx, op, status, nil)
}

func (s *Store) record(ctx context.Context, op Operation, status int, fn func(*sql.Tx) error) error {
	if !validKeyID(s.keyID) || !op.valid(status) {
		return ErrActivityInvariant
	}
	return s.confirm(ctx, func(tx *sql.Tx) error {
		// Always lock users before preferences, plans or keys. This request
		// already passed admission and may finish even after a closure.
		var seq int64
		err := tx.QueryRowContext(ctx, `UPDATE users SET activity_seq=activity_seq+1
   WHERE id=$1 AND activity_seq<9223372036854775807 RETURNING activity_seq`, s.owner).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrActivityInvariant
		}
		if err != nil {
			return ErrActivityUnavailable
		}
		if fn != nil {
			if err = fn(tx); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO api_key_activity(owner_id,seq,key_id,at_ms,operation_id,status)
  VALUES ($1,$2,$3,$4,NULLIF($5,''),$6)`, s.owner, seq, s.keyID, s.acceptedAt, string(op), status)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE api_keys SET last_used_at=$1 WHERE owner_id=$2 AND id=$3
   AND end_kind='expiry' AND name IS NOT NULL AND created_at<=$1 AND ends_at>$1
   AND (last_used_at IS NULL OR last_used_at<$1)`, s.acceptedAt, s.owner, s.keyID)
		}
		if err == nil && seq > maxUses {
			_, err = tx.ExecContext(ctx, "DELETE FROM api_key_activity WHERE owner_id=$1 AND seq=$2", s.owner, seq-maxUses)
		}
		if err != nil {
			return ErrActivityUnavailable
		}
		return nil
	})
}

// CleanupAPIKeys is one bounded global sweep of key and MCP records.
// No business transaction or quota decision depends on its success.
func (s *Store) CleanupAPIKeys(ctx context.Context) error {
	lock := ""
	if s.postgres {
		lock = " FOR UPDATE SKIP LOCKED"
	}
	now := s.millis()
	const old = `ends_at<=$1 AND (` + closed + ` OR ` + scheduled + `)`
	const scrub = `verifier IS NOT NULL AND end_kind='expiry' AND ends_at<=$1 AND ` + scheduled
	for _, batch := range []struct {
		query  string
		cutoff int64
	}{
		// Materialize each victim set once. PostgreSQL can otherwise rescan
		// a locking LIMIT subquery during a nested loop, exceeding the batch.
		{`WITH victims AS MATERIALIZED (
 SELECT owner_id,seq FROM api_key_activity WHERE at_ms<=$1 ORDER BY at_ms,owner_id,seq LIMIT 64` + lock + `)
 DELETE FROM api_key_activity WHERE at_ms<=$1 AND (owner_id,seq) IN (SELECT owner_id,seq FROM victims)`, now - retentionMS},
		{`WITH victims AS MATERIALIZED (
 SELECT id FROM api_keys WHERE ` + old + ` ORDER BY ends_at,id LIMIT 64` + lock + `)
 DELETE FROM api_keys WHERE ` + old + ` AND id IN (SELECT id FROM victims)`, now - retentionMS},
		{`WITH victims AS MATERIALIZED (
 SELECT id FROM api_keys WHERE ` + scrub + ` ORDER BY ends_at,id LIMIT 64` + lock + `)
 ` + retireVerifier + ` WHERE ` + scrub + ` AND id IN (SELECT id FROM victims)`, now},
		{`WITH victims AS MATERIALIZED (
 SELECT owner_id,seq FROM mcp_activity WHERE at_ms<=$1 ORDER BY at_ms,owner_id,seq LIMIT 64` + lock + `)
 DELETE FROM mcp_activity WHERE at_ms<=$1 AND (owner_id,seq) IN (SELECT owner_id,seq FROM victims)`, now - retentionMS},
		{`WITH victims AS MATERIALIZED (
 SELECT id FROM mcp_grants WHERE ends_at<=$1 ORDER BY ends_at,id LIMIT 64` + lock + `)
 DELETE FROM mcp_grants WHERE ends_at<=$1 AND id IN (SELECT id FROM victims)`, now},
	} {
		if _, err := s.db.ExecContext(ctx, batch.query, batch.cutoff); err != nil {
			return err
		}
	}
	return nil
}
