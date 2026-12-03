SELECT definition.* FROM  (SELECT r.id AS report_id, r.owner_id, r.namespace, r.namespace_id, v.resource_check_enabled, v.source_revision, v.version_no, r.component_scope, r.component_name,
       r.default_connector_name, c.driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(v.generated_dql, '') AS generated_dql,
       COALESCE(v.authored_dql, '') AS authored_dql
FROM component_publications p
JOIN components r ON r.id = p.report_id
JOIN component_versions v ON v.report_id = p.report_id AND v.version_no =
  CASE WHEN p.publication_status = 'pending'
             AND p.desired_generation = $CandidateGeneration
             AND p.desired_version_no IS NOT NULL
       THEN p.desired_version_no ELSE p.active_version_no END
JOIN connectors c ON c.name = r.default_connector_name
 AND (c.scope_id = r.namespace_id OR (c.scope_id = '' AND NOT EXISTS (
     SELECT 1 FROM connectors local_binding
     WHERE local_binding.name = c.name AND local_binding.scope_id = r.namespace_id
       AND local_binding.deleted_at IS NULL)))
 AND c.status = 'active'
WHERE (
  (p.publication_status = 'pending'
   AND p.desired_generation = $CandidateGeneration
   AND p.desired_version_no IS NOT NULL)
  OR (p.active_generation IS NOT NULL
      AND NOT (p.publication_status = 'unpublishing'
               AND p.desired_generation = $CandidateGeneration))
)
  AND r.deleted_at IS NULL AND c.deleted_at IS NULL
  AND ($NamespaceId = '' OR EXISTS (SELECT 1 FROM namespaces n
    WHERE n.namespace_id=$NamespaceId AND n.owner_id=r.owner_id AND n.name=r.namespace
      AND n.status='active' AND n.deleted_at IS NULL))
)  definition WHERE 1 = 1