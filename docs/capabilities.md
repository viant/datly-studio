# Studio capabilities

Studio authors typed Datly 1.0 components backed by DQL and Go-linked types.
The browser uses the same native component and SDK contracts as authoring MCP
clients. The catalog stores editable drafts, source revisions, publication
records, resource files, folders and component skill roots.

| Capability | Boundary |
| --- | --- |
| Connectors | Named database configurations, server-held credentials, probing and activation |
| Namespaces | Ownership, visibility and dedicated MCP listener configuration |
| Component authoring | View graphs, SQL, typed parameters, predicates, relations and output columns |
| Validation | Checks an exact version/source revision before preview or publication |
| Publication | Activates an immutable generation of selected component versions |
| Reader, cube and composition | Published contracts executed by the Datly runtime |
| Resources and skills | Versioned component resources; publication makes admitted resources discoverable |
| Permissions | Component authoring ACLs and separate `viant/authz` resource policies |
| Embedding | Reusable `app/studioapi`, `app/datlycmd`, runtime host and UI entry points |

Configured Studio administrators also have connector read/use authority across
connector ownership. The decision uses the existing server-verified identity
provider and exact roles configured by `STUDIO_NAMESPACE_ADMIN_ROLE`; role fields
in operation arguments confer no authority. This extends namespace administration
to connector catalogs and preview/warmup loading, including child-view and
warmup-only connectors. Catalog filters and credential redaction remain unchanged;
execution still requires active, non-deleted connectors.

This grant does not add connector editing or ownership rights, or replace
component/namespace admission and native reader authorization. Ordinary owner and
shared-user access is unchanged. Scheduled jobs resolve authority through their
verified service credentials and the configured host provider. Changes take effect
according to that provider's existing token/fact freshness semantics; they do not
promise cancellation of accepted work or introduce a separate revocation cache.

The standard executables link MySQL, BigQuery, Oracle (`go-ora/v2`) and SQLite
(`modernc.org/sqlite`), plus PostgreSQL. Oracle and SQLite do not require CGO.
Driver registration/build checks are separate from live-database acceptance;
Oracle and BigQuery require their own reachable services and credentials for
live queries. Embedded hosts choose which drivers to link.

Independent namespace-owned skills have their own immutable revisions and native
MCP management API, separate from component-version skill roots. Authoring works
with MCP disabled; publication requires a ready namespace listener. The default
UI editor is implemented. The combined UI acceptance case creates both ownership
types and verifies native MCP listing, retrieval, resource reads and component
invocation for allowed and denied callers (66 assertions passed). The final admin
discovery catalog acceptance remains outstanding. See the
[e2e plan](../e2e/plan.md) and [results](../e2e/results.md) for tested behavior and
remaining coverage. Passing the current suite does not mean every planned
capability or database dialect has live acceptance coverage.

## Recovering published namespace readers

When loading already-published namespace content, a reader-local source,
resource snapshot or connector initialization failure excludes that reader
family from the runtime. Independent healthy readers keep their HTTP/MCP
exposure. The runtime status remains ready and includes diagnostics identifying
the unavailable component, version and preparation stage; publication state is
not rewritten as a successful new publication. Repair the source or dependency,
then reload through the existing publication/runtime workflow.

If a component skill references an unavailable tool during recovery, the
runtime omits that skill from discovery until the next successful load of its
dependencies. Other declared skills in the same resource folder remain
discoverable. Normal resource permissions continue to govern the folder's files.

New candidate publications and exact-version validation remain strict and
atomic. Cancellation, shared catalog/identity failures and namespace-wide
security changes do not become successful partial publications. Row
authorization and resource access checks still apply to every surviving reader.
Recovery prepares metadata at generation load and shares native connector pools
between readers; it does not recompile the catalog on each tool request.

## Database discovery scopes

The Forge Explorer loads only the connector list when opened. **Load
schemas** explicitly calls `studio.sdk.connectors.discover`, a custom Datly
handler returning the database product/version, current catalog/schema and
available metadata choices. **Stop waiting** dismisses a pending lookup and
ignores its late result. Discovery requests have a 30-second server deadline.

**Edit lookup lists** uses Forge `arrayFields` to add/remove projects/catalogs
and schemas/datasets. Lists are also editable in connector configuration and
persist under `options.discovery.catalogs` and `options.discovery.schemas`;
no DDL is required. Editing those lists preserves activation and probe status.
They are metadata hints, not restrictions or database-creation operations.
Use **Discover entries** to merge available metadata into the editable lists.
Some drivers expose only the current catalog; other accessible catalog names
can be entered manually. BigQuery does not expose a database server version.

The existing `studio.sdk.connectors.schemas`, `.tables` and `.table` tools
accept `input.catalog`; table and column discovery also accept `input.schema`.
The selected scope overrides discovery defaults without changing stored DSNs
or credentials. BigQuery preserves connection credentials, region and options
while selecting the requested project and dataset. SQLite attachment discovery
uses only attachment paths already configured on the connector. Source access
continues to be checked by the connector and database credentials.

Explorer uses a full-page Forge SQL workbench beside connector/schema/table discovery.
**New SQL** opens an editor tab for the selected connector. Inspecting a table
opens a separate discovery tab with its SQL and columns. Every **Run SQL** opens
a result tab that keeps the captured SQL, connector, timeout and status.
SQL is collapsed behind **Show SQL**; later runs do not replace the result tab. **Create component** uses the selected
tab's SQL and connector, then opens the component editor. When the tab strip
overflows, left/right scroll buttons appear and new or selected tabs are revealed.
The dedicated `e2e/management/explorer-tabs.yaml` covers execution snapshots, table
tabs, explicit timeouts, component creation, and tab overflow.

**Timeout (seconds)** is always visible: positive values set the execution
budget, and **0 disables the Studio deadline**. There is no product-specific
upper cap. The initial value is 60 seconds; SDK requests omitting the field also
default to 60. HTTP request cancellation and upstream deadlines still apply.
Timeouts produce a specific 504 message rather than a syntax/compilation error.
The BFF does not impose its normal write deadline on SQL/MCP execution.

Result tabs use server-side offset pagination with **Previous**, **Next**, and
**Rows per page** (25, 50, 100 or 200; initially 50). The backend fetches one extra
row to identify the last page without a count query. Previously visited pages are
retained in the result tab. Each new page executes the captured query again; use
`ORDER BY` for consistent ordering, and be aware that source changes can affect
later pages. Page size does not limit the database scan or aggregation workload. Use qualified table names for the selected project
and schema; connector discovery scope does not rewrite authored SQL.

Component view and output columns are automatically discovered from saved SQL
through `versions.inspect` with `discoverColumns: true`. Datly v1 issues its
zero-row discovery query and reads driver column types, preserving computed
expressions and aliases. The component editor does not call `connectors.table`
for result columns. Failed discovery retains known columns and offers **Retry
discovery**. Source revision checks prevent stale discoveries from replacing a
newer contract.

Management MCP embeds the native `datly-studio-authoring` skill. Authenticated
agents discover it with `skills/list`, fetch its manifest with `skills/get`, and
read its workflow, DQL grammar, and cube/dictionary references with `resources/read`.
It is independent of namespace releases. Namespace-directory compatibility tools
are named `studio.sdk.catalog.skills.list` and `.get`, preserving Datly's reserved
`skills/list` and `skills/get` bridges. Native protected resource access reuses the
configured JWT verifier; applications requiring resource scopes supply their own
linked `MCPResourceAuthorizer`.
