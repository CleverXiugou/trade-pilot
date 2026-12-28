package store

import (
	"context"
	"time"
)

type ReplenishmentItem struct {
	SKUID             int64  `json:"sku_id"`
	Code              string `json:"code"`
	Stock             int64  `json:"stock"`
	SafetyStock       int64  `json:"safety_stock"`
	ShippedQuantity   int64  `json:"shipped_quantity"`
	SuggestedQuantity int64  `json:"suggested_quantity"`
}

type Replenishment struct {
	From  time.Time           `json:"from"`
	To    time.Time           `json:"to"`
	Items []ReplenishmentItem `json:"items"`
}

func (s *Store) RecommendReplenishment(ctx context.Context, tenantID, afterID int64) (Replenishment, error) {
	end := time.Now().UTC()
	report := Replenishment{From: end.Add(-7 * 24 * time.Hour), To: end, Items: []ReplenishmentItem{}}

	// A shipped order contributes actual outbound demand. A cancelled or pending order does not.
	rows, err := s.db.QueryContext(ctx, `
        WITH shipped AS (
            SELECT i.sku_id, SUM(i.quantity)::bigint AS quantity
            FROM orders o
            JOIN order_items i ON i.tenant_id = o.tenant_id AND i.order_id = o.id
            WHERE o.tenant_id = $1 AND o.status = 'shipped' AND o.shipped_at >= $2 AND o.shipped_at < $3
              AND i.sku_id > $4
            GROUP BY i.sku_id
        )
        SELECT s.id, s.code, s.stock, s.safety_stock, COALESCE(shipped.quantity, 0),
            GREATEST(s.safety_stock, COALESCE(shipped.quantity, 0)) - s.stock
        FROM skus s LEFT JOIN shipped ON shipped.sku_id = s.id
        WHERE s.tenant_id = $1 AND s.id > $4
          AND s.stock < GREATEST(s.safety_stock, COALESCE(shipped.quantity, 0))
        ORDER BY s.id LIMIT 50`, tenantID, report.From, report.To, afterID)
	if err != nil {
		return Replenishment{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var item ReplenishmentItem
		if err := rows.Scan(&item.SKUID, &item.Code, &item.Stock, &item.SafetyStock,
			&item.ShippedQuantity, &item.SuggestedQuantity); err != nil {
			return Replenishment{}, err
		}
		report.Items = append(report.Items, item)
	}
	return report, rows.Err()
}
