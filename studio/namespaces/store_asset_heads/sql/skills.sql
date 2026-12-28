SELECT * FROM (SELECT s.namespace_id, s.skill_id, s.published_revision
FROM namespace_skills s
WHERE s.status='active' AND s.published_revision>0 AND s.deleted_at IS NULL
) skills