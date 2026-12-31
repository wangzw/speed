-- The local environments: one row per environment a caller opened and has not
-- closed.
--
-- The tenant column leads the key, as it does on every scoped table: the
-- model embeds tenant.Model, and the key the convention declares is the key the
-- table must declare. It is not null, so a row that belongs to no tenant cannot
-- land here.
--
-- root is the environment's root as it was resolved when it was opened, and
-- host the replica that opened it. opened_at is the moment of the last open in
-- milliseconds since the Unix epoch rather than a timestamp type, taken from
-- the module's clock: the two engines spell a timestamp literal differently
-- while an integer is the same everywhere.
--
-- The index on (host, opened_at) serves the scan of one replica's environments
-- by the moment they were last opened.
CREATE TABLE IF NOT EXISTS credential_local_environments (
    tenant_id TEXT    NOT NULL,
    id        TEXT    NOT NULL,
    root      TEXT    NOT NULL,
    host      TEXT    NOT NULL,
    opened_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS credential_local_environments_host_opened_at_idx
    ON credential_local_environments (host, opened_at);
