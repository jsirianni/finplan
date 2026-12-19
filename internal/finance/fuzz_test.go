package finance

import "testing"

func FuzzEstimateTaxes(f *testing.F) {
	f.Add(int64(0), "", false, uint16(100))
	f.Add(int64(1_610_000), "TX", false, uint16(100))
	f.Add(int64(10_000_000), "CA", true, uint16(100))
	f.Add(int64(18_450_000), "NJ", false, uint16(100))
	f.Add(MaxMoney, "NY", true, uint16(200))
	f.Fuzz(func(t *testing.T, gross int64, state string, joint bool, percent uint16) {
		if gross < 0 || gross > MaxMoney || percent == 0 || (state != "" && !ValidState(state)) {
			t.Skip()
		}
		factor := float64(percent) / 100
		got := EstimateTaxes(gross, state, joint, factor)
		if got != EstimateTaxes(gross, state, joint, factor) {
			t.Fatal("tax estimate changed for identical inputs")
		}
		if got.Federal < 0 || got.State < 0 || got.FICA < 0 || got.Federal+got.State+got.FICA > gross {
			t.Fatalf("invalid taxes %+v for gross %d", got, gross)
		}
		other := EstimateTaxes(gross, state, !joint, factor)
		if got.State != other.State || got.FICA != other.FICA {
			t.Fatalf("filing status changed state or payroll tax: %+v vs %+v", got, other)
		}
	})
}

func FuzzPlanValidation(f *testing.F) {
	f.Add(32, 100, 55, 67, int64(0))
	f.Add(18, 120, 119, 120, MaxMoney)
	f.Add(32, 32, 55, 67, int64(1))
	f.Add(32, 100, 67, 67, int64(1))
	f.Add(32, 100, 55, 67, MaxMoney+1)
	f.Add(32, 100, 55, 67, int64(-1))
	f.Fuzz(func(t *testing.T, age, life, fi, retirement int, income int64) {
		p := Default(2026)
		p.LifeAge = life
		person := &p.People[0]
		person.Age, person.FIAge, person.RetirementAge = age, fi, retirement
		person.FIIncome = income

		// Disabling FI relaxes the FI age constraint, but saved amounts must remain valid.
		validAges := 18 <= age && age < life && life <= 120 && 18 <= retirement && retirement <= 120
		amountInRange := 0 <= income && income <= MaxMoney
		validFIAge := 18 <= fi && fi < retirement
		if err := p.Validate(); (err == nil) != (validAges && amountInRange && validFIAge) {
			t.Fatalf("unexpected validation result with FI enabled: %v", err)
		}
		p.FIEnabled = false
		if err := p.Validate(); (err == nil) != (validAges && amountInRange) {
			t.Fatalf("unexpected validation result with FI disabled: %v", err)
		}
		person.FIIncome, p.FISpending = 0, income
		if err := p.Validate(); (err == nil) != (validAges && amountInRange) {
			t.Fatalf("unexpected FI spending validation result with FI disabled: %v", err)
		}
	})
}
