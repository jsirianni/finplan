-- +goose Up
CREATE TABLE users (
    id TEXT PRIMARY KEY NOT NULL,
    provider TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    auth_version BIGINT NOT NULL DEFAULT 0,
    activity_seq BIGINT NOT NULL DEFAULT 0 CHECK (activity_seq >= 0 AND activity_seq = CAST(activity_seq AS BIGINT)),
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
    name TEXT,
    created_at BIGINT CHECK (created_at BETWEEN 0 AND 253402300799999 AND created_at = CAST(created_at AS BIGINT)),
    verifier TEXT UNIQUE,
    grant_code SMALLINT CHECK (grant_code BETWEEN 1 AND 63 AND grant_code = CAST(grant_code AS INTEGER)),
    ends_at BIGINT NOT NULL CHECK (ends_at BETWEEN 0 AND 253402300799999 AND ends_at = CAST(ends_at AS BIGINT)),
    end_kind TEXT NOT NULL CHECK (end_kind IN ('expiry','revoked','suspended')),
    last_used_at BIGINT CHECK (last_used_at = CAST(last_used_at AS BIGINT)
        AND last_used_at >= created_at AND last_used_at < ends_at),
    CHECK (end_kind <> 'expiry' OR (created_at IS NOT NULL AND
        ends_at-created_at IN (900000,3600000,86400000,604800000,2592000000,7776000000))),
    CHECK ((end_kind='expiry' AND name IS NOT NULL AND grant_code IS NOT NULL) OR
        (name IS NULL AND grant_code IS NULL AND verifier IS NULL AND last_used_at IS NULL))
);

CREATE INDEX api_keys_by_owner ON api_keys(owner_id, created_at, id);
CREATE INDEX api_keys_by_end ON api_keys(ends_at, id);
CREATE INDEX api_keys_to_scrub ON api_keys(ends_at, id) WHERE verifier IS NOT NULL AND end_kind='expiry';

-- A use can outlive its key, including requests in flight during removal.
CREATE TABLE api_key_activity (
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    seq BIGINT NOT NULL CHECK (seq > 0 AND seq = CAST(seq AS BIGINT)),
    key_id TEXT NOT NULL,
    at_ms BIGINT NOT NULL CHECK (at_ms BETWEEN 0 AND 253402300799999 AND at_ms = CAST(at_ms AS BIGINT)),
    operation_id TEXT CHECK (operation_id IN ('listPlans','getPlan','createPlan','duplicatePlan','savePlan',
        'deletePlan','getPreferences','savePreferences','estimateBenefit','projectPlan')),
    status SMALLINT NOT NULL CHECK (status IN (200,204,400,403,404,408,409,500,503,504)),
    CHECK (operation_id IS NOT NULL OR status=403),
    PRIMARY KEY (owner_id,seq)
);

CREATE INDEX api_key_activity_by_time ON api_key_activity(owner_id,at_ms,seq);
CREATE INDEX api_key_activity_by_age ON api_key_activity(at_ms,owner_id,seq);
