CREATE TABLE delivery_attempts (
    id UUID PRIMARY KEY,
    delivery_id UUID NOT NULL REFERENCES deliveries(id) ON DELETE CASCADE,
    attempt_number INTEGER NOT NULL CHECK (attempt_number > 0),
    lease_token UUID NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    outcome TEXT CHECK (outcome IS NULL OR outcome IN ('success', 'failure')),
    status_code INTEGER,
    duration_ms BIGINT CHECK (duration_ms IS NULL OR duration_ms >= 0),
    error_code TEXT CHECK (error_code IS NULL OR length(error_code) <= 64),
    response_excerpt TEXT,
    CONSTRAINT delivery_attempts_attempt_unique UNIQUE (delivery_id, attempt_number)
);

CREATE INDEX delivery_attempts_history_idx ON delivery_attempts (delivery_id, attempt_number DESC);

ALTER TABLE deliveries
    ADD CONSTRAINT deliveries_lease_fields_check CHECK (
        (state = 'leased' AND lease_owner IS NOT NULL AND lease_token IS NOT NULL AND lease_expires_at IS NOT NULL)
        OR (state <> 'leased' AND lease_owner IS NULL AND lease_token IS NULL AND lease_expires_at IS NULL)
    );

CREATE INDEX deliveries_expired_lease_idx ON deliveries (lease_expires_at)
    WHERE state = 'leased';
