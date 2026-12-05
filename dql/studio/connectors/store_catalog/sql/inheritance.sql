($ReaderNamespace='' OR c.scope_id<>'' OR NOT EXISTS (
    SELECT 1 FROM connectors l WHERE l.name=CONCAT('scoped:', $ReaderNamespace, ':', c.name) AND l.deleted_at IS NULL))
