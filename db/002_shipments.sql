BEGIN;

CREATE TABLE IF NOT EXISTS shipment_outbox (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    order_id bigint NOT NULL,
    published_at timestamptz,
    UNIQUE (tenant_id, order_id),
    FOREIGN KEY (tenant_id, order_id) REFERENCES orders(tenant_id, id)
);

CREATE INDEX IF NOT EXISTS shipment_outbox_pending_idx
    ON shipment_outbox (id) WHERE published_at IS NULL;
CREATE INDEX IF NOT EXISTS shipment_outbox_tenant_idx
    ON shipment_outbox (tenant_id, id DESC);

CREATE TABLE IF NOT EXISTS shipment_notifications (
    event_id bigint PRIMARY KEY REFERENCES shipment_outbox(id),
    created_at timestamptz NOT NULL DEFAULT now()
);

COMMIT;
