package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"unicode/utf8"

	"finplan/internal/finance"
	"finplan/internal/storage"
)

// Complete items are required on append. For PATCH, nil means omitted.
// decodeReplacement rejects explicit null even on these optional fields.
type assetChanges struct {
	Name, Type    *string
	Amount        *int64
	Start, Return *int
}

type liabilityChanges struct {
	Name, Type            *string
	Amount                *int64
	Start, Duration, Rate *int
}

type incomeEdit struct {
	Revision                           int64
	Income, FIIncome, RetirementIncome *int64
	Growth                             *int
}

type spendingEdit struct {
	Revision                                 int64
	Spending, FISpending, RetirementSpending *int64
}

type editResult struct {
	Revision                                 int64
	Position                                 *int               `json:",omitempty"`
	Asset                                    *finance.Asset     `json:",omitempty"`
	Liability                                *finance.Liability `json:",omitempty"`
	Person                                   *finance.Person    `json:",omitempty"`
	Spending, FISpending, RetirementSpending *int64             `json:",omitempty"`
}

var (
	errEdit     = fmt.Errorf("%w: send Revision and the requested edit with exact, unique, non-null fields", storage.ErrInvalid)
	errPosition = fmt.Errorf("%w: use a zero-based position in the current plan", storage.ErrInvalid)
)

func editHandler(store PlanStore, op storage.Operation) http.HandlerFunc {
	return withProjectionSlot(body(func(r *http.Request, raw json.RawMessage) (any, error) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery || !utf8.Valid(raw) {
			return nil, errEdit
		}
		p, err := store.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		// Get returns detached inputs. Resolve positions only against the
		// supplied revision, then check that revision again at commit.
		var result editResult
		if err := result.apply(&p, op, r.PathValue("position"), raw); err != nil {
			return nil, err
		}
		saved, err := saveCandidate(r.Context(), store, p, op, 0)
		if err != nil {
			return nil, err
		}
		result.Revision = saved.Revision
		return result, nil
	}))
}

func decodeEdit[T any](raw json.RawMessage, request *T, revision *int64, current int64) error {
	if !decodeReplacement(raw, request) || *revision < 1 {
		return errEdit
	}
	if *revision != current {
		return storage.ErrConflict
	}
	return nil
}

func assign[T any](dst, value *T) {
	if value != nil {
		*dst = *value
	}
}

// Validate explicitly supplied FI amounts even when the phase is disabled
// and the projection ignores its inputs.
func invalidFIAmount(v *int64) bool {
	return v != nil && (*v < 0 || *v > finance.MaxMoney)
}

func (out *editResult) apply(p *finance.Plan, op storage.Operation, position string, raw json.RawMessage) error {
	i, err := strconv.Atoi(position)
	validIndex := err == nil && i >= 0 && strconv.Itoa(i) == position
	switch op {
	case storage.AddAsset:
		var in struct {
			Revision int64
			Asset    finance.Asset
		}
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		i = len(p.Assets)
		p.Assets = append(p.Assets, in.Asset)
		out.Position, out.Asset = &i, &in.Asset
	case storage.UpdateAsset:
		var in struct {
			Revision int64
			Asset    assetChanges
		}
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		if in.Asset == (assetChanges{}) {
			return errEdit
		}
		if !validIndex || i >= len(p.Assets) {
			return errPosition
		}
		a := &p.Assets[i]
		assign(&a.Name, in.Asset.Name)
		assign(&a.Type, in.Asset.Type)
		assign(&a.Amount, in.Asset.Amount)
		assign(&a.Start, in.Asset.Start)
		assign(&a.Return, in.Asset.Return)
		out.Position, out.Asset = &i, a
	case storage.AddLiability:
		var in struct {
			Revision  int64
			Liability finance.Liability
		}
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		i = len(p.Liabilities)
		p.Liabilities = append(p.Liabilities, in.Liability)
		out.Position, out.Liability = &i, &in.Liability
	case storage.UpdateLiability:
		var in struct {
			Revision  int64
			Liability liabilityChanges
		}
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		if in.Liability == (liabilityChanges{}) {
			return errEdit
		}
		if !validIndex || i >= len(p.Liabilities) {
			return errPosition
		}
		l := &p.Liabilities[i]
		assign(&l.Name, in.Liability.Name)
		assign(&l.Type, in.Liability.Type)
		assign(&l.Amount, in.Liability.Amount)
		assign(&l.Start, in.Liability.Start)
		assign(&l.Duration, in.Liability.Duration)
		assign(&l.Rate, in.Liability.Rate)
		out.Position, out.Liability = &i, l
	case storage.RemoveAsset, storage.RemoveLiability:
		var in struct{ Revision int64 }
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		out.Position = &i
		if op == storage.RemoveAsset {
			if !validIndex || i >= len(p.Assets) {
				return errPosition
			}
			removed := p.Assets[i]
			out.Asset = &removed
			p.Assets = slices.Delete(p.Assets, i, i+1)
		} else {
			if !validIndex || i >= len(p.Liabilities) {
				return errPosition
			}
			removed := p.Liabilities[i]
			out.Liability = &removed
			p.Liabilities = slices.Delete(p.Liabilities, i, i+1)
		}
	case storage.UpdateIncome:
		var in incomeEdit
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		if in == (incomeEdit{Revision: p.Revision}) || invalidFIAmount(in.FIIncome) {
			return errEdit
		}
		if !validIndex || i >= len(p.People) {
			return errPosition
		}
		person := &p.People[i]
		assign(&person.Growth, in.Growth)
		assign(&person.Income, in.Income)
		assign(&person.FIIncome, in.FIIncome)
		assign(&person.RetirementIncome, in.RetirementIncome)
		out.Position, out.Person = &i, person
	case storage.UpdateSpending:
		var in spendingEdit
		if err := decodeEdit(raw, &in, &in.Revision, p.Revision); err != nil {
			return err
		}
		if in == (spendingEdit{Revision: p.Revision}) || invalidFIAmount(in.FISpending) {
			return errEdit
		}
		assign(&p.Spending, in.Spending)
		assign(&p.FISpending, in.FISpending)
		assign(&p.RetirementSpending, in.RetirementSpending)
		out.Spending, out.FISpending, out.RetirementSpending = &p.Spending, &p.FISpending, &p.RetirementSpending
	default:
		return errEdit
	}
	return nil
}
