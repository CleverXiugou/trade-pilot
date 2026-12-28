BEGIN;

ALTER TABLE tenants ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
UPDATE tenants t SET name = CASE t.slug WHEN 'orchard' THEN '果园商家' ELSE '港湾商家' END
WHERE t.slug IN ('orchard', 'harbor') AND t.name = t.slug
  AND EXISTS (SELECT 1 FROM users u WHERE u.tenant_id = t.id AND u.email = 'admin@' || t.slug || '.example');
ALTER TABLE users ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true;
ALTER TABLE users ALTER COLUMN tenant_id DROP NOT NULL;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_scope_check;
ALTER TABLE users ADD CONSTRAINT users_role_scope_check CHECK (
    (role = 'platform_admin' AND tenant_id IS NULL) OR
    (role IN ('admin', 'staff') AND tenant_id IS NOT NULL)
);
UPDATE users SET email = lower(btrim(email)) WHERE email <> lower(btrim(email));
CREATE UNIQUE INDEX IF NOT EXISTS users_global_email_idx ON users (email);
CREATE UNIQUE INDEX IF NOT EXISTS users_platform_admin_idx ON users (role) WHERE role = 'platform_admin';

CREATE TABLE IF NOT EXISTS employee_invitations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    email text NOT NULL,
    token_hash bytea NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    accepted_at timestamptz,
    UNIQUE (tenant_id, email)
);

CREATE TABLE IF NOT EXISTS account_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint REFERENCES tenants(id),
    actor_id bigint REFERENCES users(id),
    action text NOT NULL,
    target text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS account_audit_tenant_idx ON account_audit (tenant_id, id DESC);
CREATE INDEX IF NOT EXISTS sessions_user_idx ON sessions (user_id);

COMMIT;
