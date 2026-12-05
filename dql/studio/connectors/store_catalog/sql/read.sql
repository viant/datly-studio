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
