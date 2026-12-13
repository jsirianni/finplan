CREATE TABLE plans (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    revision INTEGER NOT NULL,
    start_year INTEGER NOT NULL,
    life_age INTEGER NOT NULL,
    fi_enabled BOOLEAN NOT NULL,
    gross BOOLEAN NOT NULL,
    state TEXT NOT NULL,
    inflation INTEGER NOT NULL,
    withdrawal_rate INTEGER NOT NULL,
    debt_rate INTEGER NOT NULL,
    spending INTEGER NOT NULL,
    fi_spending INTEGER NOT NULL,
    retirement_spending INTEGER NOT NULL
);

CREATE TABLE people (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    age INTEGER NOT NULL,
    fi_age INTEGER NOT NULL,
    retirement_age INTEGER NOT NULL,
    income_growth INTEGER NOT NULL,
    income INTEGER NOT NULL,
    fi_income INTEGER NOT NULL,
    retirement_income INTEGER NOT NULL,
    PRIMARY KEY (plan_id, position)
);

CREATE TABLE assets (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    amount INTEGER NOT NULL,
    start_year INTEGER NOT NULL,
    expected_return INTEGER NOT NULL,
    PRIMARY KEY (plan_id, position)
);

CREATE TABLE liabilities (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    amount INTEGER NOT NULL,
    start_year INTEGER NOT NULL,
    duration INTEGER NOT NULL,
    rate INTEGER NOT NULL,
    PRIMARY KEY (plan_id, position)
);

CREATE TABLE preferences (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    selected TEXT REFERENCES plans(id) ON DELETE SET NULL,
    theme TEXT NOT NULL,
    real_terms BOOLEAN NOT NULL
);
INSERT INTO preferences (singleton, theme, real_terms) VALUES (1, 'light', false);
