-- Workload sessions: one row per token exchange, with an absolute period and no
-- idle period. SQLite cannot drop a table constraint in place, so the table is
-- rebuilt with the kind check and the per-kind row check widened. Rows, their
-- unique constraints and the lookup indexes are carried over as they are.
--
-- No data migration is done: a workload row has expires_at set and
-- idle_expires_at empty, which the widened checks admit.

CREATE TABLE authn_sessions_workload (
    id               TEXT        NOT NULL PRIMARY KEY,
    token_hash       TEXT        NULL UNIQUE,
    account_id       TEXT        NOT NULL,
    kind             TEXT        NOT NULL CHECK (kind IN ('browser', 'token', 'service', 'workload')),
    credential_id    TEXT        NULL UNIQUE,
    impersonation_id TEXT        NULL,
    data             TEXT        NOT NULL CHECK (length(data) <= 8192),
    client_ip        TEXT        NOT NULL DEFAULT '',
    user_agent       TEXT        NOT NULL DEFAULT '' CHECK (length(user_agent) <= 200),
    created_at       DATETIME    NOT NULL,
    last_seen_at     DATETIME    NOT NULL,
    idle_expires_at  DATETIME    NULL,
    expires_at       DATETIME    NULL,
    revoked_at       DATETIME    NULL,
    revoke_reason    TEXT        NULL,
    CHECK ((kind = 'browser' AND idle_expires_at IS NOT NULL AND expires_at IS NOT NULL)
        OR (kind = 'token'   AND idle_expires_at IS NULL     AND expires_at IS NOT NULL)
        OR (kind = 'service' AND idle_expires_at IS NULL)
        OR (kind = 'workload' AND idle_expires_at IS NULL AND expires_at IS NOT NULL))
);

INSERT INTO authn_sessions_workload (id, token_hash, account_id, kind, credential_id, impersonation_id,
    data, client_ip, user_agent, created_at, last_seen_at, idle_expires_at, expires_at, revoked_at, revoke_reason)
    SELECT id, token_hash, account_id, kind, credential_id, impersonation_id,
        data, client_ip, user_agent, created_at, last_seen_at, idle_expires_at, expires_at, revoked_at, revoke_reason
    FROM authn_sessions;

DROP TABLE authn_sessions;

ALTER TABLE authn_sessions_workload RENAME TO authn_sessions;

CREATE INDEX IF NOT EXISTS authn_sessions_account ON authn_sessions (account_id, revoked_at);
CREATE INDEX IF NOT EXISTS authn_sessions_expires ON authn_sessions (expires_at);
