SELECT versions.* FROM  (SELECT n.namespace_id, n.name AS namespace, c.id AS component_id, c.title,
       v.version_no, v.source_revision, v.spec_hash, v.created_by
FROM namespaces n
JOIN components c ON c.namespace_id = n.namespace_id AND c.namespace = n.name
JOIN component_versions v ON v.report_id = c.id AND v.namespace_id = c.namespace_id
WHERE n.status = 'active' AND n.deleted_at IS NULL
  AND c.status = 'active' AND c.deleted_at IS NULL
  AND v.compile_status = 'valid'
  AND (v.state IN ('validated', 'published') OR (v.state = 'draft' AND v.validated_at IS NOT NULL))
${predicate.Builder().CombineAnd($predicate.FilterGroup(0,"AND")).Build("AND")}
ORDER BY c.id, v.version_no DESC
)  versions WHERE 1 = 1