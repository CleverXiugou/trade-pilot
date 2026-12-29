package store

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// ErrImportBatchFallback signals that each order needs its own business result.
var ErrImportBatchFallback = errors.New("process the import jobs individually")

type ImportStockDemand struct {
	Available int64 `json:"available"`
	Quantity  int64 `json:"quantity"`
}

type ImportBatch struct {
	TenantID int64
	Stock    map[int64]ImportStockDemand
	orders   []importBatchOrder
}

type importBatchOrder struct {
	JobID    int64            `json:"job_id"`
	Attempt  int              `json:"attempt"`
	Key      string           `json:"key"`
	Hash     string           `json:"hash"`
	Customer string           `json:"customer"`
	Items    []orderLineInput `json:"items"`
}

func (s *Store) PrepareImportBatch(ctx context.Context, jobs []ImportJob) (ImportBatch, error) {
	if len(jobs) == 0 {
		return ImportBatch{}, ErrImportBatchFallback
	}
	batch := ImportBatch{TenantID: jobs[0].TenantID, Stock: make(map[int64]ImportStockDemand)}
	codes := make([]string, 0)
	for _, job := range jobs {
		if job.TenantID != batch.TenantID {
			return ImportBatch{}, ErrImportBatchFallback
		}
		for _, item := range job.Order.Items {
			codes = append(codes, item.Code)
		}
	}
	skus, err := s.lookupImportSKUs(ctx, batch.TenantID, codes)
	if err != nil {
		return ImportBatch{}, err
	}
	stockByID := make(map[int64]int64, len(skus))
	for _, sku := range skus {
		stockByID[sku.id] = sku.stock
	}
	for _, job := range jobs {
		draft, err := importedOrderDraft(job.Order, skus)
		if err != nil {
			return ImportBatch{}, ErrImportBatchFallback
		}
		quantities, err := normalizeOrderDraft(&draft)
		if err != nil {
			return ImportBatch{}, ErrImportBatchFallback
		}
		hash, err := orderRequestHash(draft)
		if err != nil {
			return ImportBatch{}, err
		}
		batch.orders = append(batch.orders, importBatchOrder{
			JobID: job.ID, Attempt: job.Attempt, Key: importOrderKey(job), Hash: hex.EncodeToString(hash[:]),
			Customer: draft.Customer, Items: draft.Items,
		})
		for skuID, quantity := range quantities {
			demand := batch.Stock[skuID]
			demand.Available = stockByID[skuID]
			demand.Quantity += quantity
			batch.Stock[skuID] = demand
		}
	}
	return batch, nil
}

func (s *Store) CommitImportBatch(ctx context.Context, batch ImportBatch) error {
	orders, err := json.Marshal(batch.orders)
	if err != nil {
		return err
	}
	demand, err := json.Marshal(batch.Stock)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Reserve the same idempotency keys as individual imports before touching stock.
	created, err := tx.ExecContext(ctx, `
        INSERT INTO orders (tenant_id, customer, idempotency_key, request_hash)
        SELECT $1, customer, key, decode(hash, 'hex')
        FROM jsonb_to_recordset($2::jsonb) AS input(customer text, key text, hash text)
        ORDER BY key
        ON CONFLICT (tenant_id, idempotency_key) DO NOTHING`, batch.TenantID, orders)
	if err != nil {
		return err
	}
	count, err := created.RowsAffected()
	if err != nil {
		return err
	}
	if count != int64(len(batch.orders)) {
		return ErrImportBatchFallback
	}

	// Lock stock rows in SKU order, then deduct the total once for each SKU in this batch.
	var updated int
	err = tx.QueryRowContext(ctx, `
        WITH demand AS (
            SELECT key::bigint AS id, (value->>'quantity')::bigint AS quantity FROM jsonb_each($2::jsonb)
        ), locked AS MATERIALIZED (
            SELECT s.id, d.quantity FROM demand d JOIN skus s ON s.id = d.id
            WHERE s.tenant_id = $1 AND s.enabled ORDER BY s.id FOR NO KEY UPDATE OF s
        ), changed AS (
            UPDATE skus s SET stock = s.stock - l.quantity FROM locked l
            WHERE s.tenant_id = $1 AND s.id = l.id AND s.stock >= l.quantity AND s.enabled
            RETURNING s.id
        )
        SELECT count(*) FROM changed`, batch.TenantID, demand).Scan(&updated)
	if err != nil {
		return err
	}
	if updated != len(batch.Stock) {
		return ErrImportBatchFallback
	}

	_, err = tx.ExecContext(ctx, `
        WITH detail AS (
            INSERT INTO order_items (tenant_id, order_id, sku_id, quantity, unit_price_cents)
            SELECT $1, o.id, s.id, sum(item.quantity), COALESCE(item.unit_price_cents, s.price_cents)
            FROM jsonb_to_recordset($2::jsonb) AS input(key text, items jsonb)
            JOIN orders o ON o.tenant_id = $1 AND o.idempotency_key = input.key
            CROSS JOIN LATERAL jsonb_to_recordset(input.items)
              AS item(sku_id bigint, quantity bigint, unit_price_cents bigint)
            JOIN skus s ON s.tenant_id = $1 AND s.id = item.sku_id
            GROUP BY o.id, s.id, COALESCE(item.unit_price_cents, s.price_cents)
            RETURNING tenant_id, order_id, sku_id, quantity
        )
        INSERT INTO inventory_movements (tenant_id, order_id, sku_id, delta, reason)
        SELECT tenant_id, order_id, sku_id, -sum(quantity), 'order_created'
        FROM detail GROUP BY tenant_id, order_id, sku_id`, batch.TenantID, orders)
	if err != nil {
		return err
	}
	finished, err := tx.ExecContext(ctx, `
        UPDATE import_orders r
        SET status = 'succeeded', claim_until = NULL, order_id = o.id, failure = NULL
        FROM jsonb_to_recordset($2::jsonb) AS input(job_id bigint, attempt int, key text)
        JOIN orders o ON o.tenant_id = $1 AND o.idempotency_key = input.key
        WHERE r.tenant_id = $1 AND r.id = input.job_id AND r.attempt = input.attempt
          AND r.status = 'processing'`, batch.TenantID, orders)
	if err != nil {
		return err
	}
	count, err = finished.RowsAffected()
	if err != nil {
		return err
	}
	if count != int64(len(batch.orders)) {
		return errors.New("import batch lease changed before commit")
	}
	return tx.Commit()
}
