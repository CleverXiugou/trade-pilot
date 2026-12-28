package store

import (
	"context"
	"errors"
)

var ErrEmployeeActive = errors.New("disable the employee before deleting")
var ErrEmployeeName = errors.New("employee name required")

type ShopProfile struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	ContactPhone string `json:"contact_phone"`
	Address      string `json:"address"`
}

func (s *Store) ShopProfile(ctx context.Context, tenantID int64) (ShopProfile, error) {
	var profile ShopProfile
	err := s.db.QueryRowContext(ctx, `
        SELECT id, name, contact_phone, address FROM tenants WHERE id = $1 AND enabled`, tenantID).
		Scan(&profile.ID, &profile.Name, &profile.ContactPhone, &profile.Address)
	return profile, queryError(err)
}

func (s *Store) UpdateShopProfile(ctx context.Context, operator Actor, profile ShopProfile) (ShopProfile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ShopProfile{}, err
	}
	defer tx.Rollback()

	err = tx.QueryRowContext(ctx, `
        UPDATE tenants SET name = $2, contact_phone = $3, address = $4 WHERE id = $1 AND enabled
        RETURNING id`, operator.TenantID, profile.Name, profile.ContactPhone, profile.Address).Scan(&profile.ID)
	if err != nil {
		return ShopProfile{}, queryError(err)
	}
	if err := recordAccountAudit(ctx, tx, operator.TenantID, operator.UserID, "shop_profile_updated", profile.Name); err != nil {
		return ShopProfile{}, err
	}
	return profile, tx.Commit()
}

func (s *Store) UpdateEmployeeName(ctx context.Context, operator Actor, id int64, name string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, enabled, err := lockShop(ctx, tx, operator.TenantID)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrShopDisabled
	}
	var email string
	err = tx.QueryRowContext(ctx, `
        UPDATE users SET display_name = $3
        WHERE tenant_id = $1 AND id = $2 AND role = 'staff' AND deleted_at IS NULL
        RETURNING email`, operator.TenantID, id, name).Scan(&email)
	if err != nil {
		return queryError(err)
	}
	if err := recordAccountAudit(ctx, tx, operator.TenantID, operator.UserID, "employee_name_updated", email); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteEmployee(ctx context.Context, operator Actor, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Serialize deletion with re-enabling the employee. Both operations lock the shop first.
	_, shopEnabled, err := lockShop(ctx, tx, operator.TenantID)
	if err != nil {
		return err
	}
	if !shopEnabled {
		return ErrShopDisabled
	}

	var email string
	var enabled bool
	err = tx.QueryRowContext(ctx, `
        SELECT email, enabled FROM users
        WHERE tenant_id = $1 AND id = $2 AND role = 'staff' AND deleted_at IS NULL FOR UPDATE`,
		operator.TenantID, id).Scan(&email, &enabled)
	if err != nil {
		return queryError(err)
	}
	if enabled {
		return ErrEmployeeActive
	}

	if _, err := tx.ExecContext(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
		return err
	}
	if err := recordAccountAudit(ctx, tx, operator.TenantID, operator.UserID, "employee_deleted", email); err != nil {
		return err
	}
	return tx.Commit()
}
