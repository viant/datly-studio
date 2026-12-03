SELECT definition.* FROM  (SELECT r.id AS report_id, r.owner_id, r.namespace, r.namespace_id, v.resource_check_enabled, v.version_no, r.component_scope, r.component_name,
       r.default_connector_name, COALESCE(c.scope_id,'') AS binding_scope_id, COALESCE(c.driver, '') AS driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(c.options_json, '{}') AS options_json,
       v.source_revision, v.spec_hash,
       COALESCE(v.generated_dql, '') AS generated_dql,
       COALESCE(v.authored_dql, '') AS authored_dql
FROM components r
LEFT JOIN connectors c ON c.name = r.default_connector_name
 AND (c.scope_id = r.namespace_id OR (c.scope_id = '' AND NOT EXISTS (
     SELECT 1 FROM connectors local_binding
     WHERE local_binding.name = c.name AND local_binding.scope_id = r.namespace_id
       AND local_binding.deleted_at IS NULL)))
 AND c.status = 'active' AND c.deleted_at IS NULL
JOIN component_versions v ON v.report_id = r.id AND v.version_no = $VersionNo
WHERE r.id = $ReportId
  AND r.deleted_at IS NULL
)  definition WHERE 1 = 1