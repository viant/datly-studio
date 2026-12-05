SELECT r.id, r.etag, r.updated_at, r.default_connector_name, CONCAT('',r.default_connector_name) AS source_binding FROM components r
WHERE $Operation='delete' AND $ScopeId<>'' AND r.namespace_id=$ScopeId
  AND r.default_connector_name=$PhysicalName AND r.deleted_at IS NULL
