SELECT connector.* FROM  (SELECT g.name AS name, c.driver, c.dsn_template, COALESCE(c.secret_ref, '') AS secret_ref, c.options_json, c.etag
FROM connectors g
LEFT JOIN connectors l ON $NamespaceId <> ''
    AND l.name = CONCAT('scoped:', $NamespaceId, ':', g.name)
    AND l.deleted_at IS NULL
JOIN connectors c ON c.name = COALESCE(l.name, g.name)
WHERE HEX(SUBSTR(g.name, 1, 7)) <> HEX('scoped:')
  AND (l.name IS NULL OR HEX(l.name) = HEX(CONCAT('scoped:', $NamespaceId, ':', g.name)))
  AND c.deleted_at IS NULL AND c.status = 'active'
)  connector WHERE 1 = 1