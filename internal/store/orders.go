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

const (
	Pending   = "pending"
	Shipped   = "shipped"
	Cancelled = "cancelled"
)

type ItemInput struct {
	SKUID    int64 `json:"sku_id" binding:"required,gt=0"`
	Quantity int64 `json:"quantity" binding:"required,gt=0,lte=1000000"`
}

type OrderInput struct {
	Customer string      `json:"customer" binding:"required,max=120"`
	Items    []ItemInput `json:"items" binding:"required,min=1,max=50,dive"`
}

type OrderItem struct {
	SKUID          int64 `json:"sku_id"`
	Quantity       int64 `json:"quantity"`
	UnitPriceCents int64 `json:"unit_price_cents"`
}

type Order struct {
	ID        int64       `json:"id"`
	Customer  string      `json:"customer"`
	Status    string      `json:"status"`
	CreatedAt time.Time   `json:"created_at"`
	Items     []OrderItem `json:"items,omitempty"`
}

var ErrInvalidOrder = errors.New("customer and items are required, with one entry per SKU and quantities between 1 and 1000000")

func (s *Store) CreateOrder(ctx context.Context, tenantID int64, key string, input OrderInput) (Order, bool, error) {
	input.Customer = strings.TrimSpace(input.Customer)
	if input.Customer == "" || len(input.Items) == 0 || len(input.Items) > 50 {
		return Order{}, false, ErrInvalidOrder
	}
	input.Items = slices.Clone(input.Items)
	// Use the same SKU lock order for creation and cancellation.
	slices.SortFunc(input.Items, func(a, b ItemInput) int { return cmp.Compare(a.SKUID, b.SKUID) })
	for i, item := range input.Items {
		if item.SKUID <= 0 || item.Quantity <= 0 || item.Quantity > 1000000 ||
			(i > 0 && item.SKUID == input.Items[i-1].SKUID) {
			return Order{}, false, ErrInvalidOrder
		}
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return Order{}, false, err
	}
	hash := sha256.Sum256(payload)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Order{}, false, err
	}
	defer tx.Rollback()

	order := Order{Customer: input.Customer}
	// The unique key serializes concurrent retries before they can touch inventory.
	err = tx.QueryRowContext(ctx, `
        INSERT INTO orders (tenant_id, customer, idempotency_key, request_hash) VALUES ($1, $2, $3, $4)
        ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
        RETURNING id, status, created_at`, tenantID, order.Customer, key, hash[:]).
		Scan(&order.ID, &order.Status, &order.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		var id int64
		var originalHash []byte
		if err := tx.QueryRowContext(ctx, `
            SELECT id, request_hash FROM orders WHERE tenant_id = $1 AND idempotency_key = $2`,
			tenantID, key).Scan(&id, &originalHash); err != nil {
			return Order{}, false, err
		}
		if !bytes.Equal(originalHash, hash[:]) {
			return Order{}, false, ErrIdempotencyConflict
		}
		order, err = getOrder(ctx, tx, tenantID, id, false)
		return order, false, err
	}
	if err != nil {
		return Order{}, false, err
	}

	for _, item := range input.Items {
		_, price, err := changeStock(ctx, tx, tenantID, item.SKUID, -item.Quantity, true)
		if err != nil {
			return Order{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `
            INSERT INTO order_items (tenant_id, order_id, sku_id, quantity, unit_price_cents)
            VALUES ($1, $2, $3, $4, $5)`, tenantID, order.ID, item.SKUID, item.Quantity, price); err != nil {
			return Order{}, false, err
		}
		if err := recordMovement(ctx, tx, tenantID, item.SKUID, &order.ID, -item.Quantity, "order_created"); err != nil {
			return Order{}, false, err
		}
		order.Items = append(order.Items, OrderItem{item.SKUID, item.Quantity, price})
	}
	if err := tx.Commit(); err != nil {
		return Order{}, false, err
	}
	return order, true, nil
}

func changeStock(ctx context.Context, tx *sql.Tx, tenantID, skuID, delta int64, requireEnabled bool) (stock, price int64, err error) {
	// PostgreSQL rechecks the stock condition after waiting for a concurrent update.
	err = tx.QueryRowContext(ctx, `
        UPDATE skus SET stock = stock + $3
        WHERE tenant_id = $1 AND id = $2 AND stock + $3 >= 0 AND (NOT $4 OR enabled)
        RETURNING stock, price_cents`, tenantID, skuID, delta, requireEnabled).Scan(&stock, &price)
	if !errors.Is(err, sql.ErrNoRows) {
		return stock, price, err
	}

	var enabled bool
	err = tx.QueryRowContext(ctx, `
        SELECT enabled FROM skus WHERE tenant_id = $1 AND id = $2`, tenantID, skuID).Scan(&enabled)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, 0, ErrNotFound
	case err != nil:
		return 0, 0, err
	case requireEnabled && !enabled:
		return 0, 0, ErrInactiveSKU
	default:
		return 0, 0, ErrInsufficientStock
	}
}

func recordMovement(ctx context.Context, tx *sql.Tx, tenantID, skuID int64, orderID *int64, delta int64, reason string) error {
	_, err := tx.ExecContext(ctx, `
        INSERT INTO inventory_movements (tenant_id, sku_id, order_id, delta, reason)
        VALUES ($1, $2, $3, $4, $5)`, tenantID, skuID, orderID, delta, reason)
	return err
}

func (s *Store) GetOrder(ctx context.Context, tenantID, id int64) (Order, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Order{}, err
	}
	defer tx.Rollback()
	return getOrder(ctx, tx, tenantID, id, false)
}

func getOrder(ctx context.Context, tx *sql.Tx, tenantID, id int64, lock bool) (Order, error) {
	query := `SELECT id, customer, status, created_at FROM orders WHERE tenant_id = $1 AND id = $2`
	if lock {
		query += " FOR UPDATE"
	}
	var order Order
	if err := tx.QueryRowContext(ctx, query, tenantID, id).
		Scan(&order.ID, &order.Customer, &order.Status, &order.CreatedAt); err != nil {
		return Order{}, queryError(err)
	}

	rows, err := tx.QueryContext(ctx, `
        SELECT sku_id, quantity, unit_price_cents FROM order_items
        WHERE tenant_id = $1 AND order_id = $2 ORDER BY sku_id`, tenantID, id)
	if err != nil {
		return Order{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item OrderItem
		if err := rows.Scan(&item.SKUID, &item.Quantity, &item.UnitPriceCents); err != nil {
			return Order{}, err
		}
		order.Items = append(order.Items, item)
	}
	return order, rows.Err()
}

func (s *Store) TransitionOrder(ctx context.Context, tenantID, id int64, target string) (Order, error) {
	if target != Shipped && target != Cancelled {
		return Order{}, ErrInvalidStatus
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Order{}, err
	}
	defer tx.Rollback()

	order, err := getOrder(ctx, tx, tenantID, id, true)
	if err != nil {
		return Order{}, err
	}
	if order.Status == target {
		return order, nil
	}
	if order.Status != Pending {
		return Order{}, ErrInvalidStatus
	}

	if target == Cancelled {
		for _, item := range order.Items {
			if _, _, err := changeStock(ctx, tx, tenantID, item.SKUID, item.Quantity, false); err != nil {
				return Order{}, err
			}
			if err := recordMovement(ctx, tx, tenantID, item.SKUID, &order.ID, item.Quantity, "order_cancelled"); err != nil {
				return Order{}, err
			}
		}
	}

	_, err = tx.ExecContext(ctx, `
        UPDATE orders SET status = $3, shipped_at = CASE WHEN $3 = 'shipped' THEN now() END
        WHERE tenant_id = $1 AND id = $2`, tenantID, id, target)
	if err != nil {
		return Order{}, err
	}
	if target == Shipped {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO shipment_outbox (tenant_id, order_id) VALUES ($1, $2)`, tenantID, id); err != nil {
			return Order{}, err
		}
	}
	order.Status = target
	return order, tx.Commit()
}

func (s *Store) ListOrders(ctx context.Context, tenantID, beforeID int64, status string) ([]Order, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, customer, status, created_at FROM orders
        WHERE tenant_id = $1 AND ($2::bigint = 0 OR id < $2) AND ($3 = '' OR status = $3)
        ORDER BY id DESC LIMIT 50`, tenantID, beforeID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make([]Order, 0)
	for rows.Next() {
		var order Order
		if err := rows.Scan(&order.ID, &order.Customer, &order.Status, &order.CreatedAt); err != nil {
			return nil, err
		}
		orders = append(orders, order)
	}
	return orders, rows.Err()
}
