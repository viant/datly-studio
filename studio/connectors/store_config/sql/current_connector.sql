SELECT r.scope_id, r.name, r.driver, r.dsn_template, r.secret_ref, r.description, r.options_json, r.status, r.last_test_status, r.last_test_error_code, r.last_tested_at, r.etag, r.updated_at, r.deleted_at FROM (SELECT connector.* FROM  (SELECT c.scope_id, c.name, c.driver, c.dsn_template, c.secret_ref, c.description,
       c.options_json, c.status, c.last_test_status, c.last_test_error_code,
       c.last_tested_at, c.etag, c.updated_at, c.deleted_at
FROM connectors c
)  connector) r WHERE $criteria.CompositeIn("r", $ConnectorKeys)