-- SQLite cannot DROP COLUMN email because the baseline schema declared it
-- UNIQUE inline (sqlite_autoindex_users_*). Rebuild users without email
-- and password_hash, then restore the remaining indexes.
DROP INDEX IF EXISTS idx_users_email;
CREATE TABLE users_new (
    id VARCHAR(36) PRIMARY KEY,
    username VARCHAR(100) NOT NULL UNIQUE,
    avatar VARCHAR(500),
    tenant_id INTEGER,
    is_active BOOLEAN NOT NULL DEFAULT 1,
    can_access_all_tenants BOOLEAN NOT NULL DEFAULT 0,
    preferences TEXT NOT NULL DEFAULT '{}',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    deleted_at DATETIME,
    is_system_admin BOOLEAN NOT NULL DEFAULT 0
);
INSERT INTO users_new (
    id, username, avatar, tenant_id, is_active, can_access_all_tenants,
    preferences, created_at, updated_at, deleted_at, is_system_admin
)
SELECT
    id, username, avatar, tenant_id, is_active, can_access_all_tenants,
    preferences, created_at, updated_at, deleted_at, is_system_admin
FROM users;
DROP TABLE users;
ALTER TABLE users_new RENAME TO users;
CREATE INDEX IF NOT EXISTS idx_users_username ON users(username);
CREATE INDEX IF NOT EXISTS idx_users_tenant_id ON users(tenant_id);
CREATE INDEX IF NOT EXISTS idx_users_deleted_at ON users(deleted_at);
CREATE INDEX IF NOT EXISTS idx_users_is_system_admin ON users (is_system_admin);
