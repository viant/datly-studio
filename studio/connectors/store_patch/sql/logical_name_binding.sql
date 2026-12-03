SELECT * FROM (SELECT c.*, '' AS should_delete FROM connectors c WHERE c.scope_id=''
) binding