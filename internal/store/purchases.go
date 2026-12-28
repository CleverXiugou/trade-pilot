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
	"time"
)

var (
	ErrInvalidPurchase        = errors.New("a valid supplier and unique SKU quantities are required")
	ErrReceiptExceedsPurchase = errors.New("received quantities exceed the remaining purchase quantities or include an unordered SKU")
)

type PurchaseInput struct {
	Supplier string      `json:"supplier" binding:"required,max=120"`
	Items    []ItemInput `json:"items" binding:"required,min=1,max=50,dive"`
}

type PurchaseItem struct {
	SKUID    int64  `json:"sku_id"`
	Code     string `json:"sku_code"`
	Quantity int64  `json:"quantity"`
	Received int64  `json:"received"`
}

type Purchase struct {
	ID        int64          `json:"id"`
	Supplier  string         `json:"supplier"`
	CreatedAt time.Time      `json:"created_at"`
	Status    string         `json:"status"`
	Quantity  int64          `json:"quantity"`
	Received  int64          `json:"received"`
	Items     []PurchaseItem `json:"items,omitempty"`
}

func (p *Purchase) setStatus() {
	switch {
	case p.Received == p.Quantity:
		p.Status = "received"
	case p.Received > 0:
		p.Status = "partial"
	default:
		p.Status = "ordered"
	}
}

func purchaseItems(items []ItemInput) ([]ItemInput, error) {
	if len(items) == 0 || len(items) > 50 {
		return nil, ErrInvalidPurchase
	}
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b ItemInput) int { return cmp.Compare(a.SKUID, b.SKUID) })
	for i, item := range items {
		if item.SKUID < 1 || item.Quantity < 1 || item.Quantity > 1000000 ||
			(i > 0 && items[i-1].SKUID == item.SKUID) {
			return nil, ErrInvalidPurchase
		}
	}
	return items, nil
}

func (s *Store) CreatePurchase(ctx context.Context, tenantID int64, input PurchaseInput) (Purchase, error) {
	items, err := purchaseItems(input.Items)
	if err != nil || strings.TrimSpace(input.Supplier) == "" {
		return Purchase{}, ErrInvalidPurchase
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Purchase{}, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO purchase_orders (tenant_id, supplier) VALUES ($1, $2) RETURNING id`,
		tenantID, strings.TrimSpace(input.Supplier)).Scan(&id)
	if err != nil {
		return Purchase{}, err
	}

	for _, item := range items {
		result, err := tx.ExecContext(ctx, `
            INSERT INTO purchase_items (tenant_id, purchase_id, sku_id, quantity)
            SELECT tenant_id, $2, id, $4 FROM skus WHERE tenant_id = $1 AND id = $3 FOR KEY SHARE`,
			tenantID, id, item.SKUID, item.Quantity)
		if err != nil {
			return Purchase{}, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return Purchase{}, ErrNotFound
		}
	}
	purchase, err := getPurchase(ctx, tx, tenantID, id)
	if err != nil {
		return Purchase{}, err
	}
	return purchase, tx.Commit()
}

func (s *Store) ListPurchases(ctx context.Context, tenantID, beforeID int64) ([]Purchase, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT p.id, p.supplier, p.created_at, SUM(i.quantity), SUM(i.received)
        FROM purchase_orders p JOIN purchase_items i ON i.tenant_id = p.tenant_id AND i.purchase_id = p.id
        WHERE p.tenant_id = $1 AND ($2::bigint = 0 OR p.id < $2)
        GROUP BY p.id ORDER BY p.id DESC LIMIT 50`, tenantID, beforeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	purchases := []Purchase{}
	for rows.Next() {
		var purchase Purchase
		if err := rows.Scan(&purchase.ID, &purchase.Supplier, &purchase.CreatedAt, &purchase.Quantity, &purchase.Received); err != nil {
			return nil, err
		}
		purchase.setStatus()
		purchases = append(purchases, purchase)
	}
	return purchases, rows.Err()
}

func (s *Store) GetPurchase(ctx context.Context, tenantID, id int64) (Purchase, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Purchase{}, err
	}
	defer tx.Rollback()
	return getPurchase(ctx, tx, tenantID, id)
}

func getPurchase(ctx context.Context, tx *sql.Tx, tenantID, id int64) (Purchase, error) {
	var item Purchase
	if err := tx.QueryRowContext(ctx, `
        SELECT id, supplier, created_at FROM purchase_orders WHERE tenant_id = $1 AND id = $2`,
		tenantID, id).Scan(&item.ID, &item.Supplier, &item.CreatedAt); err != nil {
		return Purchase{}, queryError(err)
	}
	rows, err := tx.QueryContext(ctx, `
        SELECT i.sku_id, s.code, i.quantity, i.received
        FROM purchase_items i JOIN skus s ON s.tenant_id = i.tenant_id AND s.id = i.sku_id
        WHERE i.tenant_id = $1 AND i.purchase_id = $2 ORDER BY i.sku_id`, tenantID, id)
	if err != nil {
		return Purchase{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var entry PurchaseItem
		if err := rows.Scan(&entry.SKUID, &entry.Code, &entry.Quantity, &entry.Received); err != nil {
			return Purchase{}, err
		}
		item.Items = append(item.Items, entry)
		item.Quantity += entry.Quantity
		item.Received += entry.Received
	}
	item.setStatus()
	return item, rows.Err()
}

func (s *Store) ReceivePurchase(ctx context.Context, tenantID, id int64, key string, input []ItemInput) (Purchase, error) {
	items, err := purchaseItems(input)
	if err != nil {
		return Purchase{}, err
	}
	payload, err := json.Marshal(items)
	if err != nil {
		return Purchase{}, err
	}
	hash := sha256.Sum256(payload)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Purchase{}, err
	}
	defer tx.Rollback()

	// Serialize receipts for this purchase before checking idempotency or remaining quantities.
	var purchaseID int64
	if err := tx.QueryRowContext(ctx, `
        SELECT id FROM purchase_orders WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, tenantID, id).
		Scan(&purchaseID); err != nil {
		return Purchase{}, queryError(err)
	}
	var receiptID int64
	err = tx.QueryRowContext(ctx, `
        INSERT INTO purchase_receipts (tenant_id, purchase_id, idempotency_key, request_hash)
        VALUES ($1, $2, $3, $4) ON CONFLICT (tenant_id, purchase_id, idempotency_key) DO NOTHING RETURNING id`,
		tenantID, purchaseID, key, hash[:]).Scan(&receiptID)
	if errors.Is(err, sql.ErrNoRows) {
		var original []byte
		if err := tx.QueryRowContext(ctx, `
            SELECT request_hash FROM purchase_receipts WHERE tenant_id = $1 AND purchase_id = $2 AND idempotency_key = $3`,
			tenantID, purchaseID, key).Scan(&original); err != nil {
			return Purchase{}, err
		}
		if !bytes.Equal(original, hash[:]) {
			return Purchase{}, ErrIdempotencyConflict
		}
		return getPurchase(ctx, tx, tenantID, id)
	}
	if err != nil {
		return Purchase{}, err
	}

	// Match the SKU order used by sales so purchasing and sales take SKU row locks in the same order.
	for _, item := range items {
		result, err := tx.ExecContext(ctx, `
            UPDATE purchase_items SET received = received + $4
            WHERE tenant_id = $1 AND purchase_id = $2 AND sku_id = $3 AND received + $4 <= quantity`,
			tenantID, id, item.SKUID, item.Quantity)
		if err != nil {
			return Purchase{}, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return Purchase{}, ErrReceiptExceedsPurchase
		}
		if _, _, err := changeStock(ctx, tx, tenantID, item.SKUID, item.Quantity, false); err != nil {
			return Purchase{}, err
		}
		if _, err := tx.ExecContext(ctx, `
            INSERT INTO inventory_movements (tenant_id, sku_id, delta, reason, purchase_receipt_id)
            VALUES ($1, $2, $3, 'purchase_received', $4)`, tenantID, item.SKUID, item.Quantity, receiptID); err != nil {
			return Purchase{}, err
		}
	}
	purchase, err := getPurchase(ctx, tx, tenantID, id)
	if err != nil {
		return Purchase{}, err
	}
	return purchase, tx.Commit()
}
