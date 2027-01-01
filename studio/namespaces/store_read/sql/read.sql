SELECT namespace.* FROM  (SELECT n.*
FROM namespaces n
WHERE n.deleted_at IS NULL
 AND ($McpOnly = FALSE OR n.mcp_enabled = TRUE)
 AND ($NamespaceId = '' OR n.namespace_id = $NamespaceId)
  AND ($OwnerId = '' OR n.owner_id = $OwnerId)
  AND ($Name = '' OR n.name = $Name)
  AND ($Query = '' OR LOWER(n.name) LIKE $Query OR LOWER(n.title) LIKE $Query OR LOWER(n.description) LIKE $Query)
  AND ($Status = '' OR n.status = $Status)
${predicate.Builder().CombineAnd($predicate.FilterGroup(3, "AND")).Build("AND")}
ORDER BY n.updated_at DESC, n.name ASC, n.owner_id ASC, n.namespace_id ASC
LIMIT $PageLimit OFFSET $PageOffset
)  namespace WHERE 1 = 1