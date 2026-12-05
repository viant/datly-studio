SELECT c.name,c.status,c.etag FROM (connectors) c
WHERE $LogicalDefault<>'' AND c.deleted_at IS NULL AND c.name IN ($LogicalDefault,CONCAT('scoped:',$BindingNamespace,':',$LogicalDefault))
ORDER BY c.name
#if($LogicalDefault) ${View.ForUpdate()} #end
