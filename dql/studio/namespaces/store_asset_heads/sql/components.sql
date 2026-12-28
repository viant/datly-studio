SELECT r.owner_id,r.namespace,r.id AS report_id,v.version_no,v.source_revision
FROM components r
JOIN component_publications p ON r.id=p.report_id
JOIN component_versions v ON v.report_id=p.report_id AND v.version_no=p.active_version_no
${embed:studio_dql:runtime_generations/store_active/sql/default_connector_join.sql}
WHERE p.active_generation IS NOT NULL AND p.publication_status IN ('active','pending','unpublishing') AND r.deleted_at IS NULL
