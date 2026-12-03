SELECT connector.* FROM  (SELECT COALESCE(ns.namespace_id,'') AS scope_id, ns.owner_id AS namespace_owner, CAST(ns.allowed_roles_json AS CHAR) AS namespace_grants, CASE WHEN ns.namespace_id IS NULL THEN c.name ELSE $LogicalName END AS name, c.driver, c.dsn_template, c.secret_ref, c.description,
       c.owner_id, c.status, c.options_json, c.last_test_status,
       c.last_test_error_code, c.last_tested_at, c.etag, c.created_at, c.updated_at
FROM connectors c
LEFT JOIN namespaces ns ON $ScopeId<>'' AND ns.namespace_id=$ScopeId AND ns.status='active' AND ns.deleted_at IS NULL
WHERE (($ScopeId='' AND HEX(SUBSTR(c.name,1,7))<>HEX('scoped:')) OR ($ScopeId<>'' AND ns.owner_id IS NOT NULL AND HEX(c.name)=HEX($Name))) AND c.deleted_at IS NULL
  AND ($Name = '' OR c.name = $Name)
  AND ($Query = '' OR LOWER(c.name) LIKE $Query OR LOWER(c.description) LIKE $Query
       OR LOWER(c.driver) LIKE $Query OR LOWER(c.owner_id) LIKE $Query)
  AND ($Status = '' OR c.status = $Status)
  AND ($OwnerId = '' OR c.owner_id = $OwnerId)
  AND ($Driver = '' OR c.driver = $Driver)
  AND ($Scoped = FALSE OR c.owner_id = $Subject OR EXISTS (
      SELECT 1 FROM components studio_sdk_report
      JOIN component_acl studio_sdk_acl ON studio_sdk_acl.report_id = studio_sdk_report.id
      WHERE studio_sdk_report.default_connector_name = CASE WHEN $ScopeId='' THEN c.name ELSE $LogicalName END
        AND studio_sdk_report.deleted_at IS NULL
        AND studio_sdk_acl.subject_type = 'user'
        AND studio_sdk_acl.subject_id = $Subject
        AND (($ScopeId='' AND studio_sdk_acl.can_view=TRUE) OR
             ($ScopeId=studio_sdk_report.namespace_id AND $ScopeId<>'' AND (($ForView=TRUE AND studio_sdk_acl.can_view=TRUE) OR ($ForView=FALSE AND studio_sdk_acl.can_edit=TRUE))))
  ))
ORDER BY c.updated_at DESC, c.name ASC
LIMIT $PageLimit OFFSET $PageOffset
)  connector WHERE 1 = 1 ORDER BY connector.updated_at DESC, connector.name ASC