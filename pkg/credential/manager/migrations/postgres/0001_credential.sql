-- The credential tables: credentials, the holders that use them, the uses that
-- tie a holder alias to a credential, the values waiting to be revoked or to
-- expire, the directories waiting to be reclaimed, the one root marker row and
-- the authorization sessions.
--
-- The tenant column leads the key on every table but credential_roots, as it
-- does on every scoped table: the models embed tenant.Model, and the key the
-- convention declares is the key the table must declare. It is not null, so a
-- row that belongs to no tenant cannot land here. credential_roots is not
-- tenant scoped: it holds the one marker of the directory root.
--
-- Every instant is milliseconds since the Unix epoch rather than a timestamp
-- type, and a missing instant is NULL. Leases, retry times and deadlines are
-- judged in native SQL against the database's own clock, and the two engines
-- spell a timestamp literal differently while an integer is the same
-- everywhere. A lease is absent when lease_holder is empty and lease_until is
-- NULL; they are cleared together. Durations (poll_interval, idle_after) are
-- milliseconds too; idle_after is stored as the holder declared it, 0 for the
-- setting's default and -1 for never.
--
-- fields, value, snapshot, params, state, verifier, device_code and user_code
-- are sealed by the database capability's field-level encryption before they
-- are written, so the column holds ciphertext text. They are all NOT NULL: the
-- plain value of an empty string means there is none, and a collection that is
-- empty is encoded as text, so the two stay distinguishable once decoded.
-- fields, value, params and state encode a JSON object, snapshot a JSON list of
-- files and scopes a JSON list of strings.
--
-- Owner columns hold the empty string for a tenant-level credential, so the
-- unique name index covers tenant-level and user-level names alike.
--
-- The background loops that renew, revoke, finish deletions and announce
-- expiry read across tenants and filter on next_attempt_at, must_revoke,
-- expires_at, deleting and requested_at, so those columns lead their own
-- indexes. The flag columns, which are almost always false, are indexed only
-- where they are true.
CREATE TABLE IF NOT EXISTS credential_credentials (
    tenant_id            TEXT    NOT NULL,
    id                   TEXT    NOT NULL,
    owner_user           TEXT    NOT NULL DEFAULT '',
    name                 TEXT    NOT NULL,
    kind                 TEXT    NOT NULL,
    form                 TEXT    NOT NULL CHECK (form IN ('value', 'directory', 'signing')),
    provider             TEXT    NOT NULL DEFAULT '',
    version              BIGINT  NOT NULL DEFAULT 1,
    state                TEXT    NOT NULL CHECK (state IN ('empty', 'valid', 'invalid')),
    invalid_reason       TEXT    NOT NULL DEFAULT '',
    account              TEXT    NOT NULL DEFAULT '',
    expires_at           BIGINT,
    unattended           BOOLEAN NOT NULL DEFAULT FALSE,
    description          TEXT    NOT NULL DEFAULT '',
    created_by           TEXT    NOT NULL DEFAULT '',
    created_at           BIGINT  NOT NULL,
    updated_at           BIGINT  NOT NULL,
    disabled             BOOLEAN NOT NULL DEFAULT FALSE,
    account_disabled     BOOLEAN NOT NULL DEFAULT FALSE,
    membership_suspended BOOLEAN NOT NULL DEFAULT FALSE,
    deleting             BOOLEAN NOT NULL DEFAULT FALSE,
    fields               TEXT    NOT NULL,
    value                TEXT    NOT NULL,
    value_issued_at      BIGINT,
    value_expires_at     BIGINT,
    snapshot             TEXT    NOT NULL,
    content_digest       TEXT    NOT NULL DEFAULT '',
    content_changed_at   BIGINT,
    run_uid              BIGINT,
    run_gid              BIGINT,
    lease_holder         TEXT    NOT NULL DEFAULT '',
    lease_until          BIGINT,
    renewed_at           BIGINT,
    last_error           TEXT    NOT NULL DEFAULT '',
    attempts             BIGINT  NOT NULL DEFAULT 0,
    next_attempt_at      BIGINT,
    failure_notified     BOOLEAN NOT NULL DEFAULT FALSE,
    expiry_notified      BIGINT,
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS credential_credentials_owner_name_idx
    ON credential_credentials (tenant_id, owner_user, name);

CREATE INDEX IF NOT EXISTS credential_credentials_next_attempt_idx
    ON credential_credentials (next_attempt_at);

CREATE INDEX IF NOT EXISTS credential_credentials_expires_idx
    ON credential_credentials (expires_at);

CREATE INDEX IF NOT EXISTS credential_credentials_deleting_idx
    ON credential_credentials (tenant_id, id) WHERE deleting = TRUE;

-- One row per holder. sequence only grows. run_uid and run_gid are NULL for a
-- holder that declared no run identity.
CREATE TABLE IF NOT EXISTS credential_holders (
    tenant_id    TEXT   NOT NULL,
    kind         TEXT   NOT NULL,
    id           TEXT   NOT NULL,
    sequence     BIGINT NOT NULL DEFAULT 0,
    on_behalf_of TEXT   NOT NULL DEFAULT '',
    idle_after   BIGINT NOT NULL DEFAULT 0,
    run_uid      BIGINT,
    run_gid      BIGINT,
    PRIMARY KEY (tenant_id, kind, id)
);

-- One row per alias of a holder. credential_id is not a foreign key: a use
-- outlives the credential it points to, which credential_deleted records.
-- renew_before is the ratio of remaining lifetime below which the value is
-- renewed, 0 for the setting's default.
CREATE TABLE IF NOT EXISTS credential_uses (
    tenant_id          TEXT             NOT NULL,
    holder_kind        TEXT             NOT NULL,
    holder_id          TEXT             NOT NULL,
    alias              TEXT             NOT NULL,
    credential_id      TEXT             NOT NULL,
    credential_deleted BOOLEAN          NOT NULL DEFAULT FALSE,
    version            BIGINT           NOT NULL DEFAULT 0,
    params             TEXT             NOT NULL,
    params_digest      TEXT             NOT NULL DEFAULT '',
    renew_before       DOUBLE PRECISION NOT NULL DEFAULT 0,
    handed_out         BOOLEAN          NOT NULL DEFAULT FALSE,
    requested_at       BIGINT,
    renewed_at         BIGINT,
    value              TEXT             NOT NULL,
    value_issued_at    BIGINT,
    value_expires_at   BIGINT,
    lease_holder       TEXT             NOT NULL DEFAULT '',
    lease_until        BIGINT,
    attempts           BIGINT           NOT NULL DEFAULT 0,
    next_attempt_at    BIGINT,
    last_error         TEXT             NOT NULL DEFAULT '',
    failure_notified   BOOLEAN          NOT NULL DEFAULT FALSE,
    PRIMARY KEY (tenant_id, holder_kind, holder_id, alias)
);

CREATE INDEX IF NOT EXISTS credential_uses_credential_idx
    ON credential_uses (tenant_id, credential_id);

CREATE INDEX IF NOT EXISTS credential_uses_next_attempt_idx
    ON credential_uses (next_attempt_at);

CREATE INDEX IF NOT EXISTS credential_uses_requested_idx
    ON credential_uses (requested_at);

-- One row per value to revoke or to wait out. holder_kind, holder_id and alias
-- are empty for a value shared by all uses of a credential. must_revoke is
-- false for a row that only waits for the value to expire.
CREATE TABLE IF NOT EXISTS credential_revocations (
    tenant_id        TEXT    NOT NULL,
    id               TEXT    NOT NULL,
    credential_id    TEXT    NOT NULL,
    holder_kind      TEXT    NOT NULL DEFAULT '',
    holder_id        TEXT    NOT NULL DEFAULT '',
    alias            TEXT    NOT NULL DEFAULT '',
    kind             TEXT    NOT NULL,
    state            TEXT    NOT NULL,
    value            TEXT    NOT NULL,
    value_expires_at BIGINT,
    must_revoke      BOOLEAN NOT NULL DEFAULT FALSE,
    attempts         BIGINT  NOT NULL DEFAULT 0,
    next_attempt_at  BIGINT,
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS credential_revocations_credential_idx
    ON credential_revocations (tenant_id, credential_id);

CREATE INDEX IF NOT EXISTS credential_revocations_holder_idx
    ON credential_revocations (tenant_id, holder_kind, holder_id);

CREATE INDEX IF NOT EXISTS credential_revocations_next_attempt_idx
    ON credential_revocations (next_attempt_at);

CREATE INDEX IF NOT EXISTS credential_revocations_must_revoke_idx
    ON credential_revocations (tenant_id, id) WHERE must_revoke = TRUE;

-- One row per deleted directory credential whose directory is still on disk.
CREATE TABLE IF NOT EXISTS credential_reclaims (
    tenant_id     TEXT   NOT NULL,
    credential_id TEXT   NOT NULL,
    recorded_at   BIGINT NOT NULL,
    PRIMARY KEY (tenant_id, credential_id)
);

-- The marker of the directory root. The key column takes the one value 1, so
-- the table holds at most one row; marker_written says whether the marker file
-- has been written.
CREATE TABLE IF NOT EXISTS credential_roots (
    singleton      BIGINT  NOT NULL CHECK (singleton = 1),
    marker         TEXT    NOT NULL,
    marker_written BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (singleton)
);

-- One row per authorization session. state_digest is the digest of the
-- callback state, never the state itself, and is NULL for a device flow, so
-- the unique index treats those rows as distinct from each other. The
-- authorization address carries the state and is not stored; user_code and
-- verification_url are what a device flow shows the user. A session is claimed
-- by a call that is completing it while claim_holder is set and claim_until is
-- in the future.
CREATE TABLE IF NOT EXISTS credential_auth_sessions (
    tenant_id         TEXT    NOT NULL,
    id                TEXT    NOT NULL,
    state_digest      TEXT,
    provider          TEXT    NOT NULL,
    flow              TEXT    NOT NULL CHECK (flow IN ('code', 'device')),
    owner_user        TEXT    NOT NULL DEFAULT '',
    name              TEXT    NOT NULL,
    description       TEXT    NOT NULL DEFAULT '',
    created_by        TEXT    NOT NULL DEFAULT '',
    scopes            TEXT    NOT NULL,
    unattended        BOOLEAN NOT NULL DEFAULT FALSE,
    new_id            TEXT    NOT NULL DEFAULT '',
    target_credential TEXT    NOT NULL DEFAULT '',
    verifier          TEXT    NOT NULL,
    device_code       TEXT    NOT NULL,
    user_code         TEXT    NOT NULL,
    verification_url  TEXT    NOT NULL DEFAULT '',
    status            TEXT    NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
    credential_id     TEXT    NOT NULL DEFAULT '',
    reason            TEXT    NOT NULL DEFAULT '',
    poll_interval     BIGINT  NOT NULL DEFAULT 0,
    last_polled_at    BIGINT,
    claim_holder      TEXT    NOT NULL DEFAULT '',
    claim_until       BIGINT,
    expires_at        BIGINT  NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS credential_auth_sessions_state_digest_idx
    ON credential_auth_sessions (tenant_id, state_digest);

CREATE INDEX IF NOT EXISTS credential_auth_sessions_expires_idx
    ON credential_auth_sessions (expires_at);
