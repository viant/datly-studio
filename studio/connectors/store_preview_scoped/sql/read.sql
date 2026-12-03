SELECT connector.* FROM  (SELECT c.name, c.driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(c.options_json, '{}') AS options_json
FROM connectors c
WHERE c.deleted_at IS NULL AND HEX(SUBSTR(c.name, 1, 7)) <> HEX('scoped:') AND c.status = 'active'
  AND (c.owner_id = $Subject OR EXISTS (
    SELECT 1 FROM components r
    JOIN component_acl acl ON acl.report_id = r.id
    WHERE r.default_connector_name = c.name
      AND r.deleted_at IS NULL
      AND acl.subject_type = 'user'
      AND acl.subject_id = $Subject
      AND acl.can_view = TRUE
  ))
ORDER BY c.name
)  connector WHERE 1 = 1