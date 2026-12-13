package finance

// Plan collects the inputs for one household scenario.
type Plan struct {
	ID, Name                                 string
	Revision                                 int64
	Year, LifeAge                            int
	FIEnabled, Gross                         bool
	State                                    string
	Inflation, WithdrawalRate, DebtRate      int
	Spending, FISpending, RetirementSpending int64
	People                                   []Person
	Assets                                   []Asset
	Liabilities                              []Liability
}

// Person records ages, earnings and income growth for one member of a plan.
type Person struct {
	Age, FIAge, RetirementAge, Growth  int
	Income, FIIncome, RetirementIncome int64
}

// Asset describes a holding or income stream starting in a calendar year.
type Asset struct {
	Name, Type    string
	Amount        int64
	Start, Return int
}

// Liability describes a scheduled loan, expense or transfer.
type Liability struct {
	Name, Type            string
	Amount                int64
	Start, Duration, Rate int
}

// Projection contains the opening snapshot, annual results and milestones.
type Projection struct {
	retirementAge int
	Rows          []Row
	Summary       Summary
}

// Summary reports household milestones and projected net worth in cents.
type Summary struct {
	FIAge, FIYear, ShortfallYear int
	Progress                     int
	RetirementWorth, EndingWorth int64
}

// Row captures balances and cash flows at opening or at one annual close.
type Row struct {
	Year, Age                                      int
	Phase                                          string
	Opening, FI, Shortfall                         bool
	Employment, FIIncome, RetirementIncome         int64
	Progress                                       int
	StartWorth, GrossIncome, NetIncome, Pension    int64
	Living, Expenses, Payments, CashFlow           int64
	Growth, Contributions, Withdrawals             int64
	Assets, Liabilities, NetWorth, Target, Passive int64
	Debt, DebtInterest, DebtRepaid                 int64
	Taxes                                          Taxes
	Accounts                                       []Account
	Costs                                          []Cost
}

// Account tracks the balance and annual changes for an individual asset.
type Account struct {
	Name                                        string
	Balance, Growth, Contributions, Withdrawals int64
}

// Cost breaks down a liability payment and any remaining balance.
type Cost struct {
	Name                                 string
	Amount, Principal, Interest, Balance int64
}
