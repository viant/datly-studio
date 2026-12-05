  AND ($Query = '' OR LOWER(c.name) LIKE $Query OR LOWER(c.description) LIKE $Query
       OR LOWER(c.driver) LIKE $Query OR LOWER(c.owner_id) LIKE $Query)
  AND ($Status = '' OR c.status = $Status)
  AND ($OwnerId = '' OR c.owner_id = $OwnerId)
  AND ($Driver = '' OR c.driver = $Driver)
ORDER BY c.updated_at DESC, c.scope_id, c.name ASC
LIMIT $PageLimit OFFSET $PageOffset
