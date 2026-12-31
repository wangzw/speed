-- The delivery tables: one plan row per environment and one row per thing the
-- delivery layer has placed in an environment.
--
-- The tenant column leads the key on both tables, as it does on every scoped
-- table: the models embed tenant.Model, and the key the convention declares is
-- the key the table must declare. It is not null, so a row that belongs to no
-- tenant cannot land here. An environment is a (kind, id) pair, the holder the
-- core knows it by.
--
-- Every instant is milliseconds since the Unix epoch rather than a timestamp
-- type, and a missing instant is NULL. Leases and deadlines are judged in
-- native SQL against the database's own clock, and the two engines spell a
-- timestamp literal differently while an integer is the same everywhere. A
-- lease is absent when lease_holder is empty and lease_until is NULL; they are
-- cleared together.
--
-- plan is sealed by the database capability's field-level encryption before it
-- is written, so the column holds ciphertext text. It is NOT NULL: the plain
-- value of an empty string means no plan has been written yet. dirs and
-- versions hold JSON text, a list and an object. The empty string means there
-- is none, which is not the same as the empty list or object.
--
-- Only the two keys are created here. The loops that read across tenants
-- index the columns they filter on in the migrations that add them.

-- One row per environment. plan_version grows by one on every plan write.
-- converged is the change sequence the last complete convergence read, NULL
-- when the environment has not converged or must do so again. converge_at is
-- the earliest expiry of the values the environment uses, NULL when none
-- expires. config_digest is the empty string until a convergence has run.
CREATE TABLE IF NOT EXISTS credential_delivery_plans (
    tenant_id     TEXT    NOT NULL,
    kind          TEXT    NOT NULL,
    id            TEXT    NOT NULL,
    plan          TEXT    NOT NULL,
    dirs          TEXT    NOT NULL DEFAULT '',
    withdrawn     BOOLEAN NOT NULL DEFAULT FALSE,
    run_uid       BIGINT,
    run_gid       BIGINT,
    lease_holder  TEXT    NOT NULL DEFAULT '',
    lease_until   BIGINT,
    plan_version  BIGINT  NOT NULL DEFAULT 0,
    converged     BIGINT,
    converge_at   BIGINT,
    rewrite       BOOLEAN NOT NULL DEFAULT FALSE,
    config_digest TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, kind, id)
);

-- One row per thing placed in an environment. class is file, helper, conf (a
-- helper's description file) or socket (a signing socket). The path of a
-- socket row is the path of the helper item it belongs to, and socket holds
-- where the socket lives; it is empty on every other row, so a helper row and
-- the socket row that belongs to it share a path. An empty desired_digest means the thing
-- should not exist, an empty written_digest that nothing is written.
-- versions maps each alias the content depends on to the credential version it
-- was written from, and expires_at is the earliest expiry among those values.
CREATE TABLE IF NOT EXISTS credential_deliveries (
    tenant_id        TEXT    NOT NULL,
    kind             TEXT    NOT NULL,
    id               TEXT    NOT NULL,
    class            TEXT    NOT NULL CHECK (class IN ('file', 'helper', 'conf', 'socket')),
    path             TEXT    NOT NULL,
    socket           TEXT    NOT NULL DEFAULT '',
    desired_digest   TEXT    NOT NULL DEFAULT '',
    written_digest   TEXT    NOT NULL DEFAULT '',
    writing          BOOLEAN NOT NULL DEFAULT FALSE,
    uncertain        BOOLEAN NOT NULL DEFAULT FALSE,
    versions         TEXT    NOT NULL DEFAULT '',
    expires_at       BIGINT,
    reason           TEXT    NOT NULL DEFAULT '',
    failure_notified BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (tenant_id, kind, id, class, path)
);
