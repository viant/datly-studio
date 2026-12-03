SELECT usage_count.* FROM  (SELECT COUNT(1) AS used FROM components r
WHERE default_connector_name = $Name AND deleted_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM connectors l WHERE l.name=r.default_connector_name AND l.scope_id=r.namespace_id
 AND l.scope_id<>'' AND l.deleted_at IS NULL)
)  usage_count WHERE 1 = 1