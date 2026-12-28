package store

import (
	"context"
	"time"
)

type ShipmentReminder struct {
	OrderID        int64     `json:"order_id"`
	OrderStatus    string    `json:"order_status"`
	OrderCreatedAt time.Time `json:"order_created_at"`
	CreatedAt      time.Time `json:"created_at"`
}

func (s *Store) CreateOverdueReminders(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
        WITH overdue AS (
            SELECT o.tenant_id, o.id FROM orders o
            WHERE o.status = 'pending' AND o.created_at <= $1 AND NOT EXISTS (
                SELECT 1 FROM shipment_reminders r WHERE r.tenant_id = o.tenant_id AND r.order_id = o.id
            )
            ORDER BY o.created_at, o.id LIMIT 100 FOR UPDATE OF o SKIP LOCKED
        )
        INSERT INTO shipment_reminders (tenant_id, order_id)
        SELECT tenant_id, id FROM overdue ON CONFLICT (tenant_id, order_id) DO NOTHING`, cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) ListShipmentReminders(ctx context.Context, tenantID, beforeID int64) ([]ShipmentReminder, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT r.order_id, o.status, o.created_at, r.created_at FROM shipment_reminders r
        JOIN orders o ON o.tenant_id = r.tenant_id AND o.id = r.order_id
        WHERE r.tenant_id = $1 AND ($2::bigint = 0 OR r.order_id < $2)
        ORDER BY r.order_id DESC LIMIT 50`, tenantID, beforeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	reminders := []ShipmentReminder{}
	for rows.Next() {
		var item ShipmentReminder
		if err := rows.Scan(&item.OrderID, &item.OrderStatus, &item.OrderCreatedAt, &item.CreatedAt); err != nil {
			return nil, err
		}
		reminders = append(reminders, item)
	}
	return reminders, rows.Err()
}
