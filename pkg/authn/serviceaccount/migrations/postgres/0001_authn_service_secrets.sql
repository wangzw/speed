-- Service-account secrets. Only the SHA-256 digest of a secret is stored, and the
-- secret value itself is handed out once when issued and never kept here.
--
-- The table has no foreign key. This module's AccountDeleted hook removes an
-- account's rows after the account commits, and the authn.account.deleted event
-- compensates when the hook does not finish. Every time is stored in UTC.

CREATE TABLE authn_service_secrets (
    id           TEXT        NOT NULL PRIMARY KEY,
    account_id   TEXT        NOT NULL,
    secret_hash  TEXT        NOT NULL UNIQUE,
    label        TEXT        NOT NULL DEFAULT '',
    issued_by    TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NULL,
    revoked_at   TIMESTAMPTZ NULL,
    last_used_at TIMESTAMPTZ NULL
);

CREATE INDEX authn_service_secrets_account ON authn_service_secrets (account_id);
