SELECT * FROM  (SELECT n.namespace_id,n.owner_id,n.name,n.etag,n.updated_at
FROM namespaces n
WHERE n.status='active' AND n.mcp_enabled=TRUE AND n.deleted_at IS NULL
${predicate.Builder().CombineAnd($predicate.FilterGroup(0,"AND")).Build("AND")}
)  heads WHERE 1 = 1