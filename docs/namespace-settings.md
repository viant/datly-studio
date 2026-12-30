# Namespace security and query resource settings

Schema layout 27 stores typed policies in `namespace_settings`, keyed by
`(owner_id, namespace, setting_key)`. The namespace foreign key has no cascading
delete. `component_versions.resource_check_enabled` is the per-version opt-in.
Existing component versions default to false. Apply the explicit MySQL or SQLite
`027-namespace-settings` migration after layout 26; startup does not migrate stores.

The `security` value contains `predicatePackages`, `requireSecurityPredicate`,
`requireInternalComponents` and optional `predicateExceptions`. Missing, null and empty package lists select no external handlers. Each
external predicate package must be explicitly enabled by a namespace administrator. Paths must already be approved and
linked into the executable. Namespace selection removes unselected predicate types
while retaining codecs, dependency shapes and Studio's own authorization types.
It never downloads packages or compiles browser-provided Go code.
`authorization_predicates.types` accepts optional `namespaceId` and filters the
handler picker to that namespace's packages after verifying namespace access.
Omitting scope preserves global linked-type discovery for startup/recovery.

The `resourceLimits` value contains optional nonnegative `maxBytesProcessed`,
`maxReferencedTables` and `maxReturnedRows`. Omitted limits are unlimited. Bytes
and table counts apply to each bound query; returned-row checks apply to the main
reader result before it is returned. A dry run does not estimate SELECT row count.
Unknown or lower-bound byte estimates cannot satisfy an upper byte threshold.

## Native persistence

`namespaces.settings_get` and `namespaces.settings_update` are authenticated native
Datly components. Reads require namespace visibility. Administrators and assigned namespace managers can update settings.
The update accepts the current namespace ETag and only the supplied setting groups.
A generated PATCH graph updates the namespace token and settings together.
Omitted groups survive ordinary namespace saves and DQL regeneration. Invalid
settings, stale tokens and failed child writes leave the persisted graph unchanged.
A supplied group replaces that group's value, so callers changing one member
carry forward the other saved members. There is no independent setting revision.

`versions.apply` accepts `set_resource_check` with an explicit
`resourceCheckEnabled` boolean. The generated PATCH writer checks the source
revision, preserves source text, clears validation evidence and advances the
existing revision. Published versions cannot be edited. Draft creation and native
cloning retain the configured flag. `versions.get` and inspection expose it.

The authoritative DQL is under `dql/studio/namespace_settings` and
`dql/studio/report_versions/store_resource_check`. Generate readers with
`datly transcribe get` and writers with `datly transcribe patch` (POST for the
existing version-insert graph). The generated universal writer owns DML and
transaction completion; application hooks contain validation only.

## Main DQL validation hook

Trusted hosts may set `studio/host.AuthoringConfig.SourceValidator`; runtime hosts
set the matching `runtime/host.Config.SourceValidator`. A combined Studio host
passes the authoring callback into browser preview/validation too. The hook receives
component identity, exact source revision, package, authored main DQL and effective
main DQL. Effective generated source takes precedence where present. Nil preserves
ordinary behavior; an error rejects validation and execution/staging, including a
compiled-artifact cache hit.

### Reader exceptions

When `requireSecurityPredicate` is true, reader validation requires an explicitly
marked authorization handler from a selected package on a required input or one
applied when absent. A namespace manager or administrator may approve an exact
reader revision that needs no row predicate, such as a shared calendar lookup.

Under **Security and resource limits**, choose **Find readers**, select the
reader, and optionally enter a version. **Review reader revision** reads the
specified version or the latest version. Confirm the component ID, version and
source revision, then choose **Add reader exception** and **Save limits and security**.
Use **Remove selected exception** and save to withdraw the exception.

The same list is available through `studio.sdk.namespaces.settings_get` and
`studio.sdk.namespaces.settings_update`. Preserve the current security group,
including other exceptions, and use its namespace ETag. Example list value

```json
[{"componentId":"calendar","versionNo":2,"sourceRevision":7}]
```

Each entry in `security.predicateExceptions` matches the stored reader identity
in that namespace. Duplicate entries, wildcard IDs and nonpositive numbers are
invalid. Use an empty list to clear all entries. The settings decoder indexes
these triples. Reader validation uses one lookup against that policy snapshot
without additional database reads. Edits advancing the source revision and
clones require separate approval. A settings change takes effect at the next
validation. Accepted releases retain their behavior until replaced or withdrawn.

An exception waives only the required declaration. Existing predicates still
execute. Internal exposure rules, package eligibility, resource limits and
runtime authorization remain in force. Upgrade all hosts sharing the settings
store before writing exceptions because earlier decoders reject unknown fields.

The source hook remains optional and can additionally inspect actual application
in effective SQL. Its input includes the namespace requirement and package
selection; an empty selection enables no external packages. Studio
uses native compiled metadata for declaration checks, not a second SQL parser.
Use `sourcevalidation.Rejection` for deliberate public diagnostics. Other errors
retain their cause for trusted callers and expose a generic policy rejection.

To remove a saved group, use `settings_update` with `removeKeys: ["security"]`
or `removeKeys: ["resourceLimits"]` and the current namespace ETag. Removals use
the same native generated PATCH graph and administrator authorization. Removing
security settings disables external packages; it never restores inherited packages.

## Query execution

The shared `xdatly/reader.ParameterizedQuery` carries `Query` and `Args` through
reader planning and the optional `reader.QueryGuard` hook. The native Datly reader's
detached `WithQueryGuard` admits fully bound SQL at its
shared row-read boundary. Root queries, relation batches, partitions, derived
outputs and warmup retain native planning, selector, cache and transaction behavior.
Only component versions with `resource_check_enabled=true` attach this guard.
Disabled versions follow the ordinary native reader path and perform no resource
dry runs. For an opted-in component, Studio's guard performs the driver's metadata-only BigQuery dry run on the actual
source connection before permitting that statement. BigQuery handles physical
partition pruning and nested SQL within each submitted statement.

The driver extension exposes `DryRun` directly and through `database/sql.Conn.Raw`,
returning the API Job statistics without polling or fetching result rows. It reuses
the configured project, location, dataset, credentials and parameter conversion.

The new Datly and BigQuery capabilities are local source changes until released
and pinned by Studio. With older Datly, the compatibility path checks ordinary
single-root queries and rejects shapes it cannot fully admit. A driver lacking
dry-run statistics rejects enabled resource checks; it never silently executes.
Local integration tests use the three modules together and mocked BigQuery HTTP,
not a live cloud account. Namespace policy changes are read when a runtime build is
prepared; reload the namespace runtime to apply them to existing generations.

## UI

Namespace management offers **Security and resource limits** independently of the
ordinary namespace editor. Components offer **Check query resources against
namespace limits** and **Save resource check** for the loaded draft. Conflicts keep
unsaved form values visible. The shared Forge window sources serve native and
remote hosts; there is no duplicate settings screen.

## Internal reader reporting

Open **Edit namespace → Reporting** for an existing namespace. MCP exposure,
port and ordinary namespace access remain independent. Reporting defaults to
off. A reader opts in on its own version through native DQL settings.

```dql
#setting($_ = $internal(true))
#setting($_ = $const('StudioReportID','inventory'))
```

Use one local reader route, with no direct tool exposure. For a grouped reader,
disable derived cube and compose tool exposure as well. The identifier must be
unique within the namespace. A private dependency without the declaration is
never included. Writers and custom components cannot be report sources.

Use the namespace settings API with the current namespace ETag. An example
partial settings payload follows.

```json
{"reporting":{"enabled":true,"toolPrefix":"demo_","tools":{"run":"fetch_report"}}}
```

The namespace endpoint supplies scope. The example publishes
`demo_list_reports` with an optional limit and cursor, `demo_describe_report`
with a reportId, and `demo_fetch_report` with a reportId and optional parameters
object. The prefix applies once to regular reader tools too. Leave it empty to
keep existing names. Follow nextCursor until absent, including on an empty page
after policy filtering. Use the inputSchema from describe to build parameters.

The Go type defaults to
`github.com/viant/datly-studio/runtime/reporting.DefaultHandler`. Embedding
hosts can provide a handler implementation in the namespace's
`reporting.Config.Linked` list, and select its fully qualified type in
`reporting.handler`. Hosts can lock the group through `reporting.Config.Managed`.
A linked provider supplies the whole group. Missing or conflicting operations
fail closed. No Go code is loaded from a setting.

The native component compiler prepares the private contracts on generation
load. Named releases select a revision through the existing release controller.
Listing, description and execution use the current caller and native component
policies. Removing access or changing releases never makes the unselected
version a fallback for that request.

## Linked custom MCP handlers

**Namespaces → Handlers** manages individual custom tools on an enabled namespace
listener. The selector shows each registered tool and its active version.
Review the selected revision, package and exact reader versions before choosing
**Activate**, **Deactivate** or **Roll back**. The status shows the latest linked
revision and the committed active revision. It also reports a serving mismatch
when the selected listener has not loaded that revision.

### Host registration

The embedding application's existing `ConfigureRuntime` hook supplies
`runtime/host.Config.CustomHandlers`, keyed by the canonical namespace ID.
Each `HandlerPackage` specifies the owner, namespace, linked Go package, immutable
positive revision, build fingerprint, named policy, producer authorization
callback, and contract verifier. Keep the Go holders linked in the executable.
Use a distinct package path per implementation when retaining multiple builds
of the same tool. Reuse of a revision for different code is unsupported.
The package is an explicit opt-in boundary. Keep private helpers internal.

Datly discovers the package's tagged custom MCP tools at listener startup.
No YAML or MCP argument selects a factory. Registration does not activate
a tool. The host supplies tested reader pins keyed by tool name in `Readers`.
Each pin includes the component ID, version, source revision and spec hash.
`Verify` checks the producer's typed dependencies against the prepared native
reader registrations. It must reject missing or incompatible dependencies.
`Authorize` must check the current caller and supplied named policy on every
discovery and execution. Namespace authorization is also required. See the
synthetic package in `e2e/handlers` and its registration in
`e2e/cmd/fixture/handlers.go`.

### Management contract

An administrator or an assigned namespace manager uses the authenticated
management endpoint. These operations return the handler inventory for the
selected namespace. Use `channelRevision` from the latest response as
`expectedRevision`, including zero for a new channel.

| MCP tool | Example arguments |
| --- | --- |
| `studio.sdk.handlers.list` | `{"name":"analytics"}` |
| `studio.sdk.handlers.activate` | `{"name":"analytics","handler":"summary","revision":3,"expectedRevision":0}` |
| `studio.sdk.handlers.deactivate` | `{"name":"analytics","handler":"summary","expectedRevision":1}` |
| `studio.sdk.handlers.rollback` | `{"name":"analytics","handler":"summary","revision":3,"expectedRevision":2}` |

The native release store records each handler in a separate namespace channel
under the handler workspace. Its immutable bundle captures the MCP artifact
and exact reader roots. Deactivation uses the inactive bundle. Rollback requires
a previously applied bundle whose exact implementation and readers remain
available. A rejected verification leaves the old version in service.
A timeout requires readback before any further change. Other listeners use the
existing namespace reconciliation loop and release sync interval. Reading
the last verification result describes local preparation, not a live signed
business call. Check the namespace's actual tool list and a signed call before
changing any client routing. No operation writes a reader, skill or playbook.
