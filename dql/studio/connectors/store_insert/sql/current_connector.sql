SELECT c.name, c.driver, c.dsn_template, c.secret_ref, c.description,
       c.owner_id, c.status, c.options_json, c.etag, c.created_at, c.updated_at,
       c.deleted_at, c.last_test_status, c.last_test_error_code, c.last_tested_at
FROM connectors c WHERE c.name=$PhysicalName
#if($ScopeId) ${View.ForUpdate()} #end
