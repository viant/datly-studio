SELECT r.id FROM components r
WHERE $Operation='delete' AND $ScopeId<>'' AND r.namespace_id=$ScopeId AND r.default_connector_name=$BindingName
AND r.deleted_at IS NULL AND NOT EXISTS (
 SELECT 1 FROM connectors g WHERE g.scope_id='' AND g.name=r.default_connector_name
 AND g.status='active' AND g.deleted_at IS NULL
 AND (g.owner_id=r.owner_id OR EXISTS (
    SELECT 1 FROM components grantor
    JOIN component_acl acl ON acl.report_id=grantor.id
    WHERE grantor.default_connector_name=g.name AND grantor.deleted_at IS NULL
      AND acl.subject_type='user' AND acl.subject_id=r.owner_id AND acl.can_view=TRUE
      AND NOT EXISTS (SELECT 1 FROM connectors local_grant
          WHERE local_grant.scope_id=grantor.namespace_id AND local_grant.name=g.name
            AND local_grant.scope_id<>'' AND local_grant.deleted_at IS NULL)
 )))
