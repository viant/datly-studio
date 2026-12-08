SELECT connector.* FROM  (
SELECT c.scope_id, ns.name AS namespace_name, ns.owner_id AS namespace_owner, CAST(ns.allowed_roles_json AS CHAR) AS namespace_grants, c.name, c.driver, c.dsn_template, c.secret_ref, c.description,
       c.owner_id, c.status, c.options_json, c.last_test_status,
       c.last_test_error_code, c.last_tested_at, c.etag, c.created_at, c.updated_at
FROM (
  SELECT CASE WHEN HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') THEN SUBSTR(b.name, 8, 64) ELSE '' END AS scope_id,
         CASE WHEN HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') THEN SUBSTR(b.name, 73) ELSE b.name END AS name,
         b.driver, b.dsn_template, b.secret_ref, b.description, b.owner_id, b.status, b.options_json,
         b.last_test_status, b.last_test_error_code, b.last_tested_at, b.etag, b.created_at, b.updated_at
  FROM connectors b
  WHERE b.deleted_at IS NULL
    AND ($Name = '' OR b.name = $Name OR ($ReaderNamespace<>'' AND b.name=CONCAT('scoped:', $ReaderNamespace, ':', $Name)))
    AND ($ScopeId = '' OR HEX(b.name) = HEX($Name))
) c
LEFT JOIN namespaces ns ON c.scope_id<>'' AND ns.namespace_id=c.scope_id AND ns.status='active' AND ns.deleted_at IS NULL

WHERE (c.scope_id = $ScopeId OR $IncludeScoped=TRUE OR ($ReaderNamespace<>'' AND c.scope_id=$ReaderNamespace))
  AND ($ReaderNamespace='' OR c.scope_id<>'' OR NOT EXISTS (
    SELECT 1 FROM connectors l WHERE l.name=CONCAT('scoped:', $ReaderNamespace, ':', c.name) AND l.deleted_at IS NULL))

  AND (c.scope_id='' OR (ns.owner_id IS NOT NULL AND ($IncludeScoped=TRUE OR c.scope_id=$ReaderNamespace OR c.name=$LogicalName) AND ($Scoped=TRUE OR $ForView=TRUE OR $ReaderNamespace<>'')))
  AND ($Scoped = FALSE OR (c.owner_id = $Subject OR EXISTS (
      SELECT 1 FROM components studio_sdk_report
      JOIN component_acl studio_sdk_acl ON studio_sdk_acl.report_id = studio_sdk_report.id
      WHERE (studio_sdk_report.default_connector_name = c.name OR ($ForView=TRUE AND c.scope_id<>'' AND studio_sdk_report.default_connector_name=CONCAT('scoped:',c.scope_id,':',c.name)))
        AND studio_sdk_report.deleted_at IS NULL
        AND studio_sdk_acl.subject_type = 'user'
        AND studio_sdk_acl.subject_id = $Subject
        AND ((c.scope_id='' AND studio_sdk_acl.can_view=TRUE AND ($ReaderNamespace='' OR NOT EXISTS (
               SELECT 1 FROM connectors o WHERE studio_sdk_report.namespace_id<>'' AND o.name=CONCAT('scoped:',studio_sdk_report.namespace_id,':',c.name) AND o.deleted_at IS NULL))) OR
             (c.scope_id=studio_sdk_report.namespace_id AND c.scope_id<>'' AND (($ForView=TRUE AND studio_sdk_acl.can_view=TRUE) OR ($ForView=FALSE AND studio_sdk_acl.can_edit=TRUE))))
  ))

       ${predicate.Builder().CombineAnd($predicate.FilterGroup(3, "AND")).Build("OR")})
  AND ($Query = '' OR LOWER(c.name) LIKE $Query OR LOWER(c.description) LIKE $Query
       OR LOWER(c.driver) LIKE $Query OR LOWER(c.owner_id) LIKE $Query)
  AND ($Status = '' OR c.status = $Status)
  AND ($OwnerId = '' OR c.owner_id = $OwnerId)
  AND ($Driver = '' OR c.driver = $Driver)
ORDER BY c.updated_at DESC, c.scope_id, c.name ASC
LIMIT $PageLimit OFFSET $PageOffset

)  connector WHERE 1 = 1 ORDER BY connector.updated_at DESC, connector.scope_id ASC, connector.name ASC