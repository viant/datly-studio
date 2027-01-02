SELECT definition.* FROM  (SELECT r.id AS report_id, r.owner_id, r.namespace, r.namespace_id, v.resource_check_enabled, v.spec_hash, v.source_revision, v.version_no, r.component_scope, r.component_name,
       CASE WHEN HEX(SUBSTR(g.name,1,7))=HEX('scoped:') THEN SUBSTR(g.name,73) ELSE r.default_connector_name END AS default_connector_name, c.driver, c.dsn_template,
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

JOIN connectors g ON g.name = r.default_connector_name AND (HEX(SUBSTR(g.name,1,7))<>HEX('scoped:') OR HEX(SUBSTR(g.name,1,72))=HEX(CONCAT('scoped:',r.namespace_id,':')))
LEFT JOIN connectors l ON HEX(SUBSTR(g.name,1,7))<>HEX('scoped:') AND r.namespace_id <> '' AND l.deleted_at IS NULL
    AND l.name = CONCAT('scoped:', r.namespace_id, ':', g.name)
JOIN connectors c ON c.name = COALESCE(l.name, g.name)
    AND (l.name IS NULL OR HEX(l.name) = HEX(CONCAT('scoped:', r.namespace_id, ':', g.name)))
    AND c.deleted_at IS NULL AND c.status = 'active'

WHERE (
  (p.publication_status = 'pending'
   AND p.desired_generation = $CandidateGeneration
   AND p.desired_version_no IS NOT NULL)
  OR (p.active_generation IS NOT NULL
      AND NOT (p.publication_status = 'unpublishing'
               AND p.desired_generation = $CandidateGeneration))
)
  AND r.deleted_at IS NULL
  AND ($NamespaceId = '' OR EXISTS (SELECT 1 FROM namespaces n
    WHERE n.namespace_id=$NamespaceId AND n.owner_id=r.owner_id AND n.name=r.namespace
      AND n.status='active' AND n.deleted_at IS NULL))
)  definition WHERE 1 = 1