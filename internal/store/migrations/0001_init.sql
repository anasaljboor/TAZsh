-- 0001: catalog tables. Every Settings column is nullable: NULL means "inherit".
-- Foreign keys are deferred so Save can replace all rows in any order inside one transaction.

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value INTEGER NOT NULL
);
INSERT INTO meta (key, value) VALUES ('revision', 0);

CREATE TABLE defaults (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    user TEXT    NOT NULL,
    port INTEGER NOT NULL
);

CREATE TABLE identities (
    id       TEXT PRIMARY KEY,
    name     TEXT NOT NULL,
    username TEXT,
    key_ref  TEXT NOT NULL
);

CREATE TABLE "groups" (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    parent_id    TEXT REFERENCES "groups" (id) DEFERRABLE INITIALLY DEFERRED,
    user         TEXT,
    port         INTEGER,
    identity_id  TEXT REFERENCES identities (id) DEFERRABLE INITIALLY DEFERRED,
    jump_host_id TEXT REFERENCES hosts (id) DEFERRABLE INITIALLY DEFERRED,
    env          TEXT
);

CREATE TABLE hosts (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    address      TEXT NOT NULL,
    group_id     TEXT REFERENCES "groups" (id) DEFERRABLE INITIALLY DEFERRED,
    user         TEXT,
    port         INTEGER,
    identity_id  TEXT REFERENCES identities (id) DEFERRABLE INITIALLY DEFERRED,
    jump_host_id TEXT REFERENCES hosts (id) DEFERRABLE INITIALLY DEFERRED,
    env          TEXT
);

CREATE TABLE host_tags (
    host_id  TEXT    NOT NULL REFERENCES hosts (id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    position INTEGER NOT NULL,
    tag      TEXT    NOT NULL,
    PRIMARY KEY (host_id, position)
);
