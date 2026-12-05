package reader_test

//go:generate env DATLY_GENERATE_CONNECTOR_READER=1 go test -run TestGenerateConnectorReader -count=1 .

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	studiodql "github.com/viant/datly-studio/dql/studio"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/schema"
	"github.com/viant/datly/transcribe"
	"github.com/viant/datly/transcribe/column"
	_ "modernc.org/sqlite"
)

func TestGenerateConnectorReader(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = schema.ApplySQLite(ctx, db, "studio"); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../../../")
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "dql/studio/connectors/reader")
	payload, err := os.ReadFile(filepath.Join(directory, "connector.dql"))
	if err != nil {
		t.Fatal(err)
	}
	resources, err := studiodql.SourceResources(filepath.Join(root, "dql", "studio"), directory)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := transcribe.NewCompiler().Compile(ctx, &transcribe.Source{
		Scope: "github.com/viant/datly-studio/dql/studio/connectors/reader",
		Name:  "connector", Path: "connector.dql", Text: string(payload), Connector: "studio",
		Resources: resources, ColumnRefiner: column.New(column.Connections{"studio": db}),
		Types: datatest.StudioAuthorizationTypes(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	if os.Getenv("DATLY_GENERATE_CONNECTOR_READER") == "1" {
		destination = root
	} else if err := os.WriteFile(filepath.Join(destination, "go.mod"), []byte("module github.com/viant/datly-studio\n\ngo 1.25.8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (transcribe.Generator{Operation: "get"}).Generate(ctx,
		transcribe.GenerationRequest{Compiled: compiled, Destination: destination}); err != nil {
		t.Fatal(err)
	}
}
