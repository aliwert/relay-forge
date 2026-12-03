CREATE TABLE endpoint_secrets (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    endpoint_id UUID NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    ciphertext BYTEA NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('active', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT endpoint_secrets_version_unique UNIQUE (endpoint_id, version)
);

ALTER TABLE endpoint_secrets
    ADD CONSTRAINT endpoint_secrets_endpoint_fk
    FOREIGN KEY (tenant_id, endpoint_id) REFERENCES endpoints (tenant_id, id) ON DELETE CASCADE;

CREATE INDEX endpoint_secrets_history_idx ON endpoint_secrets (tenant_id, endpoint_id, version DESC);

ALTER TABLE endpoints
    ADD COLUMN signing_secret_version INTEGER NOT NULL DEFAULT 1 CHECK (signing_secret_version > 0);

INSERT INTO endpoint_secrets (id, tenant_id, endpoint_id, version, ciphertext, status, created_at)
SELECT gen_random_uuid(), tenant_id, id, 1, signing_secret_ciphertext, 'active', created_at
FROM endpoints;

ALTER TABLE delivery_attempts ADD COLUMN secret_version INTEGER;

CREATE TABLE rate_limit_counters (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    bucket TEXT NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    count INTEGER NOT NULL DEFAULT 0 CHECK (count >= 0),
    PRIMARY KEY (tenant_id, bucket, window_start)
);
