ALTER TABLE users ADD COLUMN email VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN password_hash VARCHAR(255) NOT NULL DEFAULT '';
UPDATE users SET email = id || '@restored.invalid';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users(email);
