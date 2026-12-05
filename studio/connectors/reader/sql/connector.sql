SELECT connectors.* FROM  (
    SELECT c.scope_id, ns.name AS namespace_name, c.name, c.driver,
       CASE WHEN c.dsn_template IS NOT NULL AND TRIM(c.dsn_template) <> '' THEN 1 ELSE 0 END AS dsn_configured,
       CASE WHEN c.secret_ref IS NOT NULL AND TRIM(c.secret_ref) <> '' THEN 1 ELSE 0 END AS secret_configured,
       c.description, c.owner_id, c.status, c.options_json, c.last_test_status,
       c.last_test_error_code, c.last_tested_at, c.etag,
       c.created_at, c.updated_at
FROM (
  SELECT CASE WHEN HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') THEN SUBSTR(b.name, 8, 64) ELSE '' END AS scope_id,
         CASE WHEN HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') THEN SUBSTR(b.name, 73) ELSE b.name END AS name,
         b.driver, b.dsn_template, b.secret_ref, b.description, b.owner_id, b.status, b.options_json,
         b.last_test_status, b.last_test_error_code, b.last_tested_at, b.etag, b.created_at, b.updated_at
  FROM connectors b
  WHERE b.deleted_at IS NULL
) c
LEFT JOIN namespaces ns ON c.scope_id<>'' AND c.scope_id=ns.namespace_id AND ns.status='active' AND ns.deleted_at IS NULL

WHERE (c.scope_id='' OR (ns.namespace_id IS NOT NULL AND ($IncludeScoped=TRUE OR c.scope_id=$EffectiveForNamespaceId)))
    AND ($EffectiveForNamespaceId='' OR c.scope_id<>'' OR NOT EXISTS (
    SELECT 1 FROM connectors l WHERE l.name=CONCAT('scoped:', $EffectiveForNamespaceId, ':', c.name) AND l.deleted_at IS NULL))

    AND ($EffectiveForNamespaceId = '' OR c.status='active')
${predicate.Builder().CombineAnd($predicate.FilterGroup(0, "OR"), $predicate.FilterGroup(1, "AND")).Build("AND")}
)  connectors WHERE (1=0 ${predicate.Builder().CombineAnd($predicate.FilterGroup(3, "AND")).Build("OR")}) OR ($EffectiveForNamespaceId <> '' AND (connectors.owner_id = $Jwt.Subject OR EXISTS (
      SELECT 1 FROM components studio_sdk_report
      JOIN component_acl studio_sdk_acl ON studio_sdk_acl.report_id = studio_sdk_report.id
      WHERE (studio_sdk_report.default_connector_name = connectors.name OR (TRUE=TRUE AND connectors.scope_id<>'' AND studio_sdk_report.default_connector_name=CONCAT('scoped:',connectors.scope_id,':',connectors.name)))
        AND studio_sdk_report.deleted_at IS NULL
        AND studio_sdk_acl.subject_type = 'user'
        AND studio_sdk_acl.subject_id = $Jwt.Subject
        AND ((connectors.scope_id='' AND studio_sdk_acl.can_view=TRUE AND ($EffectiveForNamespaceId='' OR NOT EXISTS (
               SELECT 1 FROM connectors o WHERE studio_sdk_report.namespace_id<>'' AND o.name=CONCAT('scoped:',studio_sdk_report.namespace_id,':',connectors.name) AND o.deleted_at IS NULL))) OR
             (connectors.scope_id=studio_sdk_report.namespace_id AND connectors.scope_id<>'' AND ((TRUE=TRUE AND studio_sdk_acl.can_view=TRUE) OR (TRUE=FALSE AND studio_sdk_acl.can_edit=TRUE))))
  ))
) ORDER BY connectors.updated_at DESC, connectors.scope_id ASC, connectors.name ASC