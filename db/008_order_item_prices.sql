BEGIN;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'order_items'::regclass AND conname = 'order_items_pkey'
    ) THEN
        ALTER TABLE order_items
            DROP CONSTRAINT order_items_pkey,
            ADD CONSTRAINT order_items_price_pkey PRIMARY KEY (tenant_id, order_id, sku_id, unit_price_cents);
    END IF;
END;
$$;

COMMIT;
