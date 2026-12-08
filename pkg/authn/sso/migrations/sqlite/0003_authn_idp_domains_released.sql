-- A released tenant keeps its provider and claim rows until compliance deletion and no longer holds them.
-- SQLite has no ADD COLUMN IF NOT EXISTS.
ALTER TABLE authn_idps ADD COLUMN released_at TIMESTAMP NULL;
ALTER TABLE authn_idp_domains ADD COLUMN released_at TIMESTAMP NULL;
DROP INDEX IF EXISTS authn_idp_domains_verified;
CREATE UNIQUE INDEX IF NOT EXISTS authn_idp_domains_verified
    ON authn_idp_domains (domain) WHERE verified_at IS NOT NULL AND released_at IS NULL;
