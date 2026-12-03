SELECT connector.* FROM  (SELECT c.name, c.driver, c.dsn_template, COALESCE(c.secret_ref, '') AS secret_ref, c.options_json, c.etag
FROM connectors c
WHERE (c.scope_id=$NamespaceId OR (c.scope_id='' AND NOT EXISTS (
 SELECT 1 FROM connectors l WHERE l.scope_id=$NamespaceId AND l.scope_id<>'' AND l.name=c.name AND l.deleted_at IS NULL)))
 AND c.deleted_at IS NULL AND c.status = 'active'
)  connector WHERE 1 = 1