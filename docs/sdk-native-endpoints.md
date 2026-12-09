# Native Datly SDK endpoints

Status: all 67 public SDK operations have generated native Datly HTTP/MCP
routes as of 2026-09-29. The script
`node scripts/check-native-sdk-coverage.mjs` measures OpenAPI paths (67/67);
`TestSelectedStudioStaticComponentsBootstrapTogether` boots the configured
host and checks one selected native route and one live MCP tool per path,
with no duplicate or undeclared `studio.sdk.*` tools.
That route-count gate does not prove every deployment configuration. Static,
authoring, and dynamic predicate catalogs now share the trusted
`STUDIO_PREDICATE_PACKAGES` package-path allowlist; native handlers discover
only linked `predicate.Handler` types in those packages. A deployment must
link the selected packages in its binary. Direct-browser ACL acceptance also
remains separate from route coverage. A configurable user-info facts adapter
can validate the
browser ID token and resolve account-scoped roles/features, but deployed
identity-provider and tenant configuration must be verified before it replaces
the dedicated ACL-token path.

## Shared authorization routes

Studio mounts the shared `github.com/viant/authz` policy provider and evaluator
at `POST /v1/authz/sdk/policies.get`, `/policies.context`,
`/policies.replace`, and `/authorization.check`. Their MCP tools are
`authz.sdk.policies.get`, `authz.sdk.policies.context`,
`authz.sdk.policies.replace`, and `authz.sdk.authorization.check`. The Studio
UI uses the generated canonical routes through its shared access adapter; the
authenticated BFF forwards each exact path with the verified bearer from its
session cookie.

Studio retains host namespace and JWT validation around these operations.
Legacy `/v1/studio/sdk/access.get`, `/access.context`, and `/access.replace`
are thin compatibility wrappers over the shared service. `access.list` stays
Studio-owned and namespace-aware. Policy reads require `viewAccess`; policy
management requires `manageAccess`. Runtime checks retain shared 401, 403, and
503 outcomes, with typed bounded SQL context for entity-scoped decisions.
This migration does not mount the shared create, gate, or catalog endpoints.
Policy evaluation and storage are provided by `authz`; `sdk/access` supplies
only Studio's host catalog and transport adapter.

## Contract

The Studio UI calls the Studio SDK. Each backend SDK operation is a public
Datly v1 component endpoint. The same transcribed component supplies:

- the stable SDK HTTP path and DTO-shaped request/response;
- generated OpenAPI documentation;
- an explicitly declared MCP tool;
- the same trusted identity binding, typed predicates, validation and error
  behavior regardless of whether HTTP or MCP invokes it.

One-to-one SDK operations use their actual reader or writer as that public
component. Do not add a Go custom handler that merely forwards to it. A public
custom-handler component is for genuine workflows or policy orchestration
(publication, validation, staged transactions, etc.); it may invoke internal
transcribed components. The internal `store_*` components are not public
HTTP/MCP tools.

`versions.clone` is a native workflow component that invokes the existing
version/resource writers and reused authz policy components in one managed
transaction. HTTP, MCP and the in-process SDK use the same operation. It binds
the caller's namespace and verified identity, checks the source revision, copies
explicit policies server-side and rolls back all writes if any stage fails.

## Migration history and remaining deployment gaps

The following inventory describes the migration path; it is not a current
list of missing native routes. `app/studioapi/run.go` mounts
`sdk/httptransport.Gateway` at `/v1/studio/sdk/` for its compatibility
transport. In authenticated mode, exact `acl.delete`, `acl.list`, `acl.upsert`,
`authorization_predicates.create`, `authorization_predicates.delete`, `authorization_predicates.get`,
`authorization_predicates.list`, `authorization_predicates.types`, `authorization_predicates.update`,
`connectors.activate`, `connectors.create`, `connectors.delete`, `connectors.disable`, `connectors.get`, `connectors.list`, `connectors.schemas`, `connectors.table`, `connectors.tables`, `connectors.test`, `connectors.test_sql`, `connectors.update`, `namespaces.create`,
`namespaces.delete`, `namespaces.get`, `namespaces.list`, `namespaces.update`,
`preview.execute`, `publications.get`, `publications.events.list`, `components.create`, `components.get`, `components.list`, `components.update`,
`versions.apply`, `versions.builder`, `versions.create`, `versions.get`, `versions.list`, `versions.inspect`, `versions.load_dql`, `versions.load_archive`, `versions.export_dql`, `versions.validate`, `versions.test_view`, `versions.test_relation`, `versions.test_compose`,
`versions.descriptor`, `versions.download`, `versions.warmup`, `versions.warmup_get`,
`versions.warmup_list`, and
`resources.get`, `resources.upsert_file`, `resources.delete_file`,
`resources.upsert_folder`, `resources.delete_folder`, `resources.upsert_skill`,
and `resources.delete_skill` routes forward
to their static Datly components instead.
The SQL transport now calls many transcribed components, but that does not
make those SDK HTTP routes Datly components. Most UI calls in
`ui/src/studioApi.js` now use generated native clients. The Studio SDK declares
62 `sdk.Operation*` operations (including the separately declared
`versions.download`) plus the three `access.*` operations.
The release coverage check now measures 65 generated native paths out of 65
public SDK operations. Its earlier 58/65 and seven-route inventory was a
migration snapshot, not the current state.
Native `versions.validate` uses a private edit guard, an exact source-revision
check, the shared Datly runtime compiler and an internal optimistic status
writer. Signed HTTP/direct/BFF MCP tests cover valid and invalid DQL,
delegated-editor redaction, run-only denial, stale revision and the Docker
wide reader. Native `versions.test_view`, `.test_relation`, and `.test_compose`
share the verified `can_run` guard and configured DB capability with preview.
When ACL verification is configured, these native execution paths retain the
incoming bearer credential and resolve the same server-owned OAuth provider as
the policy endpoints. `STUDIO_ACCESS_TENANT` pins the tenant for exact-version
scoped execution. Partial verifier configuration fails closed. Authorization
facts must independently match the verified Studio subject; request fields do
not supply roles, exposures or allowed entities. A configured user-info
adapter supplies roles, features, and named permissions on business entity IDs;
the endpoint must return all three fields. Entity-bounded execution requires
matching grants, and advertiser IDs do not imply publisher IDs. This wiring
does not itself enable scoped UI Preview.
They execute Datly's actual transient view, relation and derived cube-compose
paths; SQLite signed HTTP/direct/BFF MCP tests cover root rows, attached-child
evidence and composed data. The Docker wide view also passed native HTTP and
both MCP paths.

`authorization_predicates.types` invokes a selected internal global-publisher
guard with the verified JWT subject before returning the linked predicate
catalog. Local signed HTTP, direct MCP, authenticated BFF MCP, denied caller,
OpenAPI, and private-child checks pass.
Native `authorization_predicates.get` and `.list` reuse that guard and a
selected internal Datly store reader, with the same DTO projection as the
generic SDK. The list retains default/capped paging and exact query/status
filtering. Local signed HTTP/direct/BFF MCP tests cover linked and unlinked
rows, denied callers, missing names, pagination, and child-route isolation.
Native `authorization_predicates.create` uses the same publisher guard, exact
linked-type validation, and an internal Datly insert writer. It binds owner,
status, etag and timestamps server-side; signed HTTP, direct/BFF MCP, duplicate,
unlinked-type and denied-caller tests pass.
Native `authorization_predicates.update` and `.delete` finish that SDK family.
Both use the selected internal optimistic PATCH writer. Update projects the
exact SDK DTO after ETag advancement; delete soft-deletes with a 204 response.
Signed HTTP/direct/BFF MCP tests cover edits, soft-delete persistence, stale
conflicts, invalid values, denial and private writer isolation.
Native `connectors.schemas`, `.tables`, and `.table` load connection material
only after verified-principal read authorization and an independently scoped
private catalog lookup. The static host now links SQL metadata adapters.
SQLite HTTP/direct/BFF MCP checks pass, and an opt-in Docker run found all
20 hierarchy views and 60 wide-table columns over native HTTP and MCP.
Connection material is absent from the responses. Secret-reference resolution
uses the shared Scy default when a server-held reference is configured;
signed HTTP/direct/BFF MCP checks with a local secret resource confirm that
neither the resolved DSN nor secret path reaches a response. Custom
deployment-specific resolver injection remains separate from this default.
Native `connectors.test` uses an edit-scoped guard, probes draft or active
connectors with the host-linked SQL driver, and persists the result through
the internal optimistic status writer without advancing the configuration
ETag. Driver and secret errors are returned as bounded failure evidence; the
generic SDK fallback now applies the same redaction. SQLite and Docker MySQL
signed HTTP/direct/BFF MCP checks pass, including denied editors and failed
probe responses.
Native `connectors.test_sql` runs a bounded, read-only Datly query against an
active global connector. Explorer sends the selected namespace. Its owner or
manager can run SQL there, and Studio administrators and existing connector
editors retain their SQL access. Its source-free runtime materialization uses
an explicit module authority, so a deployed binary does not need `go.mod`.
SQLite and Docker MySQL signed HTTP/direct/BFF MCP tests pass, including
invalid SQL and denied/draft connector cases. Driver details and DSNs are not
returned on execution failure. Its sibling Datly `RuntimeContractsInModule`
dependency is included in the current immutable Datly pin.
Native `preview.execute` authorizes the exact report with a private `can_run`
guard, borrows the configured Studio DB capability, and invokes the shared
Datly preview engine for the requested version under row/byte/time budgets.
SQLite HTTP/direct/BFF MCP tests cover owner, delegated runner, denial,
missing version and private-child isolation. An opt-in Docker test returns
two complete 60-column rows through HTTP and MCP. Secret-reference-only
connectors are now accepted by the preview connector reader instead of
blocking unrelated reader previews.

Full-reader preview and preview-input inspection reuse native frozen contracts
stored in the existing private resource-file infrastructure. Preview artifacts
are separate from published snapshots. Identity covers the captured source,
resources, constants, linked/compiler authority, and the resolved connector
configuration actually opened. Authorization, predicate enforcement, runtime
services, and execution guards remain fresh on every request. Directory-based
or nonportable contracts retain live compilation. Ordinary preview also retains
live execution when a new artifact exceeds the existing private store limit;
explicit refresh continues to report persistence failures.

External database schema changes require explicit discovery. Set
`input.refreshSchema: true` on the existing `preview.execute` request, separately
from reader parameters:

```json
{
  "reportId": "records",
  "versionNo": 2,
  "input": {
    "refreshSchema": true,
    "input": {"limit": 10},
    "limit": 50
  }
}
```

Refresh compiles against live schema and executes that fresh contract. A verified
byte-identical artifact needs no write. Different bytes use a native database
digest predicate; competing insertion uses the existing primary key. Native
predicate and duplicate-key conflicts return through the existing conflict
category (HTTP 409); Studio does not retry or overwrite a competing result. Read, corruption, discovery, and replacement
failures remain errors rather than executing the old artifact. A concurrent
refresh may replace the stored artifact while another request compiles an
identical baseline; the latter leaves the winner untouched and executes its own
fresh contract. Neither action edits source revisions or numbered versions.
The metadata DSN, selected-view tests, and cube preview remain unchanged.
The shared Workbench binding accepts `{refreshSchema: true}` as the seventh
`previewReader` argument. Forge exposes this through **Refresh schema and run preview**
for ordinary readers.

For callers with DQL permission, `structure.availableCaches` lists host-defined
storage names from the same trusted configuration used by Builder mutations.
These are the configuration map keys of non-nil, enabled entries; policy-only
and disabled entries are excluded, while combined storage/policy entries remain
selectable. Only names are returned, never provider URIs, locations, credentials,
or copied host settings. Listing does not contact storage or establish its
reachability, configuration validity, or capacity. An omitted `availableCaches`
means an empty catalog after successful inspection; an inspection failure must
remain an error. Without DQL permission, the curated structure omits the catalog.

Bind root and child views through the existing guarded `use_cache(view, 'name')`
function mutations. Native validation still accepts appropriate component-owned
cache references even when absent from the host catalog. Binding edits do not
replace component cache declarations or warmup policies. SQL SDK embedders pass
the same deployment-owned map through `sqltransport.Transport.ReaderCaches`;
the unified host forwards it to both native authoring and the browser SDK.

Reader Builder's authored `structure.targetedWarmups` metadata describes native
targeted inline plans by target SQL namespace and merged policy. Each item
contains `view`, authored `settings`, `editable`, optional `diagnostic`, and
`contributors`. A contributor has the existing function `name`, per-name
`occurrence`, `args`, and half-open byte `sourceSpan` in the inspected DQL.
This is source metadata, not the host-resolved `effectiveWarmup` projection:
existing DQL permission is required, and shared `CaseRefs` remain unexpanded.
The same permission filters the complete inspection envelope, including the
source-bearing compiled component specification in `version.componentSpec`.
When the existing guarded outer-projection operations cannot represent every
contributor, native metadata retains the plan's settings with `editable: false`,
a diagnostic, and `contributors: []`. Preserve these fields exactly; do not
infer editability from settings or construct a partial removal recipe.
Host-reference calls and component-level `$cache_warmup(...)` declarations are
not editable plans in this collection. Embedded/resource SQL is outside the
outer-function editing contract and may therefore produce read-only metadata.

Treat contributor identities as scoped to the inspection's component, version,
and source revision. Use the existing Builder operations with
`expectedSourceRevision` and each contributor's `args` as `expectedArgs`;
the producer retains its existing argument comparison semantics. Edit the
contributor definitions without discarding unedited options or collapsing
separate case groups into expanded settings. Remove all contributors to a plan
in descending per-function occurrence order. Submit related changes as one
batch, retain shared case declarations and storage bindings, and reinspect after
saving. A stale revision or any contributor mismatch rejects the entire batch
without changing source or its revision.

These handlers currently project `linked` against Studio's default static
predicate catalog. An embedding application that adds
`host.Config.PredicatePackages` still needs that catalog injected into its
static handler runtime for extension-type parity; the route count alone does
not prove that separate deployment case.
The generic `versions.validate` and `versions.builder` paths now redact their
returned version and source-bearing diagnostic text for a delegated editor
without `can_use_dql`; native `versions.get` and `versions.list` make the same
SQL-side diagnostic redaction. This closes response leaks while those two
Reader Builder still awaits a native route.
The DQL tree has public readers with `$mcp` declarations, but they do not
provide complete SDK-operation parity, and a declared MCP directive alone
does not prove a route is mounted or authorized.
The static-host inventory test now compares every DQL MCP tool declaration
with its selected package and linked route metadata. The older
authorization-predicate and publication-event readers are explicit unselected
exceptions; their declarations are not treated as serving tools.
An eager combined-host test now boots the exact `datly.yaml` package set,
checks every generated native SDK OpenAPI path and matching MCP declaration,
executes authenticated namespace create/list on that host, and confirms an
internal child route is not public. This is local RSA-fixture evidence, not a
deployed identity-provider acceptance test.
The static host now has a dedicated loopback MCP listener. A network test
checks the full native SDK tool catalog, signed `tools/call`, denial without a
bearer, and the same call through the authenticated BFF's separate
`/v1/studio/sdk-mcp/` proxy. Its protected-resource metadata URL is a local
default and must be set to the public URL in deployment.

The existing `studio/reports/store_catalog` is a concrete reason not to
expose server-only components directly: its input includes caller-bindable
`subject` and `scoped` parameters; the SDK wrapper currently supplies
these from the verified principal. A public replacement must bind principal
scope from the authenticated context and fail closed. Merely adding `$mcp`
to this internal DQL would permit a caller to request an unscoped read.
The public `studio/reports/reader` binds its required
`Auth` component output into the typed `ReportCatalogRead` predicate,
with no caller-settable `subject` or `scoped` field. Its SQL retains only
the deleted-row condition and declared filter groups. SQLite tests cover
owner scope, ACL grants and revocation, and its inline MCP declaration
compiles to `studio.sdk.components.list`. The native POST body and page output
match the SDK's filters, default and capped limits, ordering, ignored legacy
field/order selectors, derived owner package, and authorization scope.

`components.create` is a native linked-handler workflow because creation checks
an authorized active connector, requires the verified owner's active namespace
(creating `general` when absent), and inserts a draft report with server-owned
identity scope, state, etag, and timestamps. The namespace lookup and report
insert children are selected as internal-only Datly components. The handler
projects the inserted row within the mutation transaction, avoiding a
read-after-write visibility race. Combined-host tests cover persistence,
forged owner/identity fields, inactive connectors, missing namespaces,
duplicate conflict, unauthenticated denial, direct HTTP/MCP, authenticated
BFF MCP, and private child-route isolation. OpenAPI and generated Go/browser
clients include its exact SDK path.

`components.update` is a native linked-handler workflow. A private typed
`ReportEdit` guard precedes the metadata read and optimistic config writer;
the handler rejects caller-controlled component identity, validates an active
owned namespace, and checks an active connector plus a private version head
before a default-connector change. Once any version exists, that connector
change returns 409 and must go through Reader Builder. The handler projects
the writer's result in the transaction, avoiding a post-write visibility
race. Combined-host tests cover HTTP, direct/BFF MCP, owner and edit denial,
forged identity, stale etag, invalid namespace, unversioned connector change,
versioned-connector conflict, persistence, and private child isolation.

## Migration rule

For each SDK operation:

1. Identify its current SDK DTO, authorizer, transcribed backing and
   transaction semantics. Record whether it is one-to-one or a workflow.
2. Transcribe a public component at the stable SDK path with SDK-compatible
   input/output. Bind identity from trusted header/context, not body/query.
   Keep resource and entity authorization in native inputs and typed
   predicates; never copy a complex SDK WHERE clause into authored SQL.
3. Declare the MCP tool on that component, with a stable name and description.
   Include the component in the actual Datly runtime's public exposure set;
   do not create a parallel MCP adapter calling `sdk.Transport.Invoke`.
4. Prove SDK HTTP, OpenAPI and MCP all resolve to the same component. Test
   owner/grant/denial/revocation, invalid input, paging, exact revision and
   conflict behavior on both protocol paths. Assert internal components are
   absent from public route, OpenAPI and MCP catalogs.
5. Route the existing UI SDK operation to the component and remove the
   generic gateway case only after equivalent behavior is verified. Keep
   transport compatibility during migration, but do not call the migration
   complete while any UI-used operation still runs through the dispatcher.

The first security-sensitive reader migrated is `components.list`. Its generic
SDK wrapper still invokes the transcribed `store_catalog` reader with a verified
principal and scoped predicate. The public component keeps that behavior
without exposing `subject` or `scoped` to the caller. The private
`store_catalog` remains available for server-owned operations.

`connectors.list` now uses the public connector reader and typed `ConnectorRead`
predicate over the compiled view. The public projection omits DSN and secret values. The native POST body and page
match the SDK's filters, bounds and ordering; SQL-derived configuration flags
and JSON options retain the SDK wire shape. SQLite tests cover 137-row paging,
owner/delegated scope, revocation, deleted-report grants, HTTP, OpenAPI and
MCP redaction.

An unqualified `connectors.list` returns global connector metadata to signed-in
users. With `includeScoped: true`, the catalog also returns authorized local
bindings, including bindings in active namespaces the caller owns or manages.
Visibility applies before pagination. Local rows carry `scopeId`
and `namespaceName`. The Connectors window displays the namespace name and sends
the selected row’s scope ID on reads and mutations. Global actions omit `scopeId`.
For a component default, pass `effectiveForNamespaceId` with the selected namespace's ID.
This mode takes precedence over `includeScoped`. It returns one active, usable binding
per logical name. Namespace owners and managers can use the namespace's effective
connectors in that namespace's components. A live local binding shadows global even when the local binding
is disabled or inaccessible. Search and pagination apply to the eligible bindings.
The New component form uses this mode when the operator selects a namespace.

New connector defaults to Global. Its scope picker uses `canCreateConnector` from
`namespaces.list`, which requires an active namespace and the same management
authority checked by the connector writer. A namespace can define its own connector for explicit reader and warmup references.
Component creation also accepts an active, authorized local-only connector as its default. Create and Get return its logical name. Ordinary preview keeps using that local binding if a global connector of the same name is added later. Namespace settings use the separate
`canManage` field.

`connectors.get` has its own native reader at the SDK POST path. It returns
one direct connector DTO or 404, derives only `dsnConfigured` and
`secretConfigured` from server-held material, and uses the same typed ACL
predicate. Tests cover owner and delegated access, missing/denied/revoked
identities, HTTP/MCP/OpenAPI wire parity, and secret redaction.

`connectors.create` is a native Datly mutation writer with the SDK's flat
request body. Its input initializer binds owner to the verified JWT and sets
draft status, options default, etag and timestamps server-side. The public
response uses a typed wire projection with `dsnConfigured` and
`secretConfigured` flags, never returning DSN or secret-reference material.
SQLite tests cover persistence, forged-owner and invalid-input denial,
duplicate conflict, HTTP/MCP redaction and exact OpenAPI input/output shapes.

`connectors.disable` is a native linked-handler workflow. A private typed
`ConnectorAccess` predicate checks the verified subject's edit scope before
the public metadata reader and internal optimistic status writer run. Its
response preserves configuration flags and test metadata, never DSN or secret
references. Combined-host tests cover owner and delegated view+edit success, non-owner denial, stale
etag conflict, persisted status/etag with unchanged server-held secrets,
direct HTTP/MCP, authenticated BFF MCP, and private child-route isolation.
The browser uses the generated client at the exact SDK path.
`connectors.activate` uses that same guard, redacted DTO, and internal status
writer, with a server-owned `activate` operation. It requires a persisted
passing connectivity test both before the write and in the writer lifecycle;
untested connectors return 400. Combined-host tests cover owner activation,
non-owner denial, stale 409, direct and BFF MCP, persisted active status,
unchanged server-held secrets, and exact OpenAPI/client routing.
`connectors.delete` is a native linked-handler soft-delete workflow. It checks
the verified editor with the private typed guard, counts references through
an internal reader, then invokes the internal optimistic status writer.
Referenced connectors return 409; a stale write preserves the generic SDK's
404 behavior. HTTP returns 204 with no body, reflected in OpenAPI and the
generated void browser call. Combined-host tests cover direct/BFF MCP,
unauthorized denial, persisted archival, and private child-route isolation.

`connectors.update` is a native linked-handler workflow. Its private typed
edit guard precedes an internal catalog read that supplies the full current
configuration; the handler merges the nested SDK patch and invokes the
internal optimistic config writer. Rotating driver, DSN, secret reference, or
options resets status to draft and clears probe evidence, while a
description-only edit preserves them. The direct response includes only
configuration flags and metadata, never connection material. HTTP, direct
and BFF MCP tests cover both update classes, non-editor denial, stale etag,
persistence, redaction, and private child-route isolation.

`namespaces.list` now uses the generated Datly reader with a typed
`NamespaceRead` predicate. Its embedded SQL contains no caller-controlled
owner or ACL scope. The SDK-shaped POST response applies the same search,
status, page bounds and default ordering; SQLite tests cover owner/delegated
access, deleted-report grants, revocation, HTTP, OpenAPI and MCP.

`namespaces.get` uses a dedicated direct-response reader at the SDK POST path.
It returns a single authorized namespace or 404, with the same typed scope.
HTTP, MCP, OpenAPI, missing/denied identity and revocation tests cover it.

`namespaces.create` is the first native SDK mutation writer. Its generated
Datly writer accepts the flat SDK body, then `Init` binds owner to the verified
JWT and overrides caller-supplied status, etag, and timestamps. HTTP and MCP
share that contract; tests cover first namespace creation, forged owner,
invalid name, duplicate conflict, persistence, and the direct OpenAPI response.
Datly now maps structured SQLX duplicate-key errors to HTTP 409 without
publishing database details. A typed custom-JSON wire declaration keeps the
writer's flattened SDK response and generated OpenAPI in agreement.

`namespaces.update` is a native linked-handler workflow for nested SDK patch
input. It reads only the verified owner's namespace through a private Datly
reader, applies title/description/status validation, and invokes an internal
optimistic-etag writer. The handler projects the updated row without a
read-after-write transaction visibility race. Combined-host tests cover HTTP,
direct and authenticated BFF MCP, stale-etag 409, non-owner/missing 403,
invalid title 400, and private child-route isolation. Its exact BFF path and
generated Go/browser clients are selected.

`namespaces.delete` is a native linked-handler soft-delete workflow. It checks
the verified owner and exact etag, invokes a private usage-count reader before
the internal writer, and archives only an unreferenced namespace. HTTP returns
204 with no body; the generated OpenAPI response is corrected to 204 and the
browser adapter retains the SDK's void return. Combined-host tests cover
referenced and stale 409s, non-owner 403, persisted archival, direct HTTP,
direct and authenticated BFF MCP, and private child-route isolation. Public
error messages use explicit safe payloads rather than JSON null.

The generic SDK redacts authored/generated DQL for subjects without
`canUseDql` on both `versions.get` and `versions.list`. The older static version
reader carries full source, so its typed `ReportVersionRead` predicate requires
`can_use_dql`. Routing that source reader to an SDK path would widen access.
Its existing list and direct-version tests cover viewer denial and revocation
of `can_use_dql`.

`versions.create` is a native linked-handler workflow. A private typed report
edit guard, capability reader, version-head reader and insert writer preserve
actor binding, draft numbering, authoring-mode validation, spec hashing,
source revision 1 and initial compile state. It projects the inserted row
within the mutation transaction, and redacts authored/generated DQL from a
delegated editor without `can_use_dql` while keeping stored source intact.
Combined-host tests cover HTTP, direct/BFF MCP, forged actor, invalid mode,
delegated edit/redaction, persisted versions, and private child isolation.

`versions.load_dql` is a native linked-handler import workflow. It authorizes
editing before parsing bounded UTF-8 DQL, then joins the imported version,
`main.dql` resource and report draft-pointer writers under one managed
transaction. The generic and native paths share bundle spec-hash and resource
namespace derivation. A forced draft-pointer failure proves that version,
resource and pointer changes all roll back. HTTP, direct/BFF MCP, malformed
DQL, non-editor denial, monotonic version numbers, persistence and private
child isolation pass combined-host tests. Both native and generic SDK responses
now redact authored/generated DQL for delegated editors without `can_use_dql`;
the source remains stored. The generated browser client uses the exact path.

`versions.load_archive` uses the same authorized managed transaction after
the bounded ZIP/TAR/TAR.GZ parser has rejected unsafe paths, links, oversize
content, and ambiguous root selection. An explicit `entryDql` selects one
root while all archive files remain version resources. Combined-host HTTP,
direct/BFF MCP, delegated-editor redaction, three-file persistence, version
numbering and draft-pointer tests pass. The browser's generated client retains
its base64 archive request and selected entry fields.

`versions.inspect` is a native linked-handler workflow over the exact
authorized version, active connector catalog and Datly Reader Builder. The
generic and native paths share an inspection projector.
`discoverColumns: false` skips column discovery. To request a graph without
execution-metadata compilation, also pass `includePreviewInput: false` and
`includeEffectiveWarmup: false`. Omitted selectors preserve existing behavior:
each authorized metadata projection is requested. Fetch preview metadata with
`includePreviewInput: true, includeEffectiveWarmup: false`, or warmup metadata
with the inverse selection, against the same exact component version.

Unrequested fields are omitted without unavailable diagnostics. Requested
metadata retains its existing authorization, redaction, source-revision checks,
and unavailable diagnostics. A resolved empty warmup list or empty public input
schema is successful metadata, not an initialization failure. When both
projections are requested, the native path shares a source snapshot, compiled
contract, artifact, and connector lifetime; a warmup initialization failure does
not discard valid preview input metadata. Compilation may access connectors,
and warmup inspection may initialize cache services, but neither executes a
business reader or prepares warmup entries. Host policies reflect current host
configuration, not a historical snapshot.

Skipping column discovery is suitable only when the dynamic shape is already
complete: a reader using `*` may show fewer columns before discovery. Published
dynamic readers use their registered runtime types for requests;
the current generation reload still performs source-column discovery during
compilation and must be removed once the dynamic contract is self-contained.

A view grant without
`can_use_dql` now receives a metadata-only structure (status and view names)
and diagnostic codes without source-bearing messages; previously the
Reader Builder structure leaked SQL through component and view fields despite
an empty top-level DQL. Owner HTTP/direct MCP, delegated HTTP/MCP redaction,
authenticated BFF MCP, OpenAPI, and private source-reader isolation are
covered by tests. The generated browser client uses the exact SDK route.

`versions.apply` is a native linked-handler edit workflow. The private typed
report edit guard precedes full version/catalog and capability reads. The
handler validates `set_spec`, `set_dql` and `set_sql` commands, compares the
exact source revision, and invokes the internal optimistic version writer.
The response projects the writer's advanced revision without a post-write
read; delegated editors without `can_use_dql` receive no authored/generated
DQL. The generic SDK edit response now applies the same redaction. HTTP,
direct/BFF MCP, denial, invalid kind, stale revision, all three edit kinds,
persistence and private-child isolation are tested.

The new `studio/report_versions/get` component uses metadata-level view scope
and conditionally redacts DQL in its embedded SQL. Owner, delegated viewer,
delegated DQL author, denial, missing version, HTTP, MCP, OpenAPI, and grant
revocation have focused SQLite coverage. The authenticated BFF forwards the
exact native route, and generated Go and browser clients include it;
development mode retains the generic SDK fallback. The browser SDK exposes
`getVersion` through the generated client, though no current workspace calls
it. Broader deployed identity-provider acceptance remains separate.

`versions.list` now has a separate native metadata reader with the SDK's nested
filters and bounded page response. It scopes through `ReportVersionMetadataRead`
and redacts authored/generated DQL in the SQL projection unless the verified
subject has `canUseDql`. Focused SQLite tests exercise owner, delegated view
and DQL grants, denial, revocation, filtering, HTTP, generated OpenAPI, and MCP
invocation. The authenticated BFF forwards its exact route, and generated Go
and browser clients include it. Development mode retains the generic fallback.

`versions.export_dql` is now a native direct-response reader. Its typed
`ReportVersionRead` predicate requires the verified subject's DQL capability;
no source field can be supplied by the caller. The SQL projection preserves
the SDK precedence of generated DQL, authored DQL, then authored SQL, and
reports `complete: false` when all are empty. SQLite tests cover precedence,
viewer denial, missing version, grant revocation, HTTP, MCP, and OpenAPI. The
authenticated BFF and generated Go/browser clients include the exact route.

`versions.descriptor` is a separate native reader with the SDK's direct
component/types/resources JSON envelope. It uses the typed version metadata
view predicate, preserving delegated view access without granting DQL export.
Focused SQLite tests cover authorized viewer output, denied/missing identity,
grant revocation, HTTP, MCP, and OpenAPI. The authenticated BFF and generated
clients include its exact route.

`versions.download`, which the UI uses for component transfer, is now a
native Datly linked-handler workflow. It invokes the source-bearing version
reader under typed `ReportVersionRead` before reading resource files. The
resource child component is selected as `internal=true`, with no public HTTP,
OpenAPI, or MCP exposure. Both the native handler and generic SDK fallback use
one archive assembler for path validation, SQL delegation and deterministic
ZIP contents. A private aggregate preflight rejects more than 2,000 resource
files or 32 MiB of stored resource content before the content reader runs;
the reader has a 2,001-row safety cap, and assembly also enforces a 4 MiB DQL
source limit and 16 MiB ZIP limit. Focused SQLite tests exercise an importable archive, view-only
denial, missing/revoked DQL grants, unauthenticated denial, HTTP, MCP, and
OpenAPI. Generated clients and the authenticated BFF use the exact route.

`resources.get`, used by the authoring UI, is a native linked-handler workflow.
It first invokes the metadata-scoped `versions.get` reader and only then invokes
three internal-only snapshot readers for files, folders, and skills. The native
and generic SDK paths share row-to-DTO projection code; the public DTO carries
the same capability-redacted version. SQLite tests cover 137 ordered files,
folder/skill ordering, view-only access, denial, revocation, HTTP, MCP,
OpenAPI, and internal-route isolation. Its exact BFF route and generated
browser/Go clients are selected.

The six resource mutations use one native endpoint invocation and the existing
generic Datly version, file, folder, skill, and namespace writer components.
Those child readers and writers share the endpoint's transaction; the writer
buffer flushes inside that transaction before a later reader runs. The linked
store routes are internal and have no MCP tools. The combined-host test covers
file, folder, and skill upsert/delete through HTTP, direct MCP, and authenticated
BFF MCP, plus revision advancement and rollback after an invalid file mutation.
OpenAPI and generated Go/browser clients expose the
same six public DTO contracts.

`versions.builder` is a native linked-handler workflow using the existing
Reader Builder service and generic version/report PATCH writers. It verifies
the edit guard, applies the expected source revision, and keeps both writes in
the endpoint transaction. The combined host checks inspect, package mutation,
version/report revision changes, stale conflict metadata, direct MCP, and
authenticated BFF MCP. Its OpenAPI and generated clients use the same command
DTO as the former generic SDK route.

`versions.warmup` is a native linked-handler workflow. It verifies the current
publisher and exact version through private Datly components, performs
server-owned active-key deduplication and durable accepted-run insertion, then
starts the bounded Datly-backed executor after the transaction commits. Its
HTTP, direct MCP, authenticated BFF MCP, denied-caller, deduplication, and
accepted-to-terminal tests run on the combined static host, including a
cache-enabled run that reaches `completed` with its planned cases. The browser uses
the generated client and exact BFF mount.

`versions.warmup_get` is a native direct-response reader for durable warmup
evidence. Its typed `WarmupRead` predicate requires the current owner or a
publish grant. The response projects audit fields, duration, target, and
diagnostics into the SDK DTO; tests cover owner/delegated publisher access,
view-only denial, missing run/report, revocation, HTTP/MCP/OpenAPI parity,
and direct JSON without an internal row wrapper.

`versions.warmup_list` is a native linked-handler workflow, not a read-only
substitute. A private typed `ReportPublish` guard authorizes the requested
report before the handler invokes internal expired-run reader and CAS writer
components globally, preserving the generic SDK's 5-minute recovery and
100-row batching. It then reads the requested page through an internal reader;
the generic and native paths share SDK row projection. Tests cover 106 expired
runs across batches, viewer denial before any recovery, owner/publisher scope,
recent-run preservation, paging, invalid input, revocation, HTTP/MCP/OpenAPI,
and internal-route isolation.

The global publish predicate used by authorization-predicate and runtime
control readers now matches the SDK's live-report rule: current report owners
and subjects with a publish grant on a non-deleted report qualify. A stale
grant on a deleted report does not. SQLite tests cover all three cases.
`authorization_predicates.get/list` still need a native output contract for
`linked`, which the SDK derives from its configured predicate package catalog,
and for the decoded SQL alias/columns metadata. Exposing the older reader's
raw `sql_scope_json` field would not match the SDK DTO; do not route it to
those SDK paths without that server-owned projection.

`components.get` has a dedicated native reader at the SDK POST path. It requires
body `id`, binds the same trusted auth context and typed catalog predicate,
returns the report DTO directly, derives `ownerPackage` server-side, and
returns 404 for missing or inaccessible reports. SQLite contract tests cover
HTTP, OpenAPI, MCP, owner, delegated viewer, denial and revocation.

`publications.get` uses one direct-response Datly reader at the SDK POST path.
Its output matches the SDK publication DTO; required body `reportId` is scoped
through the typed `PublicationRead` predicate. Owner and delegated viewer
access, denial, revocation, missing rows, HTTP, MCP and OpenAPI are covered by
a preseeded SQLite contract test. The authenticated BFF proxies the exact
route, and browser `getPublication` uses the generated OpenAPI client.

`publications.events.list` now has a native Datly reader at the SDK POST path.
The nested SDK `input` object is a linked, typed body value; `Init` applies the
same validation and page bounds before its SQL executes. The output is an SDK
page with stable newest-first ordering. Its typed predicate requires the
report's current owner, so neither a delegated publisher nor a former owner
can read the trail. SQLite tests cover transfer, defaults, filters, paging,
invalid input, HTTP, MCP and OpenAPI. The BFF forwards the exact authenticated
route, and the browser uses the generated OpenAPI client. The older
control-plane event reader remains out of the static host package list.

The `acl.list` reader is implemented. Its generated
Datly component now uses `POST /v1/studio/sdk/acl.list`, includes the ACL
`etag`, and declares `studio.sdk.acl.list` as an MCP tool. A focused SQLite
contract test exercises the Datly HTTP route, generated OpenAPI path, MCP
invocation, owner/editor visibility, denied subjects, and ownership changes.
In authenticated mode, the BFF now proxies this exact SDK path to the static
Datly host with the bearer stored in its HttpOnly session. Development mode
continues to use the generic SDK gateway and keeps ACL management disabled.
The generated input tags `reportId`, so the native MCP argument and HTTP JSON
body use the same name. The product owner chose owner-only ACL listing. The
SDK list path checks report ownership, and the native `ACLRead` predicate
authorizes through the generated grant reader before returning rows. Owner,
delegated editor, and viewer cases are covered on both paths. The browser's
`listACL` call now uses the generated client from this native OpenAPI document.

`acl.delete` is a native linked-handler workflow. It invokes the owner-only
`ACLRead` reader for the exact grant and expected etag, then the internal
optimistic ACL writer. HTTP and OpenAPI use 204 with no body; stale requests
return safe `expectedEtag`/`currentEtag` metadata. Combined-host tests cover
owner HTTP, direct/BFF MCP, non-owner denial, stale and missing entries,
persistence, and private writer isolation. This test exposed a Datly standalone
gap: reader predicates requiring a connector capability did not receive one
on the combined host. The sibling Datly host now binds that capability for
reader components, with a regression test.

The ACL writer's canonical DQL now explicitly casts its pointer-valued key
and capability fields, so the current transcriber regenerates the internal
writer package without a hand-maintained router tag.

`acl.upsert` is a native linked-handler workflow using that same private
PATCH writer's insert-or-update semantics. The handler validates the user
subject and capability implications, invokes owner-scoped `acl.list` for the
exact grant, checks its etag for updates, and returns a direct SDK ACL DTO.
HTTP, direct/BFF MCP, non-owner denial, invalid capabilities, create/update,
stale conflict metadata and persistence are tested on the combined host. The
generated browser client preserves expected/current etag details.

`scripts/generate-studio-sdk.sh` reproducibly exports the Datly route
contract and generates Go and browser clients. `runtime.status` is a
publisher-scoped native route and MCP tool. Its handler uses the same
stored-generation projection and trusted runtime-admin probe as the generic
SDK. The static host reads `STUDIO_RUNTIME_ADMIN_TOKEN` and optional
`STUDIO_DYNAMIC_HTTP_URL` from its own environment; callers cannot supply
either value. If the probe is unconfigured or fails, an active generation is
reported with an unavailable host rather than as live-ready. Shared policy
routes use the provider's generated components and independently validated
Studio principal/namespace context as described above. Legacy Studio
`access.get`, `access.context`, and `access.replace` routes wrap those shared
operations. `publications.publish`,
`publications.rollback`, and `publications.unpublish` are native Datly routes
and MCP tools that call the existing lifecycle service. The static host must
provide `STUDIO_RUNTIME_ADMIN_TOKEN` and optional `STUDIO_DYNAMIC_HTTP_URL`.
Their lifecycle owns multiple committed database phases around the dynamic
reload; it does not join the Datly endpoint's one-commit database unit.

The document currently covers
the shared `authz.sdk` policy and authorization-check tools, Studio's
`access.list` catalog and compatibility wrappers, `acl.delete`, `acl.list`,
`acl.upsert`, `connectors.activate`, `connectors.create`, `connectors.delete`, `connectors.disable`, `connectors.get`, `connectors.list`, `connectors.update`,
`namespaces.create`, `namespaces.delete`, `namespaces.get`, `namespaces.update`,
`namespaces.list`, `publications.get`, `publications.events.list`, `publications.publish`, `publications.rollback`, `publications.unpublish`, `runtime.status`, `components.get`,
`components.create`, `components.list`, `components.update`, `versions.apply`, `versions.builder`, `versions.create`, `versions.get`, `versions.list`, `versions.inspect`, `versions.load_dql`, `versions.load_archive`, `versions.export_dql`,
`versions.descriptor`, `versions.download`, `versions.warmup`, `versions.warmup_get`,
`versions.warmup_list`, and
`resources.get`, `resources.upsert_file`, `resources.delete_file`,
`resources.upsert_folder`, `resources.delete_folder`,
`resources.upsert_skill`, and `resources.delete_skill`.
The generator scopes its input to native SDK routes because broad static
control-plane OpenAPI includes unrelated routes with unresolved dynamic
status schema fields.

AI Studio's private report SDK follows the same endpoint rule within AI
Studio. This does not move private report code or product names into
Datly Studio.

## Reusing a loaded namespace transport

An embedding host can call `NamespaceGroup.Listeners.NativeHandler(namespaceID)`
to compose the existing namespace MCP transport into its own MCP gateway. Resolve
`namespaceID` from trusted persisted configuration. This creates neither a runtime
nor another listener: each request selects the currently active instance, including
a replacement after rebind. Missing or stopped instances return HTTP 503.

The native handler retains the source's authentication, OAuth discovery, CORS and
tool audit boundaries, but omits `NamespaceHTTPMiddleware` to avoid recursive host
composition. The SDK namespace source implements `WrapNativeHTTP` for this purpose;
custom sources must explicitly implement that protected-handler contract. A raw,
unprotected fallback is never exposed. Host composition may add its own authorization
but must still forward the caller's verified credentials to the native boundary.

Both shared and dedicated listeners cancel embedded requests on withdrawal and
wait for them to drain before disposing the runtime source. A shutdown deadline
returns promptly while deferred cleanup waits for outstanding requests. The host
continues to own publication reload scheduling through `Listeners.Reload`.

## Namespace resource catalog generation note

The namespace MCP-reference catalog uses the authoritative reader source in
`dql/studio/namespaces/store_read/namespace.dql` and its embedded
`dql/studio/namespaces/store_read/sql/read.sql`. `McpOnly` is an optional Boolean
input, and its native SQL predicate excludes namespaces with MCP disabled before
`LIMIT`/`OFFSET` pagination. The linked `studio/namespaces/store_read` input,
presence marker, setter, and embedded SQL contain the corresponding small change.
These scaffold additions were synchronized manually; they are not claimed to be
freshly generated by the current transcriber.

Canonical regeneration was attempted in an isolated temporary project, using
copies of the same DQL/SQL and the linked package types:

```sh
go run ./cmd/datly transcribe get -dir "$TEMP_PROJECT" -connector studio \
  github.com/viant/datly-studio/studio/namespaces/store_read
```

The current Datly compiler fails during static projection analysis of the existing
paged subquery, with `static projection for view namespace: parse static SQL with
predicate clauses: invalid subquery: invalid token around ASC LIMIT *$*PageLimit`.
The affected source clause is `LIMIT $PageLimit OFFSET $PageOffset`. Repeating the
same canonical command after removing only the new `McpOnly` SQL predicate from
the temporary copy produces the same failure at that unchanged paging clause.
This is a preexisting regeneration gap, not evidence that the new filter was
successfully regenerated. No unrelated API signatures were regenerated.

Native execution remains covered by `TestSelectedStudioStaticComponentsBootstrapTogether`:
real HTTP `resources/list` calls page through authorized, MCP-enabled namespace
references and exclude disabled and other-owner rows. Management listing pages
are also read back through standard `resources/read`. Keep the DQL authoritative
when the subquery parser gap is fixed and full regeneration becomes available.

## Multiple embedded management applications

A host embedding more than one management application can call
`catalog.ConfigureManagementApplications` once before serving requests. Pass a
`ManagementApplication` for each binary-owned navigation definition, public URL,
and provider identity. A nil navigation selects the embedded Data Studio menu.
Applications must have distinct namespace IDs; invalid configuration is rejected
without replacing the active set.

The SDK exposes each application's namespace, resource headers, and exact resource
URIs through the existing authenticated catalog. Resource overrides remain scoped
to their registered application namespace; unknown namespaces are not admitted.
This registration creates no database namespaces or records and does not change
operation authorization. The existing `ConfigureManagementNavigation` API retains
single-application behavior and replaces any prior additional applications.
