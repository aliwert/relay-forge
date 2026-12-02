ALTER TABLE deliveries ADD COLUMN replay_generation INTEGER NOT NULL DEFAULT 0 CHECK (replay_generation >= 0);
ALTER TABLE deliveries ADD COLUMN replay_of UUID;
ALTER TABLE deliveries ADD COLUMN replayed_by_key_id UUID;

ALTER TABLE deliveries DROP CONSTRAINT deliveries_event_endpoint_unique;
ALTER TABLE deliveries
    ADD CONSTRAINT deliveries_event_endpoint_generation_unique
    UNIQUE (event_id, endpoint_id, replay_generation);

ALTER TABLE deliveries ADD CONSTRAINT deliveries_tenant_id_unique UNIQUE (tenant_id, id);
ALTER TABLE api_keys ADD CONSTRAINT api_keys_tenant_id_unique UNIQUE (tenant_id, id);

ALTER TABLE deliveries
    ADD CONSTRAINT deliveries_replay_of_fk
    FOREIGN KEY (tenant_id, replay_of) REFERENCES deliveries (tenant_id, id) ON DELETE RESTRICT;
ALTER TABLE deliveries
    ADD CONSTRAINT deliveries_replayed_by_fk
    FOREIGN KEY (tenant_id, replayed_by_key_id) REFERENCES api_keys (tenant_id, id) ON DELETE RESTRICT;

ALTER TABLE deliveries
    ADD CONSTRAINT deliveries_replay_fields_check CHECK (
        (replay_generation = 0 AND replay_of IS NULL AND replayed_by_key_id IS NULL)
        OR (replay_generation > 0 AND replay_of IS NOT NULL AND replayed_by_key_id IS NOT NULL)
    );

CREATE INDEX deliveries_replay_of_idx ON deliveries (tenant_id, replay_of) WHERE replay_of IS NOT NULL;
