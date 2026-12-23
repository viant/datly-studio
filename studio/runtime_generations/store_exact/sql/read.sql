SELECT r.id AS report_id,r.owner_id,r.namespace,r.namespace_id,v.resource_check_enabled,v.source_revision,v.spec_hash, v.version_no, r.component_scope, r.component_name,
       CASE WHEN HEX(SUBSTR(g.name,1,7))=HEX('scoped:') THEN SUBSTR(g.name,73) ELSE r.default_connector_name END AS default_connector_name, c.driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(v.generated_dql, '') AS generated_dql,
       COALESCE(v.authored_dql, '') AS authored_dql
FROM components r
JOIN component_versions v ON v.report_id = r.id AND v.version_no = $VersionNo
JOIN connectors g ON g.name = r.default_connector_name AND (HEX(SUBSTR(g.name,1,7))<>HEX('scoped:') OR HEX(SUBSTR(g.name,1,72))=HEX(CONCAT('scoped:',r.namespace_id,':')))
LEFT JOIN connectors l ON HEX(SUBSTR(g.name,1,7))<>HEX('scoped:') AND r.namespace_id <> '' AND l.deleted_at IS NULL
    AND l.name = CONCAT('scoped:', r.namespace_id, ':', g.name)
JOIN connectors c ON c.name = COALESCE(l.name, g.name)
    AND (l.name IS NULL OR HEX(l.name) = HEX(CONCAT('scoped:', r.namespace_id, ':', g.name)))
    AND c.deleted_at IS NULL AND c.status = 'active'
WHERE r.id = $ReportID
  AND v.compile_status = 'valid'
  AND (v.state IN ('published', 'validated')
       OR (v.state = 'draft' AND v.validated_at IS NOT NULL))
  AND r.deleted_at IS NULL
  AND ($NamespaceID = '' OR EXISTS (SELECT 1 FROM namespaces n
    WHERE n.namespace_id=$NamespaceID AND n.owner_id=r.owner_id AND n.name=r.namespace
      AND n.status='active' AND n.deleted_at IS NULL))
