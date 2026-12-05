SELECT report.* FROM  (SELECT r.audit_enabled, r.id, r.namespace, r.slug, r.title, r.description, r.owner_id,
       r.status, r.default_connector_name, r.component_scope, r.component_name,
       r.current_draft_version, r.etag, r.created_at, r.updated_at
FROM (
    SELECT c.*, CASE WHEN HEX(SUBSTR(c.default_connector_name,1,72))=HEX(CONCAT('scoped:',c.namespace_id,':'))
                     THEN SUBSTR(c.default_connector_name,73) ELSE c.default_connector_name END AS logical_connector_name
    FROM components c
) r
WHERE r.deleted_at IS NULL
${predicate.Builder().CombineAnd(
    $predicate.FilterGroup(0, "OR"),
    $predicate.FilterGroup(1, "AND"),
    $predicate.FilterGroup(2, "AND"),
    $predicate.FilterGroup(3, "AND")
).Build("AND")}
)  report WHERE 1 = 1 ORDER BY report.updated_at DESC, report.id ASC