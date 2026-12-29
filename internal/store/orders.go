package store

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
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

type orderLineInput struct {
	ItemInput
	UnitPriceCents *int64 `json:"unit_price_cents,omitempty"`
}

type orderDraft struct {
	Customer string           `json:"customer"`
	Items    []orderLineInput `json:"items"`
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
	draft := orderDraft{Customer: input.Customer, Items: make([]orderLineInput, len(input.Items))}
	for i, item := range input.Items {
		draft.Items[i].ItemInput = item
	}
	return s.createOrder(ctx, tenantID, key, draft)
}

func compareOrderLines(a, b orderLineInput) int {
	if bySKU := cmp.Compare(a.SKUID, b.SKUID); bySKU != 0 {
		return bySKU
	}
	switch {
	case a.UnitPriceCents == nil && b.UnitPriceCents == nil:
		return 0
	case a.UnitPriceCents == nil:
		return -1
	case b.UnitPriceCents == nil:
		return 1
	default:
		return cmp.Compare(*a.UnitPriceCents, *b.UnitPriceCents)
	}
}

func normalizeOrderDraft(input *orderDraft) (map[int64]int64, error) {
	input.Customer = strings.TrimSpace(input.Customer)
	if input.Customer == "" || len(input.Items) == 0 || len(input.Items) > 50 {
		return nil, ErrInvalidOrder
	}
	// Use the same SKU lock order for creation and cancellation.
	slices.SortFunc(input.Items, compareOrderLines)
	quantities := make(map[int64]int64, len(input.Items))
	for i, item := range input.Items {
		quantities[item.SKUID] += item.Quantity
		if item.SKUID <= 0 || item.Quantity <= 0 || item.Quantity > 1000000 ||
			quantities[item.SKUID] > 1000000 ||
			(item.UnitPriceCents != nil && (*item.UnitPriceCents < 0 || *item.UnitPriceCents > 1000000000)) ||
			(i > 0 && compareOrderLines(input.Items[i-1], item) == 0) {
			return nil, ErrInvalidOrder
		}
	}
	return quantities, nil
}

func orderRequestHash(input orderDraft) ([sha256.Size]byte, error) {
	// With no price overrides, the JSON matches the earlier request hashes.
	payload, err := json.Marshal(input)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(payload), nil
}

func (s *Store) createOrder(ctx context.Context, tenantID int64, key string, input orderDraft) (Order, bool, error) {
	quantities, err := normalizeOrderDraft(&input)
	if err != nil {
		return Order{}, false, err
	}
	hash, err := orderRequestHash(input)
	if err != nil {
		return Order{}, false, err
	}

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

	for i := 0; i < len(input.Items); {
		skuID := input.Items[i].SKUID
		quantity := quantities[skuID]
		_, catalogPrice, err := changeStock(ctx, tx, tenantID, skuID, -quantity, true)
		if err != nil {
			return Order{}, false, err
		}
		byPrice := make(map[int64]int64)
		for ; i < len(input.Items) && input.Items[i].SKUID == skuID; i++ {
			item := input.Items[i]
			price := catalogPrice
			if item.UnitPriceCents != nil {
				price = *item.UnitPriceCents
			}
			byPrice[price] += item.Quantity
		}
		for _, price := range slices.Sorted(maps.Keys(byPrice)) {
			lineQuantity := byPrice[price]
			if _, err := tx.ExecContext(ctx, `
            INSERT INTO order_items (tenant_id, order_id, sku_id, quantity, unit_price_cents)
				VALUES ($1, $2, $3, $4, $5)`, tenantID, order.ID, skuID, lineQuantity, price); err != nil {
				return Order{}, false, err
			}
			order.Items = append(order.Items, OrderItem{SKUID: skuID, Quantity: lineQuantity, UnitPriceCents: price})
		}
		if err := recordMovement(ctx, tx, tenantID, skuID, &order.ID, -quantity, "order_created"); err != nil {
			return Order{}, false, err
		}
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
		WHERE tenant_id = $1 AND order_id = $2 ORDER BY sku_id, unit_price_cents`, tenantID, id)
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
		for i := 0; i < len(order.Items); {
			skuID := order.Items[i].SKUID
			quantity := int64(0)
			for ; i < len(order.Items) && order.Items[i].SKUID == skuID; i++ {
				quantity += order.Items[i].Quantity
			}
			if _, _, err := changeStock(ctx, tx, tenantID, skuID, quantity, false); err != nil {
				return Order{}, err
			}
			if err := recordMovement(ctx, tx, tenantID, skuID, &order.ID, quantity, "order_cancelled"); err != nil {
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
