SELECT * FROM (SELECT r.id, r.etag, r.default_connector_name, CONCAT('',r.default_connector_name) AS source_binding, r.updated_at FROM components r
) dependent