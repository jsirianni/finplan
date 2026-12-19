// Package finance projects annual household cash flows without I/O.
// Amounts are cents, rates are basis points and years are calendar years.
package finance

import (
	"errors"
	"fmt"
	"strings"
)

// MaxMoney is the largest permitted input amount in cents.
const MaxMoney int64 = 1_000_000_000_000_000

// MaxNameBytes bounds plan and item names before JSON escaping.
const MaxNameBytes = 256

// Default constructs a Baseline plan starting in year with zero financial amounts.
func Default(year int) Plan {
	return Plan{Name: "Baseline", Year: year, LifeAge: 100, FIEnabled: true, Inflation: 300, WithdrawalRate: 400, DebtRate: 1500,
		People: []Person{{Age: 32, FIAge: 55, RetirementAge: 67, Growth: 300}},
		Assets: []Asset{{Name: "General investments", Type: "equity", Start: year, Return: 800}}, Liabilities: []Liability{}}
}

func validAmount(n int64) bool { return n >= 0 && n <= MaxMoney }
func validAge(n int) bool      { return n >= 18 && n <= 120 }
func validRate(n int) bool     { return n >= -10000 && n <= 10000 }
func validName(s string) bool {
	return len(s) <= MaxNameBytes && !strings.ContainsRune(s, 0) && strings.TrimSpace(s) != ""
}

// Validate checks the plan inputs before storage or projection.
func (p Plan) Validate() error {
	if !validName(p.Name) || p.Year < 1900 || p.Year > 9999 {
		return errors.New("enter a plan name and valid starting year")
	}
	if len(p.People) < 1 || len(p.People) > 2 || !validAge(p.LifeAge) || p.LifeAge <= p.People[0].Age {
		return errors.New("choose one or two people and a life expectancy above the primary age, up to 120")
	}
	if strings.ContainsRune(p.State, 0) || p.Gross && p.State != "" && !ValidState(p.State) {
		return errors.New("choose a US state or the default estimate")
	}
	if p.Inflation < -500 || p.Inflation > 2000 || p.WithdrawalRate < 0 || p.WithdrawalRate > 10000 || p.DebtRate < 0 || p.DebtRate > 10000 {
		return errors.New("inflation must be −5% to 20%, withdrawal and debt rates 0% to 100%")
	}
	if !validAmount(p.Spending) || !validAmount(p.RetirementSpending) || !validAmount(p.FISpending) {
		return errors.New("enter nonnegative spending within the supported amount range")
	}
	for i, v := range p.People {
		if !validAge(v.Age) || !validAge(v.RetirementAge) || !validRate(v.Growth) || !validAmount(v.Income) || !validAmount(v.RetirementIncome) {
			return fmt.Errorf("person %d: check ages (18–120), income and growth (−100%% to 100%%)", i+1)
		}
		if !validAmount(v.FIIncome) || p.FIEnabled && (!validAge(v.FIAge) || v.FIAge >= v.RetirementAge) {
			return fmt.Errorf("person %d: FI requires nonnegative income and an age of at least 18 before retirement", i+1)
		}
	}
	if len(p.Assets) > 256 || len(p.Liabilities) > 256 {
		return errors.New("a plan supports 256 assets and 256 liabilities")
	}
	for i, a := range p.Assets {
		switch a.Type {
		case "cash", "equity", "property", "crypto", "bonds", "retirement", "inheritance", "pension":
		default:
			return fmt.Errorf("asset %d: unknown type", i+1)
		}
		if !validName(a.Name) || a.Start < p.Year || a.Start > 9999 || !validAmount(a.Amount) || !validRate(a.Return) {
			return fmt.Errorf("asset %d: check name, amount, start year and return (−100%% to 100%%)", i+1)
		}
	}
	for i, l := range p.Liabilities {
		switch l.Type {
		case "mortgage", "loan":
			if l.Rate < 0 {
				return fmt.Errorf("liability %d: loan interest cannot be negative", i+1)
			}
		case "expense", "transfer":
		default:
			return fmt.Errorf("liability %d: unknown type", i+1)
		}
		if !validName(l.Name) || l.Start < p.Year || l.Start > 9999 || !validAmount(l.Amount) || !validRate(l.Rate) || l.Duration < 1 || l.Duration > 150 {
			return fmt.Errorf("liability %d: check name, amount, start year, rate and duration (1–150 years)", i+1)
		}
	}
	return nil
}
