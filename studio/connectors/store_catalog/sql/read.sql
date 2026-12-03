SELECT connector.* FROM  (SELECT c.scope_id, ns.name AS namespace_name, ns.owner_id AS namespace_owner, CAST(ns.allowed_roles_json AS CHAR) AS namespace_grants, c.name, c.driver, c.dsn_template, c.secret_ref, c.description,
       c.owner_id, c.status, c.options_json, c.last_test_status,
       c.last_test_error_code, c.last_tested_at, c.etag, c.created_at, c.updated_at
FROM connectors c
LEFT JOIN namespaces ns ON c.scope_id<>'' AND ns.namespace_id=c.scope_id AND ns.status='active' AND ns.deleted_at IS NULL
WHERE (c.scope_id = $ScopeId OR $IncludeScoped=TRUE) AND (c.scope_id='' OR (ns.owner_id IS NOT NULL AND ($IncludeScoped=TRUE OR c.name=$Name) AND ($Scoped=TRUE OR $ForView=TRUE))) AND c.deleted_at IS NULL
  AND ($Name = '' OR c.name = $Name)
  AND ($Query = '' OR LOWER(c.name) LIKE $Query OR LOWER(c.description) LIKE $Query
       OR LOWER(c.driver) LIKE $Query OR LOWER(c.owner_id) LIKE $Query)
  AND ($Status = '' OR c.status = $Status)
  AND ($OwnerId = '' OR c.owner_id = $OwnerId)
  AND ($Driver = '' OR c.driver = $Driver)
  AND ($Scoped = FALSE OR c.owner_id = $Subject OR EXISTS (
      SELECT 1 FROM components studio_sdk_report
      JOIN component_acl studio_sdk_acl ON studio_sdk_acl.report_id = studio_sdk_report.id
      WHERE studio_sdk_report.default_connector_name = c.name
        AND studio_sdk_report.deleted_at IS NULL
        AND studio_sdk_acl.subject_type = 'user'
        AND studio_sdk_acl.subject_id = $Subject
        AND ((c.scope_id='' AND studio_sdk_acl.can_view=TRUE) OR
             (c.scope_id=studio_sdk_report.namespace_id AND c.scope_id<>'' AND (($ForView=TRUE AND studio_sdk_acl.can_view=TRUE) OR ($ForView=FALSE AND studio_sdk_acl.can_edit=TRUE))))
  ))
ORDER BY c.updated_at DESC, c.scope_id, c.name ASC
LIMIT $PageLimit OFFSET $PageOffset
)  connector WHERE 1 = 1 ORDER BY connector.updated_at DESC, connector.scope_id ASC, connector.name ASC