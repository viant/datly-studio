package create

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/viant/bindly/resource"
	"github.com/viant/datly-studio/internal/connectorkey"
	"github.com/viant/datly-studio/internal/datatest"
	"github.com/viant/datly-studio/internal/datatest/connectorfixture"
	"github.com/viant/datly-studio/internal/namespaceaccess"
	get "github.com/viant/datly-studio/studio/connectors/get"
	list "github.com/viant/datly-studio/studio/connectors/reader"

	"github.com/viant/datly/bootstrap"
	gateway "github.com/viant/datly/gateway/http"
	"github.com/viant/datly/gateway/openapi"
	"github.com/viant/datly/gateway/openapi/openapi3"
	"github.com/viant/datly/mcp"
	druntime "github.com/viant/datly/runtime"

	"github.com/viant/datly/runtime/registry"
	"github.com/viant/datly/spec"
	dsql "github.com/viant/datly/sql"
	"github.com/viant/datly/sql/dml"

	dtag "github.com/viant/datly/tag"
	"github.com/viant/mcp-protocol/authorization"
	"github.com/viant/mcp-protocol/schema"
)

func TestConnectorCreateSDKDatlyHTTPMCPAndOpenAPI(t *testing.T) {
	ctx := context.Background()
	db := connectorfixture.ConnectorDB(ctx, t, "STUDIO_CREATE_MCP_MYSQL_DSN")
	jwt := datatest.NewJWTFixture(t)
	holder := reflect.TypeFor[ConnectorComponent]()
	field, ok := holder.FieldByName("Contract")
	if !ok {
		t.Fatal("connector create component is missing")
	}
	metadata, present, err := dtag.ParseComponent(field.Tag)
	if err != nil || !present {
		t.Fatalf("component metadata: %v", err)
	}
	component, err := (&bootstrap.RouteSource{HolderType: holder.Name(), FieldName: field.Name,
		PackageName: "create", PackagePath: holder.PkgPath(), Tag: metadata}).Resolve(
		reflect.TypeFor[ConnectorCreateInput](), reflect.TypeFor[ConnectorCreateOutput]())
	if err != nil {
		t.Fatal(err)
	}
	resources := resource.New()
	if err = resources.Register(ConnectorDatlyResourceNamespace, ConnectorDatlyResources); err != nil {
		t.Fatal(err)
	}
	authEntry := datatest.AuthRegistration(t, db, jwt.Factory, resources)
	handlerImpl, err := (ConnectorComponent{}).DatlyHandler("NewConnectorCreate")()
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := bootstrap.BuildArtifact(bootstrap.ArtifactInput{Component: component,
		InputType: reflect.TypeFor[ConnectorCreateInput](), OutputType: reflect.TypeFor[ConnectorCreateOutput](),
		Handler: handlerImpl, HandlerOwnedOutput: true, Resources: resources, Types: datatest.StudioAuthorizationTypes(t), CodecFactory: jwt.Factory})
	if err != nil {
		t.Fatal(err)
	}
	connector := &dsql.SQLComponent{DB: db}
	if err = connector.RegisterConnector("studio", db); err != nil {
		t.Fatal(err)
	}
	registration := registry.RegisteredComponent{DataSource: dml.Source{DB: db}}
	registration.Capabilities.Connector = connector
	entry, err := artifact.Registration(registration)
	if err != nil {
		t.Fatal(err)
	}
	entries := []*registry.RegisteredComponent{authEntry, entry,
		datatest.ReaderRegistration(t, db, jwt.Factory, resources, reflect.TypeFor[get.ConnectorComponent](), reflect.TypeFor[get.ConnectorGetInput](), reflect.TypeFor[get.ConnectorGetOutput](), get.ConnectorDatlyResourceNamespace, get.ConnectorDatlyResources),
		datatest.ReaderRegistration(t, db, jwt.Factory, resources, reflect.TypeFor[list.ConnectorComponent](), reflect.TypeFor[list.Input](), reflect.TypeFor[list.Output](), list.ConnectorDatlyResourceNamespace, list.ConnectorDatlyResources)}
	runtime, err := druntime.NewRuntime(entries, druntime.WithResources(resources))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Shutdown(ctx) })
	tools, err := mcp.New(mcp.Config{Components: entries, Invoker: runtime, Resources: resources})
	if err != nil {
		t.Fatal(err)
	}
	if names := tools.Catalog().ToolNames(); !reflect.DeepEqual(names, []string{"studio.sdk.connectors.create", "studio.sdk.connectors.get", "studio.sdk.connectors.list"}) {
		t.Fatalf("MCP tools=%v", names)
	}
	handler := gateway.NewHandler(runtime, nil, "test")
	request := func(subject, body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/studio/sdk/connectors.create", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if subject != "" {
			req.Header.Set("Authorization", jwt.Bearer(t, subject))
		}
		return req
	}
	const privateDSN, privateSecret = "root:private@tcp(localhost:3306)/app", "vault://private/mysql"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request("alice", `{"name":"warehouse","driver":"mysql","dsnTemplate":"`+privateDSN+`","secretRef":"`+privateSecret+`","description":"Operations","ownerId":"alice","options":{"pool":3},"status":"active","etag":99}`))
	if response.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	if bytes.Contains(response.Body.Bytes(), []byte(privateDSN)) || bytes.Contains(response.Body.Bytes(), []byte(privateSecret)) {
		t.Fatalf("connector create response leaked connection material: %s", response.Body.String())
	}
	var wire map[string]any
	if err = json.Unmarshal(response.Body.Bytes(), &wire); err != nil || wire["name"] != "warehouse" || wire["driver"] != "mysql" || wire["ownerId"] != "alice" || wire["status"] != "draft" || wire["etag"] != float64(1) || wire["dsnConfigured"] != true || wire["secretConfigured"] != true || wire["data"] != nil {
		t.Fatalf("created connector=%v err=%v body=%s", wire, err, response.Body.String())
	}
	var owner, status, dsn, secret, options string
	var etag int
	if err = db.QueryRowContext(ctx, "SELECT owner_id,status,etag,dsn_template,secret_ref,options_json FROM connectors WHERE name=?", "warehouse").Scan(&owner, &status, &etag, &dsn, &secret, &options); err != nil || owner != "alice" || status != "draft" || etag != 1 || dsn != privateDSN || secret != privateSecret || strings.ReplaceAll(options, " ", "") != `{"pool":3}` {
		t.Fatalf("stored connector owner=%q status=%q etag=%d dsn=%q secret=%q options=%q err=%v", owner, status, etag, dsn, secret, options, err)
	}
	for _, format := range []string{"csv", "xml", "xlsx", "tabular"} {
		blocked := request("alice", `{"name":"blocked-`+format+`","driver":"mysql","dsnTemplate":"`+privateDSN+`","secretRef":"`+privateSecret+`"}`)
		blocked.URL.RawQuery = "_format=" + format
		denied := httptest.NewRecorder()
		handler.ServeHTTP(denied, blocked)
		if denied.Code != http.StatusNotAcceptable || bytes.Contains(denied.Body.Bytes(), []byte(privateDSN)) || bytes.Contains(denied.Body.Bytes(), []byte(privateSecret)) {
			t.Fatalf("custom JSON output format %s status=%d body=%s", format, denied.Code, denied.Body.String())
		}
		var count int
		if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM connectors WHERE name=?", "blocked-"+format).Scan(&count); err != nil || count != 0 {
			t.Fatalf("rejected format %s executed connector mutation: count=%d err=%v", format, count, err)
		}
	}
	for _, check := range []struct {
		subject, body string
		status        int
	}{{"alice", `{"name":"other","driver":"sqlite","ownerId":"bob"}`, 403}, {"alice", `{"name":"invalid"}`, 400}, {"alice", `{"scopeId":"","name":"empty","driver":"sqlite"}`, 400}, {"alice", `{"scopeId":"missing","name":"missing","driver":"sqlite"}`, 400}, {"alice", `{"name":"SCOPED:analytics","driver":"sqlite"}`, 400}, {"", `{"name":"anonymous","driver":"sqlite"}`, 401}} {
		denied := httptest.NewRecorder()
		handler.ServeHTTP(denied, request(check.subject, check.body))
		if denied.Code != check.status {
			t.Fatalf("subject=%q body=%s status=%d response=%s", check.subject, check.body, denied.Code, denied.Body.String())
		}
	}
	duplicate := httptest.NewRecorder()
	handler.ServeHTTP(duplicate, request("alice", `{"name":"warehouse","driver":"mysql"}`))
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d body=%s", duplicate.Code, duplicate.Body.String())
	}
	// Deleted connectors retain their names. Reusing one must be a conflict,
	// never an unhandled database uniqueness failure.
	if _, err = db.ExecContext(ctx, "UPDATE connectors SET status='deleted',deleted_at=CURRENT_TIMESTAMP WHERE name='warehouse'"); err != nil {
		t.Fatal(err)
	}
	deletedDuplicate := httptest.NewRecorder()
	handler.ServeHTTP(deletedDuplicate, request("alice", `{"name":"warehouse","driver":"mysql"}`))
	if deletedDuplicate.Code != http.StatusConflict {
		t.Fatalf("deleted duplicate status=%d body=%s", deletedDuplicate.Code, deletedDuplicate.Body.String())
	}
	document, err := (openapi.Generator{}).Generate(ctx, openapi.Request{Info: openapi3.Info{Title: "Studio SDK", Version: "1"}, Components: []*registry.RegisteredComponent{authEntry, entry}, Routes: []spec.RouteRef{{Method: "POST", Path: "/v1/studio/sdk/connectors.create"}}})
	if err != nil || document.Paths["/v1/studio/sdk/connectors.create"].Post == nil {
		t.Fatalf("OpenAPI create route: %v", err)
	}
	operation := document.Paths["/v1/studio/sdk/connectors.create"].Post
	requestSchema := operation.RequestBody.Content["application/json"].Schema
	responseSchema := operation.Responses["200"].Content["application/json"].Schema
	if requestSchema == nil || responseSchema == nil || !strings.HasPrefix(requestSchema.Ref, "#/components/schemas/") || !strings.HasPrefix(responseSchema.Ref, "#/components/schemas/") {
		t.Fatalf("OpenAPI create request=%+v response=%+v", requestSchema, responseSchema)
	}
	requestBody := document.Components.Schemas[strings.TrimPrefix(requestSchema.Ref, "#/components/schemas/")]
	responseBody := document.Components.Schemas[strings.TrimPrefix(responseSchema.Ref, "#/components/schemas/")]
	if requestBody == nil || requestBody.Properties["scopeId"] == nil || requestBody.Properties["dsnTemplate"] == nil || requestBody.Properties["secretRef"] == nil || requestBody.Properties["status"] != nil || requestBody.Properties["etag"] != nil || responseBody == nil || responseBody.Properties["dsnTemplate"] != nil || responseBody.Properties["secretRef"] != nil || responseBody.Properties["dsnConfigured"] == nil || responseBody.Properties["secretConfigured"] == nil {
		t.Fatalf("OpenAPI create request=%+v response=%+v", requestBody, responseBody)
	}
	tool, ok := tools.Registry().ToolRegistry.Get("studio.sdk.connectors.create")
	if !ok {
		t.Fatal("MCP create tool is missing")
	}
	callContext := context.WithValue(ctx, authorization.TokenKey, &authorization.Token{Token: jwt.Bearer(t, "bob")})
	result, rpcErr := tool.Handler(callContext, &schema.CallToolRequest{Method: schema.MethodToolsCall, Params: schema.CallToolRequestParams{Name: "studio.sdk.connectors.create", Arguments: map[string]any{"name": "analytics", "driver": "sqlite", "dsnTemplate": privateDSN, "secretRef": privateSecret}}})
	if rpcErr != nil || result == nil || result.IsError != nil && *result.IsError {
		t.Fatalf("MCP create result=%+v err=%v", result, rpcErr)
	}
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil || !bytes.Contains(structured, []byte(`"name":"analytics"`)) || bytes.Contains(structured, []byte(privateDSN)) || bytes.Contains(structured, []byte(privateSecret)) {
		t.Fatalf("MCP create response leaked connection material: %s err=%v", structured, err)
	}
	scope := namespaceaccess.ID("alice", "east")
	if _, err = db.ExecContext(ctx, "INSERT INTO namespaces(namespace_id,owner_id,name,title,status,created_at,updated_at) VALUES(?,'alice','east','East','active',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)", scope); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		subject, name string
		want          int
	}{{"bob", "analytics", 403}, {"alice", "independent", 200}} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, request(tc.subject, `{"scopeId":"`+scope+`","name":"`+tc.name+`","driver":"sqlite"}`))
		if res.Code != tc.want {
			t.Fatalf("%s/%s: %d %s", tc.subject, tc.name, res.Code, res.Body)
		}
	}
	localContext := context.WithValue(ctx, authorization.TokenKey, &authorization.Token{Token: jwt.Bearer(t, "alice")})
	args := map[string]any{"scopeId": scope, "name": "analytics", "driver": "sqlite"}
	local, rpcErr := tool.Handler(localContext, &schema.CallToolRequest{Method: schema.MethodToolsCall, Params: schema.CallToolRequestParams{Name: "studio.sdk.connectors.create", Arguments: args}})
	if rpcErr != nil || local == nil || (local.IsError != nil && *local.IsError) {
		t.Fatalf("local create: %+v, %v", local, rpcErr)
	}
	data, err := json.Marshal(local.StructuredContent)
	if err != nil || !bytes.Contains(data, []byte(`"scopeId":"`+scope+`"`)) || !bytes.Contains(data, []byte(`"name":"analytics"`)) {
		t.Fatalf("local response: %s, %v", data, err)
	}
	duplicate = httptest.NewRecorder()
	handler.ServeHTTP(duplicate, request("alice", `{"scopeId":"`+scope+`","name":"analytics","driver":"other"}`))
	if duplicate.Code != 409 {
		t.Fatalf("duplicate %d: %s", duplicate.Code, duplicate.Body)
	}
	key, err := connectorkey.Local(scope, "analytics")
	if err != nil {
		t.Fatal(err)
	}
	for name, owner := range map[string]string{"analytics": "bob", key: "alice"} {
		var actual, driver, status string
		var revision int
		if err = db.QueryRowContext(ctx, "SELECT owner_id,driver,status,etag FROM connectors WHERE name=?", name).Scan(&actual, &driver, &status, &revision); err != nil || actual != owner || driver != "sqlite" || status != "draft" || revision != 1 {
			t.Fatalf("binding %q: %s %s %s %d %v", name, actual, driver, status, revision, err)
		}
	}
	getTool, _ := tools.Registry().ToolRegistry.Get("studio.sdk.connectors.get")
	hidden, getErr := getTool.Handler(localContext, &schema.CallToolRequest{Method: schema.MethodToolsCall, Params: schema.CallToolRequestParams{Name: "studio.sdk.connectors.get", Arguments: map[string]any{"name": key}}})
	if getErr == nil && (hidden == nil || hidden.IsError == nil || !*hidden.IsError) {
		t.Fatalf("physical MCP get: %+v", hidden)
	}
	listTool, _ := tools.Registry().ToolRegistry.Get("studio.sdk.connectors.list")
	for _, subject := range []string{"alice", "bob"} {
		callCtx := context.WithValue(ctx, authorization.TokenKey, &authorization.Token{Token: jwt.Bearer(t, subject)})
		page, pageErr := listTool.Handler(callCtx, &schema.CallToolRequest{Method: schema.MethodToolsCall, Params: schema.CallToolRequestParams{Name: "studio.sdk.connectors.list", Arguments: map[string]any{"query": "analytics"}}})
		if pageErr != nil || page == nil || (page.IsError != nil && *page.IsError) {
			t.Fatalf("MCP list %s: %+v %v", subject, page, pageErr)
		}
		data, err := json.Marshal(page.StructuredContent)
		if err != nil || bytes.Contains(data, []byte(key)) || (subject == "bob" && !bytes.Contains(data, []byte(`"name":"analytics"`))) {
			t.Fatalf("MCP list %s: %s %v", subject, data, err)
		}
	}
}
