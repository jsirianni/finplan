package finance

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

type Person struct {
	Age, FIAge, RetirementAge, Growth  int
	Income, FIIncome, RetirementIncome int64
}

type Asset struct {
	Name, Type    string
	Amount        int64
	Start, Return int
}

type Liability struct {
	Name, Type            string
	Amount                int64
	Start, Duration, Rate int
}

type Projection struct {
	retirementAge int
	Rows          []Row
	Summary       Summary
}

type Summary struct {
	FIAge, FIYear, ShortfallYear int
	Progress                     int
	RetirementWorth, EndingWorth int64
}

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

type Account struct {
	Name                                        string
	Balance, Growth, Contributions, Withdrawals int64
}

type Cost struct {
	Name                                 string
	Amount, Principal, Interest, Balance int64
}
