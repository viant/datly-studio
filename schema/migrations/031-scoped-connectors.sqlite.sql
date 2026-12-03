PRAGMA foreign_keys=OFF;
BEGIN IMMEDIATE;
CREATE TABLE connector_names(name VARCHAR(128) NOT NULL PRIMARY KEY);
INSERT INTO connector_names SELECT name FROM connectors;
CREATE TABLE connectors_new (
    name                    VARCHAR(128) NOT NULL,
    driver                  VARCHAR(128) NOT NULL,
    dsn_template            TEXT NULL,
    secret_ref              VARCHAR(500) NULL,
    description             TEXT NULL,
    owner_id                VARCHAR(128) NOT NULL,
    status                  VARCHAR(32) NOT NULL,
    options_json            JSON NULL,
    last_test_status        VARCHAR(32) NULL,
    last_test_error_code    VARCHAR(128) NULL,
    last_tested_at          DATETIME NULL,
    etag                    BIGINT NOT NULL DEFAULT 1,
    created_at              DATETIME NOT NULL,
    updated_at              DATETIME NOT NULL,
    deleted_at              DATETIME NULL,
    scope_id VARCHAR(64) NOT NULL DEFAULT '',
    PRIMARY KEY (scope_id, name),
    FOREIGN KEY (name) REFERENCES connector_names(name),
    CONSTRAINT chk_connectors_status
        CHECK (status IN ('draft', 'active', 'disabled', 'deleted')),
    CONSTRAINT chk_connectors_test_status
        CHECK (last_test_status IS NULL OR last_test_status IN ('passed', 'failed'))
);
INSERT INTO connectors_new (name, driver, dsn_template, secret_ref, description, owner_id, status, options_json, last_test_status, last_test_error_code, last_tested_at, etag, created_at, updated_at, deleted_at) SELECT name, driver, dsn_template, secret_ref, description, owner_id, status, options_json, last_test_status, last_test_error_code, last_tested_at, etag, created_at, updated_at, deleted_at FROM connectors;
DROP TABLE connectors;
ALTER TABLE connectors_new RENAME TO connectors;
CREATE INDEX idx_connectors_status_updated
    ON connectors(status, updated_at DESC);
CREATE INDEX idx_connectors_owner_updated
    ON connectors(owner_id, updated_at DESC);
CREATE TABLE components_new (
    audit_enabled           BOOLEAN NOT NULL DEFAULT TRUE,
    namespace_id            VARCHAR(64) NOT NULL DEFAULT '',
    id                      VARCHAR(64) NOT NULL,
    namespace               VARCHAR(200) NOT NULL DEFAULT 'general',
    slug                    VARCHAR(200) NOT NULL,
    title                   VARCHAR(300) NOT NULL,
    description             TEXT NULL,
    owner_id                VARCHAR(128) NOT NULL,
    status                  VARCHAR(32) NOT NULL,
    default_connector_name  VARCHAR(128) NOT NULL,
    component_scope         VARCHAR(500) NOT NULL,
    component_name          VARCHAR(200) NOT NULL,
    current_draft_version   INT NULL,
    last_version_no         INT NOT NULL DEFAULT 0,
    etag                    BIGINT NOT NULL DEFAULT 1,
    created_at              DATETIME NOT NULL,
    updated_at              DATETIME NOT NULL,
    deleted_at              DATETIME NULL,
    PRIMARY KEY (id),
    UNIQUE (namespace_id, slug),
    UNIQUE (component_scope, component_name),
    CONSTRAINT fk_reports_connector
        FOREIGN KEY (default_connector_name) REFERENCES connector_names(name),
    CONSTRAINT fk_reports_namespace
        FOREIGN KEY (owner_id, namespace) REFERENCES namespaces(owner_id, name),
    CONSTRAINT chk_reports_status
        CHECK (status IN ('draft', 'active', 'disabled', 'archived'))
);
INSERT INTO components_new (audit_enabled, namespace_id, id, namespace, slug, title, description, owner_id, status, default_connector_name, component_scope, component_name, current_draft_version, last_version_no, etag, created_at, updated_at, deleted_at) SELECT audit_enabled, namespace_id, id, namespace, slug, title, description, owner_id, status, default_connector_name, component_scope, component_name, current_draft_version, last_version_no, etag, created_at, updated_at, deleted_at FROM components;
DROP TABLE components;
ALTER TABLE components_new RENAME TO components;
CREATE INDEX idx_reports_owner_updated
    ON components(owner_id, updated_at DESC);
CREATE INDEX idx_reports_owner_namespace_updated
    ON components(owner_id, namespace, updated_at DESC);
CREATE INDEX idx_reports_status_updated
    ON components(status, updated_at DESC);
CREATE TEMP TABLE check_fk (violations INTEGER CHECK(violations=0));
INSERT INTO check_fk SELECT count(*) FROM pragma_foreign_key_check;
DROP TABLE check_fk;
UPDATE schema_version SET version=31 WHERE version=30;
COMMIT;
PRAGMA foreign_keys=ON;
