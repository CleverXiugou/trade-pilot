BEGIN;

CREATE TABLE IF NOT EXISTS order_imports (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    source text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);

CREATE TABLE IF NOT EXISTS import_orders (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    import_id bigint NOT NULL,
    external_number text NOT NULL,
    payload jsonb NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'processing', 'succeeded', 'failed')),
    attempt integer NOT NULL DEFAULT 0,
    claim_until timestamptz,
    order_id bigint,
    failure text,
    UNIQUE (tenant_id, import_id, external_number),
    FOREIGN KEY (tenant_id, import_id) REFERENCES order_imports(tenant_id, id),
    FOREIGN KEY (tenant_id, order_id) REFERENCES orders(tenant_id, id)
);

CREATE INDEX IF NOT EXISTS order_imports_tenant_idx ON order_imports (tenant_id, id DESC);
CREATE INDEX IF NOT EXISTS import_orders_queue_idx ON import_orders (id) WHERE status IN ('queued', 'processing');

CREATE TABLE IF NOT EXISTS purchase_orders (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    supplier text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id)
);

CREATE TABLE IF NOT EXISTS purchase_items (
    tenant_id bigint NOT NULL,
    purchase_id bigint NOT NULL,
    sku_id bigint NOT NULL,
    quantity bigint NOT NULL CHECK (quantity > 0),
    received bigint NOT NULL DEFAULT 0 CHECK (received BETWEEN 0 AND quantity),
    PRIMARY KEY (tenant_id, purchase_id, sku_id),
    FOREIGN KEY (tenant_id, purchase_id) REFERENCES purchase_orders(tenant_id, id),
    FOREIGN KEY (tenant_id, sku_id) REFERENCES skus(tenant_id, id)
);

CREATE TABLE IF NOT EXISTS purchase_receipts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    purchase_id bigint NOT NULL,
    idempotency_key text NOT NULL,
    request_hash bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, purchase_id, idempotency_key),
    FOREIGN KEY (tenant_id, purchase_id) REFERENCES purchase_orders(tenant_id, id)
);

ALTER TABLE inventory_movements
    ADD COLUMN IF NOT EXISTS purchase_receipt_id bigint,
    DROP CONSTRAINT IF EXISTS movements_tenant_receipt_fk;
ALTER TABLE inventory_movements ADD CONSTRAINT movements_tenant_receipt_fk
    FOREIGN KEY (tenant_id, purchase_receipt_id) REFERENCES purchase_receipts(tenant_id, id);

CREATE INDEX IF NOT EXISTS purchases_tenant_idx ON purchase_orders (tenant_id, id DESC);

CREATE TABLE IF NOT EXISTS shipment_reminders (
    tenant_id bigint NOT NULL,
    order_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, order_id),
    FOREIGN KEY (tenant_id, order_id) REFERENCES orders(tenant_id, id)
);

CREATE INDEX IF NOT EXISTS orders_pending_age_idx ON orders (created_at, id) WHERE status = 'pending';

COMMIT;
