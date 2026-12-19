-- +goose Up
CREATE TABLE users (
    id TEXT PRIMARY KEY NOT NULL,
    provider TEXT NOT NULL,
    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    auth_version BIGINT NOT NULL DEFAULT 0,
    activity_seq BIGINT NOT NULL DEFAULT 0 CHECK (activity_seq >= 0 AND activity_seq = CAST(activity_seq AS BIGINT)),
    mcp_seq BIGINT NOT NULL DEFAULT 0 CHECK (mcp_seq >= 0 AND mcp_seq = CAST(mcp_seq AS BIGINT)),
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

-- Immutable, complete inputs. Key IDs and restore references may outlive
-- their original rows. Only deleting the plan should cascade into history.
CREATE TABLE plan_revisions (
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL CHECK (revision > 0 AND revision = CAST(revision AS BIGINT)),
    at_ms BIGINT NOT NULL CHECK (at_ms BETWEEN 0 AND 253402300799999 AND at_ms = CAST(at_ms AS BIGINT)),
    source TEXT NOT NULL CHECK (source IN ('baseline','local','browser','apiKey','restore')),
    key_id TEXT CHECK (length(key_id) BETWEEN 1 AND 128),
    restored_from BIGINT CHECK (restored_from > 0 AND restored_from < revision - 1 AND restored_from = CAST(restored_from AS BIGINT)),
    snapshot TEXT NOT NULL CHECK (octet_length(snapshot) BETWEEN 1 AND 1048576),
    CHECK ((source='apiKey') = (key_id IS NOT NULL)),
    CHECK ((source='restore') = (restored_from IS NOT NULL)),
    CHECK (source <> 'baseline' OR revision=1),
    PRIMARY KEY (plan_id, revision)
);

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
        'deletePlan','getPreferences','savePreferences','estimateBenefit','projectPlan','compareScenarios',
        'addAsset','updateAsset','removeAsset','addLiability','updateLiability','removeLiability','updateIncome','updateSpending')),
    status SMALLINT NOT NULL CHECK (status IN (200,204,400,403,404,408,409,500,503,504)),
    CHECK (operation_id IS NOT NULL OR status=403),
    PRIMARY KEY (owner_id,seq)
);

CREATE INDEX api_key_activity_by_time ON api_key_activity(owner_id,at_ms,seq);
CREATE INDEX api_key_activity_by_age ON api_key_activity(at_ms,owner_id,seq);

-- Remember the last issuance even when there is no live grant. Otherwise
-- an approval made before a connect/disconnect cycle could restore access.
CREATE TABLE mcp_consent_versions (
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE CHECK (owner_id <> 'local'),
    client_id TEXT NOT NULL CHECK (length(client_id) BETWEEN 1 AND 128),
    last_id TEXT NOT NULL CHECK (length(last_id) > 0),
    PRIMARY KEY (owner_id,client_id)
);

-- One current connection per owner and registered client. Deleting a
-- connection invalidates both token types, including all spent verifiers.
CREATE TABLE mcp_grants (
    id TEXT PRIMARY KEY NOT NULL,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE CHECK (owner_id <> 'local'),
    auth_version BIGINT NOT NULL,
    client_id TEXT NOT NULL CHECK (length(client_id) BETWEEN 1 AND 128),
    resource TEXT NOT NULL CHECK (length(resource) > 0),
    grant_code SMALLINT NOT NULL CHECK (grant_code IN (1,2,3)),
    created_at BIGINT NOT NULL CHECK (created_at BETWEEN 0 AND 253402300799999 AND created_at = CAST(created_at AS BIGINT)),
    ends_at BIGINT NOT NULL CHECK (ends_at BETWEEN 0 AND 253402300799999 AND ends_at = CAST(ends_at AS BIGINT)),
    last_used_at BIGINT CHECK (last_used_at = CAST(last_used_at AS BIGINT) AND last_used_at >= created_at AND last_used_at < ends_at),
    access_verifier TEXT UNIQUE,
    issued_at BIGINT NOT NULL CHECK (issued_at = CAST(issued_at AS BIGINT) AND issued_at >= created_at AND issued_at < ends_at),
    access_ends BIGINT NOT NULL CHECK (access_ends = CAST(access_ends AS BIGINT) AND access_ends > issued_at
        AND access_ends <= issued_at + 900000 AND access_ends <= ends_at),
    generation INTEGER NOT NULL CHECK (generation BETWEEN 0 AND 32768 AND generation = CAST(generation AS INTEGER)),
    CHECK (ends_at-created_at IN (900000,3600000,86400000,604800000,2592000000,7776000000)),
    UNIQUE (owner_id, client_id)
);
CREATE INDEX mcp_grants_by_end ON mcp_grants(ends_at,id);

-- Retain only digests so that reuse of any earlier refresh token can
-- invalidate the whole connection. The generation limit bounds this set.
CREATE TABLE mcp_refresh (
    verifier TEXT PRIMARY KEY NOT NULL,
    grant_id TEXT NOT NULL REFERENCES mcp_grants(id) ON DELETE CASCADE,
    generation INTEGER NOT NULL CHECK (generation BETWEEN 0 AND 32768 AND generation = CAST(generation AS INTEGER)),
    UNIQUE (grant_id, generation)
);

-- Keep history independently of live connections and of REST key activity.
CREATE TABLE mcp_activity (
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    seq BIGINT NOT NULL CHECK (seq > 0 AND seq = CAST(seq AS BIGINT)),
    grant_id TEXT NOT NULL,
    at_ms BIGINT NOT NULL CHECK (at_ms BETWEEN 0 AND 253402300799999 AND at_ms = CAST(at_ms AS BIGINT)),
    tool TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('success','denied','failed')),
    CHECK (tool IN ('list_plans','get_plan','run_projection','estimate_benefit','compare_scenarios') OR (tool='' AND outcome='denied')),
    PRIMARY KEY (owner_id,seq)
);
CREATE INDEX mcp_activity_by_time ON mcp_activity(owner_id,at_ms,seq);
CREATE INDEX mcp_activity_by_age ON mcp_activity(at_ms,owner_id,seq);
