package store

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

type ImportItem struct {
	Code           string `json:"sku_code"`
	Quantity       int64  `json:"quantity"`
	UnitPriceCents *int64 `json:"unit_price_cents,omitempty"`
}

type ImportOrder struct {
	Number   string       `json:"external_number"`
	Customer string       `json:"customer"`
	Items    []ImportItem `json:"items"`
}

type ImportSummary struct {
	ID         int64     `json:"id"`
	Source     string    `json:"source"`
	CreatedAt  time.Time `json:"created_at"`
	Total      int       `json:"total"`
	Queued     int       `json:"queued"`
	Processing int       `json:"processing"`
	Succeeded  int       `json:"succeeded"`
	Failed     int       `json:"failed"`
}

type ImportResult struct {
	Number  string  `json:"external_number"`
	Status  string  `json:"status"`
	OrderID *int64  `json:"order_id,omitempty"`
	Failure *string `json:"failure,omitempty"`
}

type ImportDetail struct {
	ImportSummary
	Results []ImportResult `json:"results"`
}

func (s *Store) QueueImport(ctx context.Context, tenantID int64, source string, orders []ImportOrder) (ImportSummary, error) {
	batch := ImportSummary{Source: source, Total: len(orders), Queued: len(orders)}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportSummary{}, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `
        INSERT INTO order_imports (tenant_id, source) VALUES ($1, $2) RETURNING id, created_at`,
		tenantID, source).Scan(&batch.ID, &batch.CreatedAt); err != nil {
		return ImportSummary{}, err
	}

	// Pass the whole bounded upload in one round trip. Each JSON object is one order, with its SKU lines.
	payload, err := json.Marshal(orders)
	if err != nil {
		return ImportSummary{}, err
	}
	_, err = tx.ExecContext(ctx, `
        INSERT INTO import_orders (tenant_id, import_id, external_number, payload)
        SELECT $1, $2, entry.payload->>'external_number', entry.payload
        FROM jsonb_array_elements($3::jsonb) AS entry(payload)`,
		tenantID, batch.ID, payload)
	if err != nil {
		return ImportSummary{}, err
	}
	return batch, tx.Commit()
}

const importCounts = `
    SELECT b.id, b.source, b.created_at, count(*),
      count(*) FILTER (WHERE r.status = 'queued'), count(*) FILTER (WHERE r.status = 'processing'),
      count(*) FILTER (WHERE r.status = 'succeeded'), count(*) FILTER (WHERE r.status = 'failed')
    FROM order_imports b JOIN import_orders r ON r.tenant_id = b.tenant_id AND r.import_id = b.id
    WHERE b.tenant_id = $1`

func (s *Store) ListImports(ctx context.Context, tenantID, beforeID int64) ([]ImportSummary, error) {
	rows, err := s.db.QueryContext(ctx, importCounts+`
        AND ($2::bigint = 0 OR b.id < $2) GROUP BY b.id ORDER BY b.id DESC LIMIT 50`, tenantID, beforeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	batches := []ImportSummary{}
	for rows.Next() {
		var item ImportSummary
		if err := rows.Scan(&item.ID, &item.Source, &item.CreatedAt, &item.Total, &item.Queued,
			&item.Processing, &item.Succeeded, &item.Failed); err != nil {
			return nil, err
		}
		batches = append(batches, item)
	}
	return batches, rows.Err()
}

func (s *Store) GetImport(ctx context.Context, tenantID, id int64) (ImportDetail, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ImportDetail{}, err
	}
	defer tx.Rollback()

	var detail ImportDetail
	err = tx.QueryRowContext(ctx, importCounts+` AND b.id = $2 GROUP BY b.id`, tenantID, id).
		Scan(&detail.ID, &detail.Source, &detail.CreatedAt, &detail.Total, &detail.Queued,
			&detail.Processing, &detail.Succeeded, &detail.Failed)
	if err != nil {
		return ImportDetail{}, queryError(err)
	}
	rows, err := tx.QueryContext(ctx, `
        SELECT external_number, status, order_id, failure FROM import_orders
        WHERE tenant_id = $1 AND import_id = $2 ORDER BY id`, tenantID, id)
	if err != nil {
		return ImportDetail{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item ImportResult
		if err := rows.Scan(&item.Number, &item.Status, &item.OrderID, &item.Failure); err != nil {
			return ImportDetail{}, err
		}
		detail.Results = append(detail.Results, item)
	}
	return detail, rows.Err()
}

func (s *Store) RetryImport(ctx context.Context, tenantID, id int64) (int64, error) {
	var exists bool
	var count int64
	err := s.db.QueryRowContext(ctx, `
        WITH retried AS (
            UPDATE import_orders SET status = 'queued', failure = NULL
            WHERE tenant_id = $1 AND import_id = $2 AND status = 'failed' RETURNING id
        )
        SELECT EXISTS (SELECT 1 FROM order_imports WHERE tenant_id = $1 AND id = $2),
            (SELECT count(*) FROM retried)`, tenantID, id).Scan(&exists, &count)
	if err == nil && !exists {
		return 0, ErrNotFound
	}
	return count, err
}

type ImportJob struct {
	ID       int64
	TenantID int64
	Attempt  int
	Source   string
	Order    ImportOrder
}

func (s *Store) ClaimImport(ctx context.Context) (ImportJob, bool, error) {
	jobs, err := s.ClaimImports(ctx, 1)
	if err != nil || len(jobs) == 0 {
		return ImportJob{}, false, err
	}
	return jobs[0], true, nil
}

func (s *Store) ClaimImports(ctx context.Context, limit int) ([]ImportJob, error) {
	// A process may exit after claiming. The lease lets another worker resume that order.
	rows, err := s.db.QueryContext(ctx, `
        WITH next AS (
            SELECT id FROM import_orders
            WHERE status = 'queued' OR (status = 'processing' AND claim_until <= now())
            ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED
        )
        UPDATE import_orders r SET status = 'processing', attempt = r.attempt + 1,
            claim_until = now() + interval '60 seconds'
        FROM next, order_imports b
        WHERE r.id = next.id AND b.tenant_id = r.tenant_id AND b.id = r.import_id
        RETURNING r.id, r.tenant_id, r.attempt, b.source, r.payload`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []ImportJob
	for rows.Next() {
		var job ImportJob
		var payload []byte
		if err := rows.Scan(&job.ID, &job.TenantID, &job.Attempt, &job.Source, &payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &job.Order); err != nil {
			return nil, fmt.Errorf("decode import job %d: %w", job.ID, err)
		}
		jobs = append(jobs, job)
	}
	slices.SortFunc(jobs, func(a, b ImportJob) int { return cmp.Compare(a.ID, b.ID) })
	return jobs, rows.Err()
}

func (s *Store) FinishImport(ctx context.Context, job ImportJob, orderID *int64, failure *string) error {
	status := "succeeded"
	if failure != nil {
		status = "failed"
	}
	// A stale worker must never replace the result of a newer claim.
	_, err := s.db.ExecContext(ctx, `
        UPDATE import_orders SET status = $3, claim_until = NULL, order_id = $4, failure = $5
        WHERE id = $1 AND attempt = $2 AND status = 'processing'`, job.ID, job.Attempt, status, orderID, failure)
	return err
}

func (s *Store) CreateImportedOrder(ctx context.Context, job ImportJob) (Order, error) {
	codes := make([]string, 0, len(job.Order.Items))
	for _, item := range job.Order.Items {
		codes = append(codes, item.Code)
	}
	skus, err := s.lookupImportSKUs(ctx, job.TenantID, codes)
	if err != nil {
		return Order{}, err
	}
	input, err := importedOrderDraft(job.Order, skus)
	if err != nil {
		return Order{}, err
	}
	order, _, err := s.createOrder(ctx, job.TenantID, importOrderKey(job), input)
	return order, err
}

type importSKU struct {
	id    int64
	stock int64
}

func (s *Store) lookupImportSKUs(ctx context.Context, tenantID int64, codes []string) (map[string]importSKU, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, code, stock FROM skus WHERE tenant_id = $1 AND code = ANY($2::text[])`, tenantID, codes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	skus := make(map[string]importSKU, len(codes))
	for rows.Next() {
		var sku importSKU
		var code string
		if err := rows.Scan(&sku.id, &code, &sku.stock); err != nil {
			return nil, err
		}
		skus[code] = sku
	}
	return skus, rows.Err()
}

func importedOrderDraft(order ImportOrder, skus map[string]importSKU) (orderDraft, error) {
	input := orderDraft{Customer: order.Customer, Items: make([]orderLineInput, 0, len(order.Items))}
	for _, item := range order.Items {
		sku, exists := skus[item.Code]
		if !exists {
			return orderDraft{}, fmt.Errorf("SKU %s: %w", item.Code, ErrNotFound)
		}
		input.Items = append(input.Items, orderLineInput{
			ItemInput: ItemInput{SKUID: sku.id, Quantity: item.Quantity}, UnitPriceCents: item.UnitPriceCents,
		})
	}

	return input, nil
}

func importOrderKey(job ImportJob) string {
	// The same external order can arrive in different files or be reclaimed after committing.
	return fmt.Sprintf("tradepilot:csv:%x", sha256.Sum256([]byte(job.Source+"\x00"+job.Order.Number)))
}
