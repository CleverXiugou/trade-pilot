BEGIN;

ALTER TABLE skus ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
CREATE INDEX IF NOT EXISTS order_items_tenant_sku_idx ON order_items (tenant_id, sku_id);
CREATE INDEX IF NOT EXISTS purchase_items_tenant_sku_idx ON purchase_items (tenant_id, sku_id);

COMMIT;
