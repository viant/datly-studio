SELECT r.name FROM (SELECT * FROM  (SELECT n.name FROM connector_names n
)  logical) r WHERE $criteria.CompositeIn("r", $ConnectorKeys)