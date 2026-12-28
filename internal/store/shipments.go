package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ShipmentNotification struct {
	ID        int64     `json:"id"`
	OrderID   int64     `json:"order_id"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) PublishNextShipment(ctx context.Context, publish func(context.Context, int64) error) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRowContext(ctx, `
        SELECT id FROM shipment_outbox WHERE published_at IS NULL
        ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// If the process stops after publishing and before commit, the next publisher can send this event again.
	if err := publish(ctx, id); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE shipment_outbox SET published_at = now() WHERE id = $1`, id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) RecordShipmentNotification(ctx context.Context, eventID int64) error {
	// PostgreSQL is the source of the merchant and order identity. Redis carries only the event ID.
	var exists bool
	err := s.db.QueryRowContext(ctx, `
        WITH event AS (
            SELECT id FROM shipment_outbox WHERE id = $1
        ), inserted AS (
            INSERT INTO shipment_notifications (event_id)
            SELECT id FROM event ON CONFLICT (event_id) DO NOTHING
        )
        SELECT EXISTS (SELECT 1 FROM event)`, eventID).Scan(&exists)
	if err == nil && !exists {
		return ErrNotFound
	}
	return err
}

func (s *Store) ListShipmentNotifications(ctx context.Context, tenantID, beforeID int64) ([]ShipmentNotification, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT n.event_id, e.order_id, n.created_at
        FROM shipment_outbox e JOIN shipment_notifications n ON n.event_id = e.id
        WHERE e.tenant_id = $1 AND ($2::bigint = 0 OR e.id < $2)
        ORDER BY e.id DESC LIMIT 50`, tenantID, beforeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	notifications := make([]ShipmentNotification, 0)
	for rows.Next() {
		var item ShipmentNotification
		if err := rows.Scan(&item.ID, &item.OrderID, &item.CreatedAt); err != nil {
			return nil, err
		}
		notifications = append(notifications, item)
	}
	return notifications, rows.Err()
}
