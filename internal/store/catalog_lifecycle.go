package store

import (
	"context"
	"database/sql"
	"errors"
)

var (
	ErrInactiveSKU  = errors.New("product code is inactive")
	ErrCatalogInUse = errors.New("product code has stock or business history")
)

type CatalogItem struct {
	SKU
	Name   string `json:"name"`
	Unused bool   `json:"unused"`
}

type CatalogPage struct {
	Items       []CatalogItem `json:"items"`
	NextAfterID int64         `json:"next_after_id,omitempty"`
}

type CatalogEdit struct {
	Name        string
	Code        string
	PriceCents  int64
	SafetyStock int64
}

// The same condition controls the visible actions and the write-time guard.
const catalogItemUnused = `
    s.stock = 0
    AND NOT EXISTS (SELECT 1 FROM inventory_movements m WHERE m.tenant_id = s.tenant_id AND m.sku_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM order_items o WHERE o.tenant_id = s.tenant_id AND o.sku_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM purchase_items p WHERE p.tenant_id = s.tenant_id AND p.sku_id = s.id)`

func (s *Store) ListCatalog(ctx context.Context, tenantID, afterID int64, search, status string) (CatalogPage, error) {
	const size = 50
	rows, err := s.db.QueryContext(ctx, `
        SELECT s.id, s.product_id, s.code, s.price_cents, s.stock, s.safety_stock, s.enabled, p.name,
        (`+catalogItemUnused+`)
        FROM skus s JOIN products p ON p.tenant_id = s.tenant_id AND p.id = s.product_id
        WHERE s.tenant_id = $1 AND s.id > $2
          AND ($3 = '' OR strpos(lower(p.name), lower($3)) > 0 OR strpos(lower(s.code), lower($3)) > 0)
          AND ($4 = '' OR s.enabled = ($4 = 'active'))
        ORDER BY s.id LIMIT $5`, tenantID, afterID, search, status, size+1)
	if err != nil {
		return CatalogPage{}, err
	}
	defer rows.Close()

	page := CatalogPage{Items: make([]CatalogItem, 0, size)}
	for rows.Next() {
		var item CatalogItem
		if err := rows.Scan(&item.ID, &item.ProductID, &item.Code, &item.PriceCents, &item.Stock,
			&item.SafetyStock, &item.Enabled, &item.Name, &item.Unused); err != nil {
			return CatalogPage{}, err
		}
		if len(page.Items) == size {
			page.NextAfterID = page.Items[size-1].ID
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

func (s *Store) EditCatalogItem(ctx context.Context, tenantID, id int64, edit CatalogEdit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	productID, code, err := lockCatalogItem(ctx, tx, tenantID, id)
	if err != nil {
		return err
	}
	if code != edit.Code {
		if err := requireUnusedCatalogItem(ctx, tx, tenantID, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE products SET name = $3 WHERE tenant_id = $1 AND id = $2`,
		tenantID, productID, edit.Name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE skus SET code = $3, price_cents = $4, safety_stock = $5 WHERE tenant_id = $1 AND id = $2`,
		tenantID, id, edit.Code, edit.PriceCents, edit.SafetyStock); err != nil {
		return queryError(err)
	}
	return tx.Commit()
}

func (s *Store) SetCatalogItemEnabled(ctx context.Context, tenantID, id int64, enabled bool) error {
	var updatedID int64
	err := s.db.QueryRowContext(ctx, `
        UPDATE skus SET enabled = $3 WHERE tenant_id = $1 AND id = $2 RETURNING id`,
		tenantID, id, enabled).Scan(&updatedID)
	return queryError(err)
}

func (s *Store) DeleteCatalogItem(ctx context.Context, tenantID, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	productID, _, err := lockCatalogItem(ctx, tx, tenantID, id)
	if err != nil {
		return err
	}
	if err := requireUnusedCatalogItem(ctx, tx, tenantID, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM skus WHERE tenant_id = $1 AND id = $2`, tenantID, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
        DELETE FROM products p WHERE p.tenant_id = $1 AND p.id = $2
          AND NOT EXISTS (SELECT 1 FROM skus s WHERE s.tenant_id = p.tenant_id AND s.product_id = p.id)`,
		tenantID, productID); err != nil {
		return err
	}
	return tx.Commit()
}

func lockCatalogItem(ctx context.Context, tx *sql.Tx, tenantID, id int64) (int64, string, error) {
	// Lock the product before the code. Adding another code also locks its parent product.
	var productID int64
	err := tx.QueryRowContext(ctx, `
        SELECT p.id FROM products p JOIN skus s ON s.tenant_id = p.tenant_id AND s.product_id = p.id
        WHERE s.tenant_id = $1 AND s.id = $2 FOR UPDATE OF p`, tenantID, id).Scan(&productID)
	if err != nil {
		return 0, "", queryError(err)
	}
	var code string
	err = tx.QueryRowContext(ctx, `
        SELECT code FROM skus WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, tenantID, id).Scan(&code)
	return productID, code, queryError(err)
}

func requireUnusedCatalogItem(ctx context.Context, tx *sql.Tx, tenantID, id int64) error {
	// This query runs after taking the row lock so prior committed movements and references are visible.
	var unused bool
	if err := tx.QueryRowContext(ctx, `
        SELECT (`+catalogItemUnused+`) FROM skus s WHERE s.tenant_id = $1 AND s.id = $2`,
		tenantID, id).Scan(&unused); err != nil {
		return queryError(err)
	}
	if !unused {
		return ErrCatalogInUse
	}
	return nil
}
