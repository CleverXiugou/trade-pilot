package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrLastShopAdmin = errors.New("an active shop must have an active administrator")
var ErrShopDisabled = errors.New("shop is disabled")

type Account struct {
	ID         int64  `json:"id"`
	TenantID   int64  `json:"tenant_id"`
	TenantName string `json:"tenant_name"`
	Name       string `json:"name"`
	Email      string `json:"email"`
	Role       string `json:"role"`
	Enabled    bool   `json:"enabled"`
}

type Shop struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Accounts int    `json:"accounts"`
}

type AccountAudit struct {
	ID        int64     `json:"id"`
	Actor     string    `json:"actor"`
	Shop      string    `json:"shop"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Store) RegisterShop(ctx context.Context, email, password, name string) (Actor, error) {
	hash, err := passwordHash(password)
	if err != nil {
		return Actor{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Actor{}, err
	}
	defer tx.Rollback()

	owner := Actor{Email: NormalizeEmail(email), TenantName: name, Role: TenantAdmin}
	if err := tx.QueryRowContext(ctx, `INSERT INTO tenants (slug, name) VALUES ($1, $2) RETURNING id`,
		"shop-"+strings.ToLower(rand.Text()), name).Scan(&owner.TenantID); err != nil {
		return Actor{}, queryError(err)
	}
	if err := tx.QueryRowContext(ctx, `
        INSERT INTO users (tenant_id, email, password_hash, role) VALUES ($1, $2, $3, 'admin') RETURNING id`,
		owner.TenantID, owner.Email, hash).Scan(&owner.UserID); err != nil {
		return Actor{}, queryError(err)
	}
	if err := recordAccountAudit(ctx, tx, owner.TenantID, owner.UserID, "shop_registered", name); err != nil {
		return Actor{}, err
	}
	return owner, tx.Commit()
}

func (s *Store) BootstrapPlatform(ctx context.Context, email, password string) error {
	hash, err := passwordHash(password)
	if err != nil {
		return err
	}
	email = NormalizeEmail(email)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRowContext(ctx, `
        INSERT INTO users (email, password_hash, role) VALUES ($1, $2, 'platform_admin')
        ON CONFLICT DO NOTHING RETURNING id`, email, hash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		var sameAdmin bool
		if err := tx.QueryRowContext(ctx, `
            SELECT EXISTS (SELECT 1 FROM users WHERE role = 'platform_admin' AND email = $1)`, email).Scan(&sameAdmin); err != nil {
			return err
		}
		if sameAdmin {
			return nil
		}
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if err := recordAccountAudit(ctx, tx, nil, id, "platform_initialized", email); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListShops(ctx context.Context, before int64, search string) ([]Shop, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT t.id, t.name, t.enabled, (SELECT count(*) FROM users u WHERE u.tenant_id = t.id AND u.deleted_at IS NULL)
        FROM tenants t WHERE ($1::bigint = 0 OR t.id < $1)
          AND strpos(lower(t.name), lower($2)) > 0
        ORDER BY t.id DESC LIMIT 50`, before, search)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	shops := []Shop{}
	for rows.Next() {
		var shop Shop
		if err := rows.Scan(&shop.ID, &shop.Name, &shop.Enabled, &shop.Accounts); err != nil {
			return nil, err
		}
		shops = append(shops, shop)
	}
	return shops, rows.Err()
}

func (s *Store) ListAccounts(ctx context.Context, tenantID, before int64, search string) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT u.id, u.tenant_id, t.name, u.display_name, u.email, u.role, u.enabled
        FROM users u JOIN tenants t ON t.id = u.tenant_id
        WHERE ($1::bigint = 0 OR u.tenant_id = $1) AND ($2::bigint = 0 OR u.id < $2)
          AND u.deleted_at IS NULL AND (strpos(u.email, lower($3)) > 0 OR strpos(lower(u.display_name), lower($3)) > 0)
        ORDER BY u.id DESC LIMIT 50`, tenantID, before, search)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := []Account{}
	for rows.Next() {
		var account Account
		if err := rows.Scan(&account.ID, &account.TenantID, &account.TenantName, &account.Name, &account.Email, &account.Role, &account.Enabled); err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

func (s *Store) SetShopEnabled(ctx context.Context, operator Actor, id int64, enabled bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	name, current, err := lockShop(ctx, tx, id)
	if err != nil {
		return err
	}
	if current == enabled {
		return nil
	}

	action := "shop_enabled"
	if enabled {
		if err := requireOtherShopAdmin(ctx, tx, id, 0); err != nil {
			return err
		}
	} else {
		action = "shop_disabled"
		if _, err := tx.ExecContext(ctx, `
            DELETE FROM sessions s USING users u WHERE s.user_id = u.id AND u.tenant_id = $1`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tenants SET enabled = $2 WHERE id = $1`, id, enabled); err != nil {
		return err
	}
	if err := recordAccountAudit(ctx, tx, id, operator.UserID, action, name); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetAccountEnabled(ctx context.Context, operator Actor, id int64, enabled bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var tenantID int64
	if err := tx.QueryRowContext(ctx, `
        SELECT tenant_id FROM users WHERE id = $1 AND tenant_id IS NOT NULL AND deleted_at IS NULL
          AND ($2 = 'platform_admin' OR ($2 = 'admin' AND tenant_id = $3 AND role = 'staff'))`,
		id, operator.Role, operator.TenantID).Scan(&tenantID); err != nil {
		return queryError(err)
	}
	_, shopActive, err := lockShop(ctx, tx, tenantID)
	if err != nil {
		return err
	}

	var role, email string
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT role, email, enabled FROM users WHERE id = $1 AND deleted_at IS NULL`, id).
		Scan(&role, &email, &current); err != nil {
		return queryError(err)
	}
	if current == enabled {
		return nil
	}

	action := "account_enabled"
	if !enabled {
		action = "account_disabled"
		if shopActive && role == TenantAdmin {
			if err := requireOtherShopAdmin(ctx, tx, tenantID, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET enabled = $2 WHERE id = $1`, id, enabled); err != nil {
		return err
	}
	if err := recordAccountAudit(ctx, tx, tenantID, operator.UserID, action, email); err != nil {
		return err
	}
	return tx.Commit()
}

func lockShop(ctx context.Context, tx *sql.Tx, tenantID int64) (string, bool, error) {
	var name string
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT name, enabled FROM tenants WHERE id = $1 FOR UPDATE`, tenantID).
		Scan(&name, &active)
	return name, active, queryError(err)
}

func requireOtherShopAdmin(ctx context.Context, tx *sql.Tx, tenantID, exceptID int64) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `
        SELECT EXISTS (SELECT 1 FROM users WHERE tenant_id = $1 AND role = 'admin' AND enabled AND id <> $2)`,
		tenantID, exceptID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrLastShopAdmin
	}
	return nil
}

func recordAccountAudit(ctx context.Context, tx *sql.Tx, tenantID any, actorID int64, action, target string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO account_audit (tenant_id, actor_id, action, target) VALUES ($1, $2, $3, $4)`,
		tenantID, actorID, action, target)
	return err
}

func (s *Store) ListAccountAudit(ctx context.Context, tenantID, before int64) ([]AccountAudit, error) {
	rows, err := s.db.QueryContext(ctx, `
        SELECT a.id, CASE WHEN $1::bigint <> 0 AND u.role = 'platform_admin' THEN '平台管理员' ELSE COALESCE(u.email, '') END,
            COALESCE(t.name, ''), a.action, a.target, a.created_at
        FROM account_audit a LEFT JOIN users u ON u.id = a.actor_id LEFT JOIN tenants t ON t.id = a.tenant_id
        WHERE ($1::bigint = 0 OR a.tenant_id = $1) AND ($2::bigint = 0 OR a.id < $2)
        ORDER BY a.id DESC LIMIT 50`, tenantID, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []AccountAudit{}
	for rows.Next() {
		var event AccountAudit
		if err := rows.Scan(&event.ID, &event.Actor, &event.Shop, &event.Action, &event.Target, &event.CreatedAt); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}
