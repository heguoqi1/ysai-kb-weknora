package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSQLiteDropUserEmailPasswordMigration seeds two users, applies 000056,
// checks that email and password_hash are gone while remaining columns and
// indexes survive the rebuild, then applies down and checks distinct restored
// emails plus the unique email index.
func TestSQLiteDropUserEmailPasswordMigration(t *testing.T) {
	repoRoot := sqliteRepoRoot(t)
	chdirAndRestore(t, copySQLiteMigrationsThrough(t, repoRoot, 55))
	dbPath := filepath.Join(t.TempDir(), "drop-user-email-password.db")
	require.NoError(t, RunMigrationsWithOptions("sqlite3://unused", MigrationOptions{SQLiteDBPath: dbPath}))
	db := openSQLiteDB(t, dbPath)

	_, err := db.Exec(`INSERT INTO users (id, username, email, password_hash) VALUES
		('user-a', 'alice', 'alice@example.com', 'hash-a'),
		('user-b', 'bob', 'bob@example.com', 'hash-b')`)
	require.NoError(t, err)

	upSQL, err := os.ReadFile(filepath.Join(repoRoot, "migrations", "sqlite", "000056_drop_user_email_password.up.sql"))
	require.NoError(t, err)
	_, err = db.Exec(string(upSQL))
	require.NoError(t, err)

	columns := sqliteUsersColumns(t, db)
	require.False(t, columns["email"], "users.email must be dropped")
	require.False(t, columns["password_hash"], "users.password_hash must be dropped")
	for _, name := range []string{
		"id", "username", "avatar", "tenant_id", "is_active",
		"can_access_all_tenants", "preferences", "created_at", "updated_at",
		"deleted_at", "is_system_admin",
	} {
		require.True(t, columns[name], "users.%s must survive the rebuild", name)
	}
	for _, index := range []string{
		"idx_users_username",
		"idx_users_tenant_id",
		"idx_users_deleted_at",
		"idx_users_is_system_admin",
	} {
		require.True(t, sqliteIndexExists(t, db, index), "%s must survive the rebuild", index)
	}
	require.False(t, sqliteIndexExists(t, db, "idx_users_email"), "idx_users_email must be dropped")

	var remaining int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM users WHERE id IN ('user-a', 'user-b')`).Scan(&remaining))
	require.Equal(t, 2, remaining)

	downSQL, err := os.ReadFile(filepath.Join(repoRoot, "migrations", "sqlite", "000056_drop_user_email_password.down.sql"))
	require.NoError(t, err)
	_, err = db.Exec(string(downSQL))
	require.NoError(t, err)

	columns = sqliteUsersColumns(t, db)
	require.True(t, columns["email"], "users.email must be restored")
	require.True(t, columns["password_hash"], "users.password_hash must be restored")
	require.True(t, sqliteIndexExists(t, db, "idx_users_email"), "idx_users_email must be restored")

	rows, err := db.Query(`SELECT id, email FROM users WHERE id IN ('user-a', 'user-b') ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()

	emails := map[string]string{}
	for rows.Next() {
		var id, email string
		require.NoError(t, rows.Scan(&id, &email))
		require.NotEmpty(t, email)
		emails[id] = email
	}
	require.NoError(t, rows.Err())
	require.Len(t, emails, 2)
	require.Equal(t, "user-a@restored.invalid", emails["user-a"])
	require.Equal(t, "user-b@restored.invalid", emails["user-b"])
	require.NotEqual(t, emails["user-a"], emails["user-b"])
}

func sqliteUsersColumns(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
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
	return columns
}
