package storage

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// KeyEvent contains only public, validated fields. Lifecycle events have
// neither an operation nor a status.
type KeyEvent struct {
	At                   time.Time
	KeyID, Type, Outcome string
	OperationID          *Operation
	Status               *int
}

type position struct {
	at, rank, seq int64
	id            string
}

func (p position) cursor() string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d.%d.%d.%s", p.at, p.rank, p.seq, p.id)))
}

func parsePosition(cursor string) (position, error) {
	var p position
	if len(cursor) > 256 {
		return p, ErrInvalid
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	parts := strings.Split(string(b), ".")
	if err != nil || len(parts) != 4 {
		return p, ErrInvalid
	}
	for i, dst := range []*int64{&p.at, &p.rank, &p.seq} {
		*dst, err = strconv.ParseInt(parts[i], 10, 64)
		if err != nil || *dst < 0 {
			return p, ErrInvalid
		}
	}
	p.id = parts[3]
	if p.at > maxMillis || p.rank > 2 || (p.rank == 1) != (p.seq > 0) || !validKeyID(p.id) || p.cursor() != cursor {
		return p, ErrInvalid
	}
	return p, nil
}

const history = `SELECT at_ms,rnk,seq,key_id,kind,operation_id,status FROM (
 SELECT created_at AS at_ms,0 AS rnk,CAST(0 AS BIGINT) AS seq,id AS key_id,'issued' AS kind,
 CAST(NULL AS TEXT) AS operation_id,CAST(NULL AS SMALLINT) AS status
 FROM api_keys WHERE owner_id=$1 AND created_at>$2 AND created_at<=$3 AND ` + validStart + `
 UNION ALL
 SELECT ends_at,2,CAST(0 AS BIGINT),id,CASE WHEN end_kind='expiry' THEN 'expired' ELSE end_kind END,
 CAST(NULL AS TEXT),CAST(NULL AS SMALLINT)
 FROM api_keys WHERE owner_id=$1 AND ends_at>$2 AND (ends_at<=$3 OR (end_kind='expiry' AND verifier IS NULL))
 AND (` + scheduled + ` OR ` + closed + `)
 UNION ALL
 SELECT at_ms,1,seq,key_id,'operation',operation_id,status FROM api_key_activity
 WHERE owner_id=$1 AND at_ms>$2 AND at_ms<=$3
) AS events WHERE (at_ms,rnk,seq,key_id)<($4,$5,$6,$7)
 ORDER BY at_ms DESC,rnk DESC,seq DESC,key_id DESC LIMIT 101`

// APIKeyActivityPage seeks strictly before a position within this owner.
// Cursors are untrusted coordinates and never identify an account.
func (s *Store) APIKeyActivityPage(ctx context.Context, before string) ([]KeyEvent, *string, error) {
	now := s.millis()
	// A durable expiry can be ahead of this process's clock. The query
	// filters out unobserved future deadlines before applying the cursor.
	bound := position{at: maxMillis, rank: 3}
	if before != "" {
		var err error
		bound, err = parsePosition(before)
		if err != nil {
			return nil, nil, err
		}
	}
	rows, err := s.db.QueryContext(ctx, history, s.owner, now-retentionMS, now, bound.at, bound.rank, bound.seq, bound.id)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }() // Preserve scan failures. Successful reads check rows.Err or Close.
	items := []KeyEvent{}
	var p position
	for rows.Next() {
		if len(items) == PageSize {
			cursor := p.cursor()
			return items, &cursor, rows.Close()
		}
		var e KeyEvent
		var raw, seq, status any
		if err := rows.Scan(&raw, &p.rank, &seq, &p.id, &e.Type, &e.OperationID, &status); err != nil {
			return nil, nil, err
		}
		e.KeyID, e.At, e.Outcome = p.id, timestamp(raw), "success"
		p.at, p.seq = e.At.UnixMilli(), number(seq)
		if !validKeyID(p.id) || e.At.IsZero() {
			return nil, nil, ErrActivityInvariant
		}
		if p.rank == 1 {
			var op Operation
			if e.OperationID != nil {
				op = *e.OperationID
				if op == "" {
					return nil, nil, ErrActivityInvariant
				}
			}
			code := int(number(status))
			if p.seq <= 0 || !op.valid(code) {
				return nil, nil, ErrActivityInvariant
			}
			e.Status = &code
			if code == 403 {
				e.Outcome = "denied"
			} else if code >= 400 {
				e.Outcome = "failed"
			}
		}
		items = append(items, e)
	}
	return items, nil, rows.Err()
}

func number(raw any) int64 {
	v, _ := raw.(int64)
	return v
}
