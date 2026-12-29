-- The sandbox tables: one row per sandbox, one per label pair, one per command
-- and one counter row per slot scope.
--
-- The tenant column leads the key on the three scoped tables, as it does on
-- every scoped table: the models embed tenant.Model, and the key the
-- convention declares is the key the table must declare. It is not null, so a
-- row that belongs to no tenant cannot land here. sandbox_slots is not tenant
-- scoped: its scope column holds a tenant identifier or, for the one
-- deployment-wide row, the empty string, which no tenant identifier can be.
--
-- Every instant is milliseconds since the Unix epoch rather than a timestamp
-- type. The lease and the command grace are judged in native SQL against the
-- database's own clock, and the two engines spell a timestamp literal
-- differently while an integer is the same everywhere. Durations (timeout,
-- declared_timeout) are milliseconds too.
--
-- mounts, ports, limits, declared_limits, published and tty hold JSON text.
-- env, argv and dir are sealed by the database capability's field-level
-- encryption before they are written, so the column holds ciphertext text.
-- published is null until a running sandbox has had its addresses written,
-- which is not the same as the empty list.
--
-- A tombstone (state 'destroyed') keeps its row until the compute instance and
-- the record directory are gone. The idempotency index therefore covers live
-- rows only, so a key can be reused once its sandbox is destroyed. A null key
-- is distinct from every other null on both engines, so keyless rows coexist.
CREATE TABLE IF NOT EXISTS sandboxes (
    id              TEXT   NOT NULL,
    tenant_id       TEXT   NOT NULL,
    state           TEXT   NOT NULL CHECK (state IN ('running', 'suspended', 'destroyed')),
    idempotency_key TEXT,
    image           TEXT   NOT NULL,
    uid             BIGINT   NOT NULL,
    gid             BIGINT   NOT NULL,
    mounts          TEXT   NOT NULL,
    env             TEXT   NOT NULL,
    ports           TEXT   NOT NULL,
    limits          TEXT   NOT NULL,
    isolated        BOOLEAN   NOT NULL,
    declared_limits TEXT   NOT NULL,
    suspend_reason  TEXT   NOT NULL DEFAULT '',
    suspended_at    BIGINT,
    published       TEXT,
    generation      BIGINT   NOT NULL DEFAULT 0,
    lease_holder    TEXT   NOT NULL DEFAULT '',
    lease_until     BIGINT   NOT NULL DEFAULT 0,
    created_at      BIGINT   NOT NULL,
    updated_at      BIGINT   NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS sandboxes_live_idempotency_idx
    ON sandboxes (tenant_id, idempotency_key) WHERE state <> 'destroyed';

-- One row per label pair. The key is (sandbox, label key) because a sandbox
-- holds one value per label key; the index serves listing by label.
CREATE TABLE IF NOT EXISTS sandbox_labels (
    tenant_id  TEXT NOT NULL,
    sandbox_id TEXT NOT NULL,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    PRIMARY KEY (tenant_id, sandbox_id, key)
);

CREATE INDEX IF NOT EXISTS sandbox_labels_lookup_idx ON sandbox_labels (tenant_id, key, value);

-- attempted_at is the last time the command's run was called, from which the
-- grace for a command that never started is counted. reason is empty until the
-- command has finished.
CREATE TABLE IF NOT EXISTS sandbox_commands (
    id               TEXT NOT NULL,
    tenant_id        TEXT NOT NULL,
    sandbox_id       TEXT NOT NULL,
    idempotency_key  TEXT,
    argv             TEXT NOT NULL,
    dir              TEXT NOT NULL,
    timeout          BIGINT NOT NULL,
    declared_timeout BIGINT NOT NULL,
    stdin            BOOLEAN NOT NULL,
    tty              TEXT,
    state            TEXT NOT NULL CHECK (state IN ('running', 'finished')),
    reason           TEXT NOT NULL DEFAULT '',
    exit_code        BIGINT NOT NULL DEFAULT 0,
    no_output        BOOLEAN NOT NULL,
    oom_killed       BOOLEAN NOT NULL DEFAULT FALSE,
    started_at       BIGINT NOT NULL,
    finished_at      BIGINT,
    attempted_at     BIGINT NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS sandbox_commands_idempotency_idx
    ON sandbox_commands (tenant_id, sandbox_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE INDEX IF NOT EXISTS sandbox_commands_sandbox_idx ON sandbox_commands (tenant_id, sandbox_id, id);

CREATE TABLE IF NOT EXISTS sandbox_slots (
    scope   TEXT NOT NULL,
    running BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (scope)
);
