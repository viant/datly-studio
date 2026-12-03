SELECT n.owner_id, CAST(n.allowed_roles_json AS CHAR) AS grant_document
FROM namespaces n
WHERE $Operation IN ('delete','probe','activate') AND $ScopeId<>'' AND n.namespace_id=$ScopeId
  AND n.status='active' AND n.deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM connectors c WHERE c.scope_id=n.namespace_id AND c.name=$BindingName AND c.deleted_at IS NULL
  AND (c.owner_id=$RemovalActor OR EXISTS (
    SELECT 1 FROM components r JOIN component_acl acl ON acl.report_id=r.id
    WHERE r.namespace_id=c.scope_id AND r.default_connector_name=c.name
      AND r.deleted_at IS NULL AND acl.subject_type='user' AND acl.subject_id=$RemovalActor
      AND acl.can_edit=TRUE)))
