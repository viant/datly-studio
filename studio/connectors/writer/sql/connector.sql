SELECT connector.* FROM  (
    SELECT c.*, '' AS should_delete
FROM connectors c
WHERE HEX(SUBSTR(c.name, 1, 7)) <> HEX('scoped:')

)  connector WHERE 1 = 1