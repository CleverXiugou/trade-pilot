package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrInvitationInvalid = errors.New("invitation is expired, invalid, or already accepted")

type Invitation struct {
	Email      string    `json:"email"`
	Name       string    `json:"name"`
	TenantName string    `json:"tenant_name"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func (s *Store) InviteEmployee(ctx context.Context, operator Actor, email, employeeName string) (Invitation, string, error) {
	token, digest := newSecret()
	invitation := Invitation{Email: NormalizeEmail(email), Name: employeeName}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Invitation{}, "", err
	}
	defer tx.Rollback()

	name, enabled, err := lockShop(ctx, tx, operator.TenantID)
	if err != nil {
		return Invitation{}, "", err
	}
	if !enabled {
		return Invitation{}, "", ErrShopDisabled
	}
	invitation.TenantName = name
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1 AND deleted_at IS NULL)`, invitation.Email).
		Scan(&exists); err != nil {
		return Invitation{}, "", err
	}
	if exists {
		return Invitation{}, "", ErrConflict
	}

	if err := tx.QueryRowContext(ctx, `
        INSERT INTO employee_invitations (tenant_id, email, token_hash, expires_at, display_name)
        VALUES ($1, $2, $3, now() + interval '24 hours', $4)
        ON CONFLICT (tenant_id, email) DO UPDATE SET
            token_hash = EXCLUDED.token_hash, expires_at = EXCLUDED.expires_at, accepted_at = NULL,
            display_name = EXCLUDED.display_name
        RETURNING expires_at`, operator.TenantID, invitation.Email, digest, employeeName).Scan(&invitation.ExpiresAt); err != nil {
		return Invitation{}, "", err
	}
	if err := recordAccountAudit(ctx, tx, operator.TenantID, operator.UserID, "employee_invited", invitation.Email); err != nil {
		return Invitation{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return Invitation{}, "", err
	}
	return invitation, token, nil
}

func (s *Store) PreviewInvitation(ctx context.Context, token string) (Invitation, error) {
	if len(token) != 64 {
		return Invitation{}, ErrInvitationInvalid
	}
	var invitation Invitation
	err := s.db.QueryRowContext(ctx, `
        SELECT i.email, i.display_name, t.name, i.expires_at FROM employee_invitations i JOIN tenants t ON t.id = i.tenant_id
        WHERE i.token_hash = $1 AND i.accepted_at IS NULL AND i.expires_at > now() AND t.enabled`,
		tokenHash(token)).Scan(&invitation.Email, &invitation.Name, &invitation.TenantName, &invitation.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Invitation{}, ErrInvitationInvalid
	}
	return invitation, err
}

func (s *Store) AcceptInvitation(ctx context.Context, token, password, fallbackName string) (Actor, error) {
	if _, err := s.PreviewInvitation(ctx, token); err != nil {
		return Actor{}, err
	}
	hash, err := passwordHash(password)
	if err != nil {
		return Actor{}, err
	}
	digest := tokenHash(token)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Actor{}, err
	}
	defer tx.Rollback()

	employee := Actor{Role: Staff}
	err = tx.QueryRowContext(ctx, `SELECT tenant_id FROM employee_invitations WHERE token_hash = $1`, digest).
		Scan(&employee.TenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return Actor{}, ErrInvitationInvalid
	}
	if err != nil {
		return Actor{}, err
	}
	name, enabled, err := lockShop(ctx, tx, employee.TenantID)
	if err != nil {
		return Actor{}, err
	}
	if !enabled {
		return Actor{}, ErrInvitationInvalid
	}
	employee.TenantName = name

	// Consume the invitation in the same transaction that creates the employee.
	var employeeName string
	err = tx.QueryRowContext(ctx, `
        UPDATE employee_invitations SET accepted_at = now()
        WHERE token_hash = $1 AND accepted_at IS NULL AND expires_at > now() RETURNING email, display_name`, digest).
		Scan(&employee.Email, &employeeName)
	if errors.Is(err, sql.ErrNoRows) {
		return Actor{}, ErrInvitationInvalid
	}
	if err != nil {
		return Actor{}, err
	}
	// Invitations issued before employee names were introduced can still be accepted.
	if employeeName == "" {
		employeeName = fallbackName
		if employeeName == "" {
			return Actor{}, ErrEmployeeName
		}
	}
	if err := tx.QueryRowContext(ctx, `
        INSERT INTO users (tenant_id, email, password_hash, role, display_name)
        VALUES ($1, $2, $3, 'staff', $4) RETURNING id`,
		employee.TenantID, employee.Email, hash, employeeName).Scan(&employee.UserID); err != nil {
		return Actor{}, queryError(err)
	}
	if err := recordAccountAudit(ctx, tx, employee.TenantID, employee.UserID, "invitation_accepted", employee.Email); err != nil {
		return Actor{}, err
	}
	return employee, tx.Commit()
}
