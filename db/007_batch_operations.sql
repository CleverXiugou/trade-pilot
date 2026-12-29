BEGIN;

CREATE TABLE IF NOT EXISTS stock_adjustment_batches (
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    idempotency_key text NOT NULL,
    request_hash bytea NOT NULL,
    result jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, idempotency_key)
);

COMMIT;
