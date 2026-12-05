SELECT connector.* FROM  (SELECT c.name AS name, c.driver, c.dsn_template, COALESCE(c.secret_ref, '') AS secret_ref, c.options_json, c.etag
FROM (
  SELECT CASE WHEN HEX(SUBSTR(b.name, 1, 7)) = HEX('scoped:') THEN SUBSTR(b.name, 73) ELSE b.name END AS name,
         b.driver, b.dsn_template, b.secret_ref, b.options_json, b.etag
  FROM connectors b
  WHERE b.deleted_at IS NULL AND b.status = 'active'
    AND (($NamespaceId <> '' AND HEX(SUBSTR(b.name, 1, 72)) = HEX(CONCAT('scoped:', $NamespaceId, ':')))
      OR (HEX(SUBSTR(b.name, 1, 7)) <> HEX('scoped:') AND NOT EXISTS (
        SELECT 1 FROM connectors l WHERE $NamespaceId <> ''
          AND l.name = CONCAT('scoped:', $NamespaceId, ':', b.name) AND l.deleted_at IS NULL)))
) c
)  connector WHERE 1 = 1