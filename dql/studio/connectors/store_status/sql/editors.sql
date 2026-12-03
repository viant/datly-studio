SELECT n.owner_id, CAST(n.allowed_roles_json AS CHAR) AS grant_document
FROM namespaces n
WHERE $Operation IN ('probe','activate','disable','delete') AND $ScopeId<>'' AND n.namespace_id=$ScopeId
  AND n.status='active' AND n.deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM connectors c WHERE c.name=$PhysicalName AND HEX(c.name)=HEX($PhysicalName) AND c.deleted_at IS NULL
  AND (c.owner_id=$Actor OR EXISTS (
    SELECT 1 FROM components r JOIN component_acl acl ON acl.report_id=r.id
    WHERE r.namespace_id=n.namespace_id AND r.default_connector_name=$BindingName
      AND r.deleted_at IS NULL AND acl.subject_type='user' AND acl.subject_id=$Actor
      AND acl.can_edit=TRUE)))
