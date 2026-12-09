SELECT version.* FROM  (SELECT v.report_id,v.resource_check_enabled, v.version_no, v.state, v.authoring_mode,
       v.authored_sql,
       CASE WHEN source_access.report_id IS NOT NULL
            THEN v.authored_dql ELSE NULL END AS authored_dql,
       v.component_spec_json, v.dql_export_limits_json, v.type_manifest_json,
       v.resource_manifest_json, v.component_descriptor_json,
       v.spec_format_version, v.spec_hash,
       CASE WHEN source_access.report_id IS NOT NULL
            THEN v.generated_dql ELSE NULL END AS generated_dql,
       v.compile_status,
       CASE WHEN source_access.report_id IS NOT NULL
            THEN v.compile_diagnostics_json ELSE '[]' END AS compile_diagnostics_json,
       v.datly_version,
       v.compiler_version, v.source_revision, v.notes, v.created_by,
       v.created_at, v.validated_at, v.published_at
FROM component_versions v
JOIN components r ON r.id = v.report_id AND r.deleted_at IS NULL
LEFT JOIN (
  SELECT v.report_id
  FROM (SELECT id AS report_id FROM components WHERE id = $ReportId AND deleted_at IS NULL) v
  WHERE (${predicate.FilterGroup(4, "AND")})
) source_access ON source_access.report_id = v.report_id
${predicate.Builder().CombineAnd(
    $predicate.FilterGroup(2, "AND"),
    $predicate.FilterGroup(3, "AND")
).Build("WHERE")}
)  version WHERE 1 = 1