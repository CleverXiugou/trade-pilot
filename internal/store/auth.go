package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	PlatformAdmin = "platform_admin"
	TenantAdmin   = "admin"
	Staff         = "staff"
)

type Actor struct {
	TenantID   int64  `json:"tenant_id,omitempty"`
	TenantName string `json:"tenant_name,omitempty"`
	UserID     int64  `json:"user_id"`
	Email      string `json:"email"`
	Role       string `json:"role"`
}

func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

var ErrPasswordLength = errors.New("password must contain 6 to 18 characters")

func passwordHash(password string) (string, error) {
	if length := utf8.RuneCountInString(password); length < 6 || length > 18 {
		return "", ErrPasswordLength
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func newSecret() (string, []byte) {
	var secret [32]byte
	rand.Read(secret[:])
	token := hex.EncodeToString(secret[:])
	return token, tokenHash(token)
}

func tokenHash(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

// Dummy hash makes the unsuccessful lookup path perform the same password check.
var missingAccountHash = func() []byte {
	hash, _ := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcrypt.DefaultCost)
	return hash
}()

func (s *Store) Login(ctx context.Context, email, password string) (string, Actor, error) {
	var actor Actor
	var hash string
	var active bool
	err := s.db.QueryRowContext(ctx, `
        SELECT COALESCE(u.tenant_id, 0), COALESCE(t.name, ''), u.id, u.email, u.role, u.password_hash, u.enabled
        FROM users u LEFT JOIN tenants t ON t.id = u.tenant_id
        WHERE u.email = $1 AND u.deleted_at IS NULL`, NormalizeEmail(email)).
		Scan(&actor.TenantID, &actor.TenantName, &actor.UserID, &actor.Email, &actor.Role, &hash, &active)
	if errors.Is(err, sql.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(missingAccountHash, []byte(password))
		return "", Actor{}, ErrUnauthorized
	}
	if err != nil {
		return "", Actor{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil || !active {
		return "", Actor{}, ErrUnauthorized
	}

	token, digest := newSecret()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", Actor{}, err
	}
	defer tx.Rollback()

	// Match the shop-then-user lock order used to disable accounts and revoke their sessions.
	if actor.TenantID != 0 {
		err = tx.QueryRowContext(ctx, `SELECT enabled FROM tenants WHERE id = $1 FOR SHARE`, actor.TenantID).Scan(&active)
		if err != nil {
			return "", Actor{}, err
		}
		if !active {
			return "", Actor{}, ErrUnauthorized
		}
	}
	err = tx.QueryRowContext(ctx, `
        SELECT enabled FROM users WHERE id = $1 AND password_hash = $2 AND deleted_at IS NULL FOR SHARE`, actor.UserID, hash).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !active) {
		return "", Actor{}, ErrUnauthorized
	}
	if err != nil {
		return "", Actor{}, err
	}

	if _, err := tx.ExecContext(ctx, `
        INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '24 hours')`,
		digest, actor.UserID); err != nil {
		return "", Actor{}, err
	}
	if err := tx.Commit(); err != nil {
		return "", Actor{}, err
	}
	return token, actor, nil
}

func (s *Store) Authenticate(ctx context.Context, token string) (Actor, error) {
	if len(token) != 64 {
		return Actor{}, ErrUnauthorized
	}
	var actor Actor
	err := s.db.QueryRowContext(ctx, `
        SELECT COALESCE(u.tenant_id, 0), COALESCE(t.name, ''), u.id, u.email, u.role
        FROM sessions s JOIN users u ON u.id = s.user_id LEFT JOIN tenants t ON t.id = u.tenant_id
        WHERE s.token_hash = $1 AND s.expires_at > now() AND u.enabled AND u.deleted_at IS NULL
          AND (u.tenant_id IS NULL OR t.enabled)`, tokenHash(token)).
		Scan(&actor.TenantID, &actor.TenantName, &actor.UserID, &actor.Email, &actor.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return Actor{}, ErrUnauthorized
	}
	return actor, err
}

func (s *Store) Logout(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash(token))
	return err
}

func (s *Store) SeedDemo(ctx context.Context, password string) error {
	hash, err := passwordHash(password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, shop := range []struct{ slug, name string }{{"orchard", "果园商家"}, {"harbor", "港湾商家"}} {
		slug, name := shop.slug, shop.name
		if _, err := tx.ExecContext(ctx, `
            INSERT INTO tenants (slug, name) VALUES ($1, $2) ON CONFLICT (slug) DO NOTHING`, slug, name); err != nil {
			return err
		}
		for _, role := range []string{TenantAdmin, Staff} {
			if _, err := tx.ExecContext(ctx, `
                INSERT INTO users (tenant_id, email, password_hash, role)
                SELECT id, $2, $3, $4 FROM tenants WHERE slug = $1
                ON CONFLICT (email) WHERE deleted_at IS NULL DO NOTHING`, slug, role+"@"+slug+".example", hash, role); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
