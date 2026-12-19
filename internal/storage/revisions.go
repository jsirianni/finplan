package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"finplan/internal/finance"
)

const (
	// MaxPlanBytes bounds each saved plan in its complete JSON representation.
	MaxPlanBytes = 1 << 20
	// RevisionLimit includes the current revision.
	RevisionLimit = 32
	// RevisionPageSize limits one page of metadata, newest revision first.
	RevisionPageSize = 10
)

// Revision describes a save without exposing financial inputs or credentials.
type Revision struct {
	Revision     int64
	At           time.Time
	Source       string
	KeyID        *string
	RestoredFrom *int64
}

// RevisionPage uses an exclusive upper bound so later saves cannot shift a page.
type RevisionPage struct {
	Items      []Revision
	NextBefore *int64
}

// RevisionDetail pairs the selected inputs with the current plan for preview.
type RevisionDetail struct {
	Metadata   Revision
	Historical finance.Plan
	Current    finance.Plan
}

func (s *Store) revisionSource(restoredFrom int64) Revision {
	if s.keyID != "" {
		return Revision{Source: "apiKey", KeyID: &s.keyID}
	}
	if restoredFrom != 0 {
		return Revision{Source: "restore", RestoredFrom: &restoredFrom}
	}
	if s.owner == "local" {
		return Revision{Source: "local"}
	}
	return Revision{Source: "browser"}
}

// The parent insert or revision-checked update already owns the plan row.
// Keep its normalized children, complete snapshot and pruning in that transaction.
func writeInputs(ctx context.Context, tx *sql.Tx, p finance.Plan, meta Revision) error {
	payload, err := json.Marshal(p)
	// A restore keeps the current name and assigns a new revision. Budget
	// six JSON bytes per name byte (e.g. \u0026), quotes and 19 int64 digits.
	const maxMetadata = 6*finance.MaxNameBytes + 2 + 19
	name, _ := json.Marshal(p.Name)
	reserve := maxMetadata - len(name) - len(strconv.FormatInt(p.Revision, 10))
	if err != nil || len(payload)+reserve > MaxPlanBytes {
		return fmt.Errorf("%w: the saved plan must fit in 1 MiB with room for a future name and revision", ErrInvalid)
	}
	if err := addChildren(ctx, tx, p); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO plan_revisions
        (plan_id,revision,at_ms,source,key_id,restored_from,snapshot)
        VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		p.ID, p.Revision, time.Now().UnixMilli(), meta.Source, meta.KeyID, meta.RestoredFrom, string(payload))
	if err == nil && p.Revision > RevisionLimit {
		_, err = tx.ExecContext(ctx, "DELETE FROM plan_revisions WHERE plan_id=$1 AND revision<=$2", p.ID, p.Revision-RevisionLimit)
	}
	return err
}

func (s *Store) canReadRevisions() bool {
	return s.keyID == "" && s.mcpID == ""
}

// RevisionPage returns only metadata, starting with the latest save when before is zero.
func (s *Store) RevisionPage(ctx context.Context, id string, before int64) (RevisionPage, error) {
	if !s.canReadRevisions() {
		return RevisionPage{}, ErrAccessRevoked
	}
	var page RevisionPage
	err := s.snapshot(ctx, func(tx *sql.Tx) error {
		var latest int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM plans WHERE id=$1 AND owner_id=$2", id, s.owner).Scan(&latest); err != nil {
			return missing(err)
		}
		if before != 0 {
			latest = min(latest, before-1)
		}
		rows, err := tx.QueryContext(ctx, `SELECT revision,at_ms,source,key_id,restored_from FROM plan_revisions
            WHERE plan_id=$1 AND revision<=$2 ORDER BY revision DESC LIMIT $3`, id, latest, RevisionPageSize+1)
		page.Items, err = collect(rows, err, func(r *Revision) error {
			var at int64
			err := rows.Scan(&r.Revision, &at, &r.Source, &r.KeyID, &r.RestoredFrom)
			return r.checkMetadata(at, err)
		})
		return err
	})
	if err != nil {
		return RevisionPage{}, err
	}
	if len(page.Items) > RevisionPageSize {
		page.Items = page.Items[:RevisionPageSize]
		page.NextBefore = &page.Items[RevisionPageSize-1].Revision
	}
	return page, nil
}

func (r *Revision) checkMetadata(at int64, err error) error {
	r.At = timestamp(at)
	if err == nil && (r.At.IsZero() || r.KeyID != nil && !validKeyID(*r.KeyID)) {
		return ErrInvalid
	}
	return err
}

// GetRevision reads both sides of the preview in one owner-scoped snapshot.
func (s *Store) GetRevision(ctx context.Context, id string, revision int64) (RevisionDetail, error) {
	if !s.canReadRevisions() {
		return RevisionDetail{}, ErrAccessRevoked
	}
	var d RevisionDetail
	err := s.snapshot(ctx, func(tx *sql.Tx) error {
		if err := s.readPlan(ctx, tx, id, &d.Current); err != nil {
			return err
		}
		return readRevision(ctx, tx, id, revision, &d)
	})
	if err != nil {
		return RevisionDetail{}, err
	}
	return d, nil
}

// The caller has checked ownership in this transaction. Require the exact
// complete encoding we wrote. A missing field must never silently become zero.
func readRevision(ctx context.Context, tx *sql.Tx, id string, revision int64, d *RevisionDetail) error {
	var payload []byte
	var at int64
	r := &d.Metadata
	err := tx.QueryRowContext(ctx, `SELECT revision,at_ms,source,key_id,restored_from,snapshot
        FROM plan_revisions WHERE plan_id=$1 AND revision=$2`, id, revision).
		Scan(&r.Revision, &at, &r.Source, &r.KeyID, &r.RestoredFrom, &payload)
	if err := r.checkMetadata(at, err); err != nil {
		return missing(err)
	}
	p := &d.Historical
	if json.Unmarshal(payload, p) != nil || p.ID != id || p.Revision != revision || p.People == nil || p.Assets == nil || p.Liabilities == nil {
		return fmt.Errorf("%w: incomplete or damaged revision", ErrInvalid)
	}
	canonical, err := json.Marshal(p)
	if err != nil || !bytes.Equal(payload, canonical) {
		return fmt.Errorf("%w: incomplete or damaged revision", ErrInvalid)
	}
	return nil
}

// Verify the projection-checked candidate against its source after taking the
// write lock. Only the current name and the new revision may differ.
func verifyRestore(ctx context.Context, tx *sql.Tx, p finance.Plan, revision int64) error {
	var d RevisionDetail
	if err := readRevision(ctx, tx, p.ID, revision, &d); err != nil {
		return err
	}
	d.Historical.Name, d.Historical.Revision = p.Name, p.Revision
	if !reflect.DeepEqual(p, d.Historical) {
		return ErrInvalid
	}
	return nil
}
