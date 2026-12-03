SELECT c.name FROM (connectors) c WHERE $ScopeId <> '' AND c.name = $LogicalName AND c.deleted_at IS NULL AND c.status <> 'deleted'
