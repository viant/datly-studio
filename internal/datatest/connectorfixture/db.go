package connectorfixture

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	"github.com/viant/datly-studio/schema"
	_ "modernc.org/sqlite"
)

// ConnectorDB uses SQLite unless the test supplies an empty, disposable MySQL database.
func ConnectorDB(ctx context.Context, t testing.TB, mysqlFixture string) *sql.DB {
	t.Helper()
	dsn := os.Getenv(mysqlFixture)
	if dsn == "" {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db")+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err = schema.ApplySQLite(ctx, db, "studio"); err != nil {
			t.Fatal(err)
		}
		return db
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	statements, err := schema.MySQLStatements()
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range statements {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	return db
}
