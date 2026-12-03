SELECT r.default_connector_name AS name FROM components r
WHERE $criteria.In("r.default_connector_name", $DeleteNames)
  AND r.deleted_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM connectors l
      WHERE l.name = r.default_connector_name AND l.scope_id = r.namespace_id
        AND l.scope_id <> '' AND l.deleted_at IS NULL
  )
LIMIT 1
