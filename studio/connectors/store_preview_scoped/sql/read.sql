SELECT connector.* FROM  (SELECT c.name AS name, c.driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(c.options_json, '{}') AS options_json
FROM (
  SELECT CASE WHEN HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') THEN SUBSTR(b.name, 73) ELSE b.name END AS name,
         HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') AS is_local,
         b.driver, b.dsn_template, b.secret_ref, b.options_json, b.owner_id
  FROM connectors b
  WHERE b.deleted_at IS NULL AND b.status = 'active'
    AND (($NamespaceId <> '' AND HEX(SUBSTR(b.name, 1, 72)) = HEX(CONCAT('scoped:', $NamespaceId, ':')))
      OR (HEX(SUBSTR(b.name, 1, 7)) <> HEX('scoped:') AND NOT EXISTS (
        SELECT 1 FROM connectors l WHERE $NamespaceId <> ''
          AND l.name = CONCAT('scoped:', $NamespaceId, ':', b.name) AND l.deleted_at IS NULL)))
) c
WHERE (c.owner_id = $Subject OR EXISTS (
    SELECT 1 FROM components r
    JOIN component_acl acl ON acl.report_id = r.id
    WHERE (r.default_connector_name = c.name OR (c.is_local AND r.default_connector_name=CONCAT('scoped:',$NamespaceId,':',c.name)))
      AND ((c.is_local AND r.namespace_id = $NamespaceId)
        OR (NOT c.is_local AND NOT EXISTS (
          SELECT 1 FROM connectors o WHERE r.namespace_id <> ''
            AND o.name = CONCAT('scoped:', r.namespace_id, ':', c.name)
            AND o.deleted_at IS NULL)))
      AND r.deleted_at IS NULL
      AND acl.subject_type = 'user'
      AND acl.subject_id = $Subject
      AND acl.can_view = TRUE
  ))
ORDER BY c.name
)  connector WHERE 1 = 1