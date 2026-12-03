-- Run once before the first override. Deleted names still occupy the primary key.
-- Compare the entire candidate using the name column's actual collation.
-- A collation can ignore characters or equate sequences of different lengths.
WITH RECURSIVE splits (pos) AS (
    SELECT 0 UNION ALL SELECT pos + 1 FROM splits WHERE pos < 128
)
SELECT c.name
FROM connectors c
WHERE LOWER(SUBSTR(c.name, 1, 7)) = 'scoped:'
   OR EXISTS (
       SELECT 1 FROM splits
       WHERE pos <= CHAR_LENGTH(c.name)
         AND c.name = CONCAT('scoped:', SUBSTR(c.name, pos + 1))
   )
ORDER BY c.name;
