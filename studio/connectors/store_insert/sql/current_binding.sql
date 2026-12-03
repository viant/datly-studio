SELECT r.scope_id, r.name, r.driver, r.dsn_template, r.secret_ref, r.description, r.owner_id, r.status, r.options_json, r.etag, r.created_at, r.updated_at FROM (SELECT * FROM (SELECT c.scope_id, c.name, c.driver, c.dsn_template, c.secret_ref, c.description,
       c.owner_id, c.status, c.options_json, c.etag, c.created_at, c.updated_at
FROM connectors c

) binding) r WHERE $criteria.CompositeIn("r", $Unsafe.ProjectCurrentBindingParentKeys($CurrentConnector))