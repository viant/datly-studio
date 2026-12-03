SELECT connectors.* FROM  (SELECT COALESCE($ScopeId,'') AS scope_id, CASE WHEN COALESCE($ScopeId,'')='' THEN c.name ELSE $Name END AS name, c.driver, c.dsn_template, c.secret_ref,
       CASE WHEN c.dsn_template IS NOT NULL AND TRIM(c.dsn_template) <> '' THEN 1 ELSE 0 END AS dsn_configured,
       CASE WHEN c.secret_ref IS NOT NULL AND TRIM(c.secret_ref) <> '' THEN 1 ELSE 0 END AS secret_configured,
       c.description, c.owner_id, c.status, c.options_json,
       c.last_test_status, c.last_test_error_code, c.last_tested_at,
       c.etag, c.created_at, c.updated_at
FROM connectors c
WHERE c.deleted_at IS NULL AND (
 (COALESCE($ScopeId,'')='' AND HEX(SUBSTR(c.name,1,7))<>HEX('scoped:')
 ${predicate.Builder().CombineAnd($predicate.FilterGroup(2, "AND")).Build("AND")})
 OR (c.name=CONCAT('scoped:', $ScopeId, ':', $Name)
     AND HEX(c.name)=HEX(CONCAT('scoped:', $ScopeId, ':', $Name))
     AND EXISTS (SELECT 1 FROM namespaces n WHERE n.namespace_id=$ScopeId AND n.status='active' AND n.deleted_at IS NULL)))
)  connectors WHERE 1 = 1 ${predicate.Builder().CombineAnd($predicate.FilterGroup(3, "AND")).Build("AND")}