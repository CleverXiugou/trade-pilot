package store

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxBatchSize = 50

var (
	ErrInvalidStockBatch        = errors.New("provide 1 to 50 unique SKUs, nonzero deltas between -1000000 and 1000000, and an adjustment reason")
	ErrInvalidNotificationBatch = errors.New("provide 1 to 50 unique order IDs")
)

type StockAdjustmentItem struct {
	SKUID int64 `json:"sku_id" binding:"required,gt=0"`
	Delta int64 `json:"delta" binding:"required,gte=-1000000,lte=1000000"`
}

type StockAdjustmentBatch struct {
	Reason string                `json:"reason" binding:"required,max=120"`
	Items  []StockAdjustmentItem `json:"items" binding:"required,min=1,max=50,dive"`
}

type StockAdjustmentResult struct {
	SKUID int64 `json:"sku_id"`
	Delta int64 `json:"delta"`
	Stock int64 `json:"stock"`
}

func normalizeStockBatch(input StockAdjustmentBatch) (StockAdjustmentBatch, error) {
	input.Reason = strings.TrimSpace(input.Reason)
	if input.Reason == "" || utf8.RuneCountInString(input.Reason) > 120 || strings.ContainsRune(input.Reason, 0) ||
		len(input.Items) < 1 || len(input.Items) > MaxBatchSize {
		return StockAdjustmentBatch{}, ErrInvalidStockBatch
	}
	input.Items = slices.Clone(input.Items)
	// All inventory-changing transactions acquire SKU locks in ascending order.
	slices.SortFunc(input.Items, func(a, b StockAdjustmentItem) int { return cmp.Compare(a.SKUID, b.SKUID) })
	for i, item := range input.Items {
		if item.SKUID <= 0 || item.Delta == 0 || item.Delta < -1000000 || item.Delta > 1000000 ||
			(i > 0 && input.Items[i-1].SKUID == item.SKUID) {
			return StockAdjustmentBatch{}, ErrInvalidStockBatch
		}
	}
	return input, nil
}

// AdjustStockBatch changes inventory and writes its ledger in one transaction.
// A replay returns the original committed stock values, not current inventory.
func (s *Store) AdjustStockBatch(ctx context.Context, tenantID int64, key string, input StockAdjustmentBatch) ([]StockAdjustmentResult, error) {
	input, err := normalizeStockBatch(input)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 128 || strings.ContainsRune(key, 0) {
		return nil, ErrInvalidStockBatch
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(payload)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var inserted string
	err = tx.QueryRowContext(ctx, `
        INSERT INTO stock_adjustment_batches (tenant_id, idempotency_key, request_hash)
        VALUES ($1, $2, $3) ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
        RETURNING idempotency_key`, tenantID, key, hash[:]).Scan(&inserted)
	if errors.Is(err, sql.ErrNoRows) {
		var originalHash, resultJSON []byte
		if err := tx.QueryRowContext(ctx, `
            SELECT request_hash, result FROM stock_adjustment_batches
            WHERE tenant_id = $1 AND idempotency_key = $2`, tenantID, key).Scan(&originalHash, &resultJSON); err != nil {
			return nil, err
		}
		if !bytes.Equal(originalHash, hash[:]) {
			return nil, ErrIdempotencyConflict
		}
		var result []StockAdjustmentResult
		if err := json.Unmarshal(resultJSON, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	if err != nil {
		return nil, err
	}

	results := make([]StockAdjustmentResult, 0, len(input.Items))
	for _, item := range input.Items {
		stock, _, err := changeStock(ctx, tx, tenantID, item.SKUID, item.Delta, false)
		if err != nil {
			return nil, err
		}
		if err := recordMovement(ctx, tx, tenantID, item.SKUID, nil, item.Delta, "manual: "+input.Reason); err != nil {
			return nil, err
		}
		results = append(results, StockAdjustmentResult{SKUID: item.SKUID, Delta: item.Delta, Stock: stock})
	}
	encoded, err := json.Marshal(results)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE stock_adjustment_batches SET result = $3::jsonb
        WHERE tenant_id = $1 AND idempotency_key = $2`, tenantID, key, string(encoded)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

type NotificationBatchInput struct {
	OrderIDs []int64 `json:"order_ids" binding:"required,min=1,max=50,dive,gt=0"`
}

type NotificationBatchResult struct {
	OrderID int64  `json:"order_id"`
	Status  string `json:"status"`
}

func normalizeOrderIDs(ids []int64) ([]int64, error) {
	if len(ids) < 1 || len(ids) > MaxBatchSize {
		return nil, ErrInvalidNotificationBatch
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for i, id := range ids {
		if id <= 0 || (i > 0 && id == ids[i-1]) {
			return nil, ErrInvalidNotificationBatch
		}
	}
	return ids, nil
}

// QueueShipmentNotifications repairs/requeues missing notifications for shipped
// orders. Completed notification records are never duplicated or deleted.
func (s *Store) QueueShipmentNotifications(ctx context.Context, tenantID int64, input NotificationBatchInput) ([]NotificationBatchResult, error) {
	ids, err := normalizeOrderIDs(input.OrderIDs)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Validate the entire selection, locking each order before writing outbox rows.
	for _, id := range ids {
		var status string
		if err := tx.QueryRowContext(ctx, `
            SELECT status FROM orders WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, tenantID, id).Scan(&status); err != nil {
			return nil, queryError(err)
		}
		if status != Shipped {
			return nil, ErrInvalidStatus
		}
	}
	results := make([]NotificationBatchResult, 0, len(ids))
	for _, id := range ids {
		var eventID int64
		if err := tx.QueryRowContext(ctx, `
            INSERT INTO shipment_outbox (tenant_id,order_id) VALUES ($1,$2)
            ON CONFLICT (tenant_id,order_id) DO UPDATE SET order_id=EXCLUDED.order_id
            RETURNING id`, tenantID, id).Scan(&eventID); err != nil {
			return nil, err
		}
		// If already published but not recorded, make it eligible for relay again.
		// A concurrent consumer may still finish after this check; its unique
		// event_id constraint makes duplicate delivery harmless.
		var recorded bool
		if err := tx.QueryRowContext(ctx, `
            SELECT EXISTS (SELECT 1 FROM shipment_notifications WHERE event_id=$1)`, eventID).Scan(&recorded); err != nil {
			return nil, err
		}
		status := "already_recorded"
		if !recorded {
			if _, err := tx.ExecContext(ctx, `UPDATE shipment_outbox SET published_at=NULL WHERE id=$1 AND published_at IS NOT NULL`, eventID); err != nil {
				return nil, err
			}
			status = "queued"
		}
		results = append(results, NotificationBatchResult{OrderID: id, Status: status})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}
