-- Union explicit skill assignments, including custom skills.
INSERT OR IGNORE INTO skill_roles (user_id, name, role)
SELECT user_id, name, 'general-sub-agent' FROM skill_roles WHERE role = 'explore-sub-agent';
DELETE FROM skill_roles WHERE role = 'explore-sub-agent';

-- Keep the stored thread and turn roles for permission checks. Only rename
-- finished calls. An unexecuted request must not become a writable launch.
UPDATE items SET body = json_set(body, '$.Call.Tool', 'general-sub-agent')
WHERE kind = 'toolCall' AND status IN ('completed', 'failed', 'declined')
  AND json_extract(body, '$.Call.Tool') = 'explore-sub-agent'
  AND json_extract(body, '$.Call.Server') = 'subagents';

-- Arguments is itself a JSON string. Update only the owner in accepted
-- plans, preserving step IDs, order, user text and links to child reports.
UPDATE items SET body = json_set(body, '$.Call.Arguments',
  json_set(json_extract(body, '$.Call.Arguments'), '$.plan', (
    SELECT json_group_array(json(CASE WHEN json_extract(value, '$.owner') = 'explore'
      THEN json_set(value, '$.owner', 'general') ELSE value END))
    FROM json_each(json_extract(body, '$.Call.Arguments'), '$.plan')
  )) || '')
WHERE kind = 'toolCall' AND status = 'completed'
  AND json_extract(body, '$.Call.Tool') = 'update_plan'
  AND json_extract(body, '$.Call.Server') = 'plan'
  AND json_valid(json_extract(body, '$.Call.Arguments'))
  AND EXISTS (
    SELECT 1 FROM json_each(json_extract(body, '$.Call.Arguments'), '$.plan')
    WHERE json_extract(value, '$.owner') = 'explore'
  );
