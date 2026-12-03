SELECT connector.* FROM  (SELECT c.name, c.driver, c.dsn_template,
       COALESCE(c.secret_ref, '') AS secret_ref,
       COALESCE(c.options_json, '{}') AS options_json
FROM connectors c
WHERE (c.scope_id=$NamespaceId OR (c.scope_id='' AND NOT EXISTS (
 SELECT 1 FROM connectors l WHERE l.scope_id=$NamespaceId AND l.scope_id<>'' AND l.name=c.name AND l.deleted_at IS NULL)))
 AND c.deleted_at IS NULL AND c.status = 'active'
  AND (c.owner_id = $Subject OR EXISTS (
    SELECT 1 FROM components r
    JOIN component_acl acl ON acl.report_id = r.id
    WHERE r.default_connector_name = c.name
      AND (r.namespace_id=c.scope_id OR (c.scope_id='' AND NOT EXISTS (
   SELECT 1 FROM connectors l WHERE l.scope_id=r.namespace_id AND l.scope_id<>'' AND l.name=c.name AND l.deleted_at IS NULL)))
 AND r.deleted_at IS NULL
      AND acl.subject_type = 'user'
      AND acl.subject_id = $Subject
      AND acl.can_view = TRUE
  ))
ORDER BY c.name
)  connector WHERE 1 = 1