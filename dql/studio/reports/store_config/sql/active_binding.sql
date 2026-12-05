SELECT c.name FROM (connectors) c
WHERE $ScopedDefault<>'' AND c.name=$ScopedDefault AND c.status='active' AND c.deleted_at IS NULL
#if($ScopedDefault) ${View.ForUpdate()} #end
