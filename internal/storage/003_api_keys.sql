CREATE TABLE api_keys (
    id TEXT PRIMARY KEY NOT NULL,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    verifier TEXT NOT NULL UNIQUE
);

CREATE INDEX api_keys_by_owner ON api_keys(owner_id, created_at, id);
