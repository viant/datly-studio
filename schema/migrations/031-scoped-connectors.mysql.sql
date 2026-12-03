-- Run on layout 30 with all writers stopped.
CREATE TABLE connector_names (
    name VARCHAR(128) NOT NULL PRIMARY KEY
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
INSERT INTO connector_names (name) SELECT name FROM connectors;
ALTER TABLE components DROP FOREIGN KEY fk_reports_connector;
ALTER TABLE connectors
    ADD COLUMN scope_id VARCHAR(64) NOT NULL DEFAULT '',
    DROP PRIMARY KEY, ADD PRIMARY KEY (scope_id, name),
    ADD CONSTRAINT fk_binding_name FOREIGN KEY (name) REFERENCES connector_names(name);
ALTER TABLE components ADD CONSTRAINT fk_reports_connector
    FOREIGN KEY (default_connector_name) REFERENCES connector_names(name);
UPDATE schema_version SET version=31 WHERE version=30;
