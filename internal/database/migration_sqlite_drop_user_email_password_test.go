package database

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSQLiteDropUserEmailPasswordMigration applies 000056 and checks that
// users no longer has email or password_hash, while username remains.
func TestSQLiteDropUserEmailPasswordMigration(t *testing.T) {
	repoRoot := sqliteRepoRoot(t)
	chdirAndRestore(t, copySQLiteMigrationsThrough(t, repoRoot, 55))
	dbPath := filepath.Join(t.TempDir(), "drop-user-email-password.db")
	require.NoError(t, RunMigrationsWithOptions("sqlite3://unused", MigrationOptions{SQLiteDBPath: dbPath}))
	db := openSQLiteDB(t, dbPath)

	upSQL, err := os.ReadFile(filepath.Join(repoRoot, "migrations", "sqlite", "000056_drop_user_email_password.up.sql"))
	require.NoError(t, err)
	_, err = db.Exec(string(upSQL))
	require.NoError(t, err)

	rows, err := db.Query("PRAGMA table_info(users)")
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	columns := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull, primaryKey int
		var defaultValue any
		require.NoError(t, rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey))
		columns[name] = true
	}
	require.NoError(t, rows.Err())
	require.False(t, columns["email"], "users.email must be dropped")
	require.False(t, columns["password_hash"], "users.password_hash must be dropped")
	require.True(t, columns["username"], "users.username must remain")
}
