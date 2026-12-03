SELECT r.name, r.driver, r.dsn_template, r.secret_ref, r.description, r.owner_id, r.status, r.options_json, r.last_test_status, r.last_test_error_code, r.last_tested_at, r.etag, r.created_at, r.updated_at, r.deleted_at FROM (SELECT connector.* FROM  (
    SELECT c.*, '' AS should_delete
FROM connectors c
WHERE HEX(SUBSTR(c.name, 1, 7)) <> HEX('scoped:')

)  connector WHERE 1 = 1) r WHERE $criteria.CompositeIn("r", $ConnectorKeys)