SELECT * FROM (SELECT r.owner_id,r.namespace,r.id AS report_id,v.version_no,v.source_revision
FROM components r
JOIN component_publications p ON r.id=p.report_id
JOIN component_versions v ON v.report_id=p.report_id AND v.version_no=p.active_version_no
JOIN connectors g ON g.name = r.default_connector_name AND (HEX(SUBSTR(g.name,1,7))<>HEX('scoped:') OR HEX(SUBSTR(g.name,1,72))=HEX(CONCAT('scoped:',r.namespace_id,':')))
LEFT JOIN connectors l ON HEX(SUBSTR(g.name,1,7))<>HEX('scoped:') AND r.namespace_id <> '' AND l.deleted_at IS NULL
    AND l.name = CONCAT('scoped:', r.namespace_id, ':', g.name)
JOIN connectors c ON c.name = COALESCE(l.name, g.name)
    AND (l.name IS NULL OR HEX(l.name) = HEX(CONCAT('scoped:', r.namespace_id, ':', g.name)))
    AND c.deleted_at IS NULL AND c.status = 'active'

WHERE p.active_generation IS NOT NULL AND p.publication_status IN ('active','pending','unpublishing') AND r.deleted_at IS NULL
) components