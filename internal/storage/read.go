package storage

import (
	"context"
	"database/sql"

	"finplan/internal/finance"
)

// List returns the first page of plan summaries.
func (s *Store) List(ctx context.Context) ([]Summary, error) {
	return s.ListPage(ctx, 0)
}

// ListPage returns at most PageSize plans ordered by name and ID.
func (s *Store) ListPage(ctx context.Context, offset int) ([]Summary, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,revision FROM plans WHERE owner_id=$1 ORDER BY name,id LIMIT $2 OFFSET $3", s.owner, PageSize, offset)
	return collect(rows, err, func(x *Summary) error { return rows.Scan(&x.ID, &x.Name, &x.Revision) })
}

func collect[T any](rows *sql.Rows, err error, scan func(*T) error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }() // Preserve scan failures. Successful reads check rows.Err or Close.
	items := []T{}
	for rows.Next() {
		var x T
		if err := scan(&x); err != nil {
			return nil, err
		}
		items = append(items, x)
	}
	return items, rows.Err()
}

func (s *Store) snapshot(ctx context.Context, fn func(*sql.Tx) error) error {
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	return s.transact(ctx, opts, fn)
}

// Get reads a plan and its ordered child records from the same snapshot.
func (s *Store) Get(ctx context.Context, id string) (finance.Plan, error) {
	var p finance.Plan
	err := s.snapshot(ctx, func(tx *sql.Tx) error {
		return s.readPlan(ctx, tx, id, &p)
	})
	return p, err
}

// GetPair reads two independent plans from one snapshot, even when the IDs
// match. A caller may apply temporary edits after the transaction is closed.
func (s *Store) GetPair(ctx context.Context, first, second string) (finance.Plan, finance.Plan, error) {
	var a, b finance.Plan
	err := s.snapshot(ctx, func(tx *sql.Tx) error {
		if err := s.readPlan(ctx, tx, first, &a); err != nil {
			return err
		}
		return s.readPlan(ctx, tx, second, &b)
	})
	if err != nil {
		return finance.Plan{}, finance.Plan{}, err
	}
	return a, b, nil
}

func (s *Store) readPlan(ctx context.Context, tx *sql.Tx, id string, p *finance.Plan) error {
	if err := tx.QueryRowContext(ctx, `SELECT id,name,revision,start_year,life_age,fi_enabled,gross,state,
            inflation,withdrawal_rate,debt_rate,spending,fi_spending,retirement_spending FROM plans WHERE id=$1 AND owner_id=$2`, id, s.owner).
		Scan(&p.ID, &p.Name, &p.Revision, &p.Year, &p.LifeAge, &p.FIEnabled, &p.Gross, &p.State,
			&p.Inflation, &p.WithdrawalRate, &p.DebtRate, &p.Spending, &p.FISpending, &p.RetirementSpending); err != nil {
		return missing(err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT age,fi_age,retirement_age,income_growth,income,fi_income,retirement_income
            FROM people WHERE plan_id=$1 ORDER BY position`, id)
	p.People, err = collect(rows, err, func(x *finance.Person) error {
		return rows.Scan(&x.Age, &x.FIAge, &x.RetirementAge, &x.Growth, &x.Income, &x.FIIncome, &x.RetirementIncome)
	})
	if err != nil {
		return err
	}
	rows, err = tx.QueryContext(ctx, "SELECT name,type,amount,start_year,expected_return FROM assets WHERE plan_id=$1 ORDER BY position", id)
	p.Assets, err = collect(rows, err, func(x *finance.Asset) error {
		return rows.Scan(&x.Name, &x.Type, &x.Amount, &x.Start, &x.Return)
	})
	if err != nil {
		return err
	}
	rows, err = tx.QueryContext(ctx, "SELECT name,type,amount,start_year,duration,rate FROM liabilities WHERE plan_id=$1 ORDER BY position", id)
	p.Liabilities, err = collect(rows, err, func(x *finance.Liability) error {
		return rows.Scan(&x.Name, &x.Type, &x.Amount, &x.Start, &x.Duration, &x.Rate)
	})
	return err
}
