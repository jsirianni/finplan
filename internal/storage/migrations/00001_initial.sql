-- +goose Up
CREATE TABLE users (
    id TEXT PRIMARY KEY NOT NULL,
    provider TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    auth_version BIGINT NOT NULL DEFAULT 0,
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

CREATE TABLE api_keys (
    id TEXT PRIMARY KEY NOT NULL,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    verifier TEXT NOT NULL UNIQUE,
    grant_code SMALLINT NOT NULL CONSTRAINT api_keys_grant_code_valid
        CHECK (grant_code BETWEEN 1 AND 63 AND grant_code = CAST(grant_code AS INTEGER))
);

CREATE INDEX api_keys_by_owner ON api_keys(owner_id, created_at, id);
