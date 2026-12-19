package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// MCPEvent identifies an attempted tool call by public connection ID.
// The empty tool is reserved for an unmapped, denied operation.
type MCPEvent struct {
	ID, Tool, Outcome string
	At                time.Time
}

func validMCPEvent(tool, outcome string) bool {
	switch tool {
	case "list_plans", "get_plan", "run_projection", "compare_scenarios", "estimate_benefit":
		return outcome == "success" || outcome == "denied" || outcome == "failed"
	case "":
		return outcome == "denied"
	}
	return false
}

// RecordMCPUse attributes one tool call to the authenticated connection.
// Already admitted work may finish after disconnect. Only advance the last
// use of that exact connection, never its replacement.
func (s *Store) RecordMCPUse(ctx context.Context, id, tool, outcome string) error {
	if s.mcpID == "" || id != s.mcpID || !validMCPEvent(tool, outcome) {
		return ErrActivityInvariant
	}
	return s.confirm(ctx, func(tx *sql.Tx) error {
		var seq int64
		err := tx.QueryRowContext(ctx, `UPDATE users SET mcp_seq=mcp_seq+1
 WHERE id=$1 AND mcp_seq<9223372036854775807 RETURNING mcp_seq`, s.owner).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrActivityInvariant
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO mcp_activity (owner_id,seq,grant_id,at_ms,tool,outcome)
 VALUES ($1,$2,$3,$4,$5,$6)`, s.owner, seq, id, s.acceptedAt, tool, outcome)
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE mcp_grants SET last_used_at=$1 WHERE owner_id=$2 AND id=$3
 AND (last_used_at IS NULL OR last_used_at<$1)`, s.acceptedAt, s.owner, id)
		}
		if err == nil && seq > maxUses {
			_, err = tx.ExecContext(ctx, "DELETE FROM mcp_activity WHERE owner_id=$1 AND seq=$2", s.owner, seq-maxUses)
		}
		if err != nil {
			return ErrActivityUnavailable
		}
		return nil
	})
}

// MCPHistory pages through this owner's calls independently of REST history.
// Enforce the retention window on every read, even when cleanup is delayed.
func (s *Store) MCPHistory(ctx context.Context, cursor string) ([]MCPEvent, *string, error) {
	now := s.millis()
	bound := position{at: now + 1}
	if cursor != "" {
		var err error
		bound, err = parsePosition(cursor)
		if err != nil || bound.rank != 1 {
			return nil, nil, ErrInvalid
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT at_ms,seq,grant_id,tool,outcome FROM mcp_activity
 WHERE owner_id=$1 AND at_ms>$2 AND at_ms<=$3 AND (at_ms,seq)<($4,$5)
 ORDER BY at_ms DESC,seq DESC LIMIT $6`, s.owner, now-retentionMS, now, bound.at, bound.seq, PageSize+1)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }() // Preserve scan failures. Successful reads check rows.Err or Close.
	events := []MCPEvent{}
	p := position{rank: 1}
	for rows.Next() {
		if len(events) == PageSize {
			next := p.cursor()
			return events, &next, rows.Close()
		}
		var e MCPEvent
		if err := rows.Scan(&p.at, &p.seq, &e.ID, &e.Tool, &e.Outcome); err != nil {
			return nil, nil, err
		}
		e.At, p.id = timestamp(p.at), e.ID
		if !validKeyID(e.ID) || !validMCPEvent(e.Tool, e.Outcome) || e.At.IsZero() || p.seq <= 0 {
			return nil, nil, ErrActivityInvariant
		}
		events = append(events, e)
	}
	return events, nil, rows.Err()
}
