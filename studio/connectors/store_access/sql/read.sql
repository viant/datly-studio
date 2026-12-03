SELECT connector.* FROM  (SELECT c.name
FROM connectors c
WHERE c.deleted_at IS NULL AND HEX(SUBSTR(c.name, 1, 7)) <> HEX('scoped:')
${predicate.Builder().CombineAnd(
    $predicate.FilterGroup(3, "AND")
).Build("AND")}
)  connector WHERE 1 = 1