SELECT n.owner_id, CAST(n.allowed_roles_json AS CHAR) AS grant_document
FROM namespaces n
WHERE $ScopeId<>'' AND n.namespace_id=$ScopeId AND n.status='active' AND n.deleted_at IS NULL
