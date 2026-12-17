-- Frozen v1 rows. Do not seed with current application code.
INSERT INTO users VALUES
    ('local', 'local', 'local', 'local', FALSE, 0),
    ('alice-id', 'fixture', 'issuer', 'alice', FALSE, 2),
    ('bob-id', 'fixture', 'issuer', 'bob', TRUE, 3);

INSERT INTO plans VALUES
    ('local', 'home', 'Local savings', 7, 2024, 95, TRUE, TRUE, 'NC', 225, 350, 1200, 6000001, 5000002, 4000003),
    ('alice-id', 'travel', 'Travel', 9, 2024, 95, TRUE, TRUE, 'NC', 225, 350, 1200, 6000001, 5000002, 4000003),
    ('bob-id', 'school', 'School', 4, 2024, 95, TRUE, TRUE, 'NC', 225, 350, 1200, 6000001, 5000002, 4000003);

-- Insert each pair in reverse order to distinguish position from insertion order.
INSERT INTO people SELECT id, 1, 32, 52, 65, 300, 7500000, 50000, 240000 FROM plans;
INSERT INTO people SELECT id, 0, 34, 54, 67, 210, 8200000, 75000, 360000 FROM plans;
INSERT INTO assets SELECT id, 1, 'Home', 'property', 30000000, 2026, 200 FROM plans;
INSERT INTO assets SELECT id, 0, 'Savings', 'cash', 8000001, 2024, 125 FROM plans;
INSERT INTO liabilities SELECT id, 1, 'Down payment', 'transfer', 6000000, 2026, 1, 0 FROM plans;
INSERT INTO liabilities SELECT id, 0, 'Mortgage', 'mortgage', 24000000, 2026, 30, 515 FROM plans;

INSERT INTO preferences VALUES
    ('local', 'home', 'dark', TRUE),
    ('alice-id', 'travel', 'light', TRUE),
    ('bob-id', 'school', 'dark', FALSE);

-- SHA-256 of the synthetic strings fixture-active-key and fixture-revoked-key.
INSERT INTO api_keys VALUES
    ('active01', 'alice-id', 'Active', 1700000000123, '5710a984edb5ed0094069902ac85dc06d95058562e11e331c503818963193535'),
    ('revoked1', 'alice-id', 'Revoked', 1700000000456, '687afc54b3748f62943c77fbfff0d84b3bc58eccde4aa7c16d8ad79a4d446ace');
DELETE FROM api_keys WHERE id = 'revoked1';
