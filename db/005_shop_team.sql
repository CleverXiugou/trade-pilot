BEGIN;

ALTER TABLE tenants
    ADD COLUMN IF NOT EXISTS contact_phone text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS address text NOT NULL DEFAULT '';

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS display_name text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS deleted_at timestamptz;

ALTER TABLE employee_invitations
    ADD COLUMN IF NOT EXISTS display_name text NOT NULL DEFAULT '';

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_deleted_employee_check;
ALTER TABLE users ADD CONSTRAINT users_deleted_employee_check
    CHECK (deleted_at IS NULL OR (role = 'staff' AND NOT enabled));

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_tenant_id_email_key;
DROP INDEX IF EXISTS users_global_email_idx;
CREATE UNIQUE INDEX users_global_email_idx ON users (email) WHERE deleted_at IS NULL;

COMMIT;
