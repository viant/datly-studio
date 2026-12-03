SELECT connectors.* FROM  (
    SELECT c.scope_id, ns.name AS namespace_name, c.name, c.driver,
       CASE WHEN c.dsn_template IS NOT NULL AND TRIM(c.dsn_template) <> '' THEN 1 ELSE 0 END AS dsn_configured,
       CASE WHEN c.secret_ref IS NOT NULL AND TRIM(c.secret_ref) <> '' THEN 1 ELSE 0 END AS secret_configured,
       c.description, c.owner_id, c.status, c.options_json, c.last_test_status,
       c.last_test_error_code, c.last_tested_at, c.etag,
       c.created_at, c.updated_at
FROM connectors c
LEFT JOIN namespaces ns ON c.scope_id<>'' AND c.scope_id=ns.namespace_id AND ns.status='active' AND ns.deleted_at IS NULL
WHERE (c.scope_id='' OR ($IncludeScoped=TRUE AND ns.namespace_id IS NOT NULL)) AND c.deleted_at IS NULL
${predicate.Builder().CombineAnd($predicate.FilterGroup(0, "OR"), $predicate.FilterGroup(1, "AND")).Build("AND")}

)  connectors WHERE 1 = 1 ${predicate.Builder().CombineAnd($predicate.FilterGroup(3, "AND")).Build("AND")} ORDER BY connectors.updated_at DESC, connectors.scope_id ASC, connectors.name ASC