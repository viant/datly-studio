package checks_test

import (
	"context"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
)

func TestLayout30PrefixPreflight(t *testing.T) {
	ctx := context.Background()
	const mysqlFixture = "STUDIO_PREFIX_CHECK_MYSQL_DSN"
	db := connectorfixture.ConnectorDB(ctx, t, mysqlFixture)
	dialect := "sqlite"
	if os.Getenv(mysqlFixture) != "" {
		dialect = "mysql"
	}
	statement, err := os.ReadFile("scoped-connector-prefix." + dialect + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	check := func(want []string) {
		t.Helper()
		rows, err := db.QueryContext(ctx, string(statement))
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var name string
			if err = rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		if err = rows.Err(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(names)
		sort.Strings(want)
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("%s collisions %q, want %q", dialect, names, want)
		}
	}
	check(nil)
	for _, name := range []string{"analytics", "SCOPED:legacy", "scoped:old", "scóped:accent"} {
		if _, err = db.ExecContext(ctx, "INSERT INTO connectors(name, driver, owner_id, status, deleted_at, created_at, updated_at) VALUES(?, 'sqlite','owner','deleted',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", name); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"SCOPED:legacy", "scoped:old"}
	if dialect == "mysql" {
		want = append(want, "scóped:accent")
	}
	check(want)
}
