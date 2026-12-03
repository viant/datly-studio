SELECT connector.* FROM  (SELECT g.name AS name, c.driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(c.options_json, '{}') AS options_json
FROM connectors g
LEFT JOIN connectors l ON $NamespaceId <> ''
    AND l.name = CONCAT('scoped:', $NamespaceId, ':', g.name)
    AND l.deleted_at IS NULL
JOIN connectors c ON c.name = COALESCE(l.name, g.name)
WHERE HEX(SUBSTR(g.name, 1, 7)) <> HEX('scoped:')
  AND (l.name IS NULL OR HEX(l.name) = HEX(CONCAT('scoped:', $NamespaceId, ':', g.name)))
  AND c.deleted_at IS NULL AND c.status = 'active'
  AND (c.owner_id = $Subject OR EXISTS (
    SELECT 1 FROM components r
    JOIN component_acl acl ON acl.report_id = r.id
    WHERE r.default_connector_name = g.name
      AND ((l.name IS NOT NULL AND r.namespace_id = $NamespaceId)
        OR (l.name IS NULL AND NOT EXISTS (
          SELECT 1 FROM connectors o WHERE r.namespace_id <> ''
            AND o.name = CONCAT('scoped:', r.namespace_id, ':', g.name)
            AND o.deleted_at IS NULL)))
      AND r.deleted_at IS NULL
      AND acl.subject_type = 'user'
      AND acl.subject_id = $Subject
      AND acl.can_view = TRUE
  ))
ORDER BY g.name
)  connector WHERE 1 = 1