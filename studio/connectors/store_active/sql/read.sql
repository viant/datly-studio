SELECT connector.* FROM  (SELECT c.name, c.driver, c.dsn_template, COALESCE(c.secret_ref, '') AS secret_ref, c.options_json, c.etag
FROM connectors c
WHERE c.deleted_at IS NULL AND HEX(SUBSTR(c.name, 1, 7)) <> HEX('scoped:') AND c.status = 'active'
)  connector WHERE 1 = 1