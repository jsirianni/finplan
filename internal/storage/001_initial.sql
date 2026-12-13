CREATE TABLE users (
    id TEXT PRIMARY KEY NOT NULL,
    provider TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    UNIQUE (provider, issuer, subject)
);

CREATE TABLE plans (
    owner_id TEXT NOT NULL REFERENCES users(id),
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    revision BIGINT NOT NULL,
    start_year INTEGER NOT NULL,
    life_age INTEGER NOT NULL,
    fi_enabled BOOLEAN NOT NULL,
    gross BOOLEAN NOT NULL,
    state TEXT NOT NULL,
    inflation INTEGER NOT NULL,
    withdrawal_rate INTEGER NOT NULL,
    debt_rate INTEGER NOT NULL,
    spending BIGINT NOT NULL,
    fi_spending BIGINT NOT NULL,
    retirement_spending BIGINT NOT NULL
);

CREATE INDEX plans_by_owner ON plans(owner_id, name, id);

CREATE TABLE people (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    age INTEGER NOT NULL,
    fi_age INTEGER NOT NULL,
    retirement_age INTEGER NOT NULL,
    income_growth INTEGER NOT NULL,
    income BIGINT NOT NULL,
    fi_income BIGINT NOT NULL,
    retirement_income BIGINT NOT NULL,
    PRIMARY KEY (plan_id, position)
);

CREATE TABLE assets (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    amount BIGINT NOT NULL,
    start_year INTEGER NOT NULL,
    expected_return INTEGER NOT NULL,
    PRIMARY KEY (plan_id, position)
);

CREATE TABLE liabilities (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    amount BIGINT NOT NULL,
    start_year INTEGER NOT NULL,
    duration INTEGER NOT NULL,
    rate INTEGER NOT NULL,
    PRIMARY KEY (plan_id, position)
);

CREATE TABLE preferences (
    owner_id TEXT PRIMARY KEY NOT NULL REFERENCES users(id),
    selected TEXT REFERENCES plans(id) ON DELETE SET NULL,
    theme TEXT NOT NULL,
    real_terms BOOLEAN NOT NULL
);
