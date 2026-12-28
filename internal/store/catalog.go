package store

import (
	"context"
	"database/sql"
	"time"
)

type Product struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type SKU struct {
	ID          int64  `json:"id"`
	ProductID   int64  `json:"product_id"`
	Code        string `json:"code"`
	PriceCents  int64  `json:"price_cents"`
	Stock       int64  `json:"stock"`
	SafetyStock int64  `json:"safety_stock"`
	Enabled     bool   `json:"enabled"`
}

type Movement struct {
	ID        int64     `json:"id"`
	OrderID   *int64    `json:"order_id,omitempty"`
	ReceiptID *int64    `json:"purchase_receipt_id,omitempty"`
	Delta     int64     `json:"delta"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) CreateProduct(ctx context.Context, tenantID int64, name string) (Product, error) {
	return insertProduct(ctx, s.db, tenantID, name)
}

type catalogWriter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func insertProduct(ctx context.Context, db catalogWriter, tenantID int64, name string) (Product, error) {
	product := Product{Name: name}
	err := db.QueryRowContext(ctx, `
        INSERT INTO products (tenant_id, name) VALUES ($1, $2) RETURNING id`,
		tenantID, name).Scan(&product.ID)
	return product, err
}

func (s *Store) ListProducts(ctx context.Context, tenantID, afterID int64) ([]Product, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, name FROM products WHERE tenant_id = $1 AND id > $2 ORDER BY id LIMIT 50`, tenantID, afterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	products := make([]Product, 0)
	for rows.Next() {
		var product Product
		if err := rows.Scan(&product.ID, &product.Name); err != nil {
			return nil, err
		}
		products = append(products, product)
	}
	return products, rows.Err()
}

func (s *Store) CreateSKU(ctx context.Context, tenantID int64, sku SKU) (SKU, error) {
	sku.Stock = 0
	return insertSKU(ctx, s.db, tenantID, sku)
}

func insertSKU(ctx context.Context, db catalogWriter, tenantID int64, sku SKU) (SKU, error) {
	err := db.QueryRowContext(ctx, `
        INSERT INTO skus (tenant_id, product_id, code, price_cents, safety_stock, stock)
        SELECT tenant_id, id, $3, $4, $5, $6 FROM products WHERE tenant_id = $1 AND id = $2 FOR KEY SHARE
        RETURNING id, enabled`, tenantID, sku.ProductID, sku.Code, sku.PriceCents, sku.SafetyStock, sku.Stock).Scan(&sku.ID, &sku.Enabled)
	return sku, queryError(err)
}

// CreateCatalogItem records the product code and opening stock together, including a new product when requested.
func (s *Store) CreateCatalogItem(ctx context.Context, tenantID int64, name string, sku SKU) (SKU, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SKU{}, err
	}
	defer tx.Rollback()

	if sku.ProductID == 0 {
		product, err := insertProduct(ctx, tx, tenantID, name)
		if err != nil {
			return SKU{}, err
		}
		sku.ProductID = product.ID
	}
	sku, err = insertSKU(ctx, tx, tenantID, sku)
	if err != nil {
		return SKU{}, err
	}
	if sku.Stock > 0 {
		if err := recordMovement(ctx, tx, tenantID, sku.ID, nil, sku.Stock, "opening_stock"); err != nil {
			return SKU{}, err
		}
	}
	return sku, tx.Commit()
}

func (s *Store) UpdateSKU(ctx context.Context, tenantID, skuID, priceCents, safetyStock int64) (SKU, error) {
	sku := SKU{ID: skuID, PriceCents: priceCents, SafetyStock: safetyStock}
	err := s.db.QueryRowContext(ctx, `
        UPDATE skus SET price_cents = $3, safety_stock = $4 WHERE tenant_id = $1 AND id = $2
        RETURNING product_id, code, stock, enabled`, tenantID, skuID, priceCents, safetyStock).
		Scan(&sku.ProductID, &sku.Code, &sku.Stock, &sku.Enabled)
	return sku, queryError(err)
}

func (s *Store) ListSKUs(ctx context.Context, tenantID, afterID int64, lowOnly bool) ([]SKU, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT id, product_id, code, price_cents, stock, safety_stock, enabled FROM skus
        WHERE tenant_id = $1 AND id > $2 AND (NOT $3 OR stock < safety_stock)
        ORDER BY id LIMIT 50`, tenantID, afterID, lowOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	skus := make([]SKU, 0)
	for rows.Next() {
		var sku SKU
		if err := rows.Scan(&sku.ID, &sku.ProductID, &sku.Code, &sku.PriceCents, &sku.Stock, &sku.SafetyStock, &sku.Enabled); err != nil {
			return nil, err
		}
		skus = append(skus, sku)
	}
	return skus, rows.Err()
}

func (s *Store) AdjustStock(ctx context.Context, tenantID, skuID, delta int64, reason string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stock, _, err := changeStock(ctx, tx, tenantID, skuID, delta, false)
	if err != nil {
		return 0, err
	}
	if err := recordMovement(ctx, tx, tenantID, skuID, nil, delta, reason); err != nil {
		return 0, err
	}
	return stock, tx.Commit()
}

func (s *Store) ListMovements(ctx context.Context, tenantID, skuID, beforeID int64) ([]Movement, error) {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `
        SELECT EXISTS (SELECT 1 FROM skus WHERE tenant_id = $1 AND id = $2)`, tenantID, skuID).
		Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}

	rows, err := s.db.QueryContext(ctx, `
        SELECT id, order_id, purchase_receipt_id, delta, reason, created_at FROM inventory_movements
        WHERE tenant_id = $1 AND sku_id = $2 AND ($3::bigint = 0 OR id < $3) ORDER BY id DESC LIMIT 50`,
		tenantID, skuID, beforeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	movements := make([]Movement, 0)
	for rows.Next() {
		var movement Movement
		if err := rows.Scan(&movement.ID, &movement.OrderID, &movement.ReceiptID, &movement.Delta, &movement.Reason, &movement.CreatedAt); err != nil {
			return nil, err
		}
		movements = append(movements, movement)
	}
	return movements, rows.Err()
}
