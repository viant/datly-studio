SELECT access.* FROM  (SELECT r.id AS report_id
FROM components r
WHERE r.id = $ReportId
  AND r.deleted_at IS NULL
${predicate.Builder().CombineAnd($predicate.FilterGroup(3, "AND")).Build("AND")}
)  access WHERE 1 = 1