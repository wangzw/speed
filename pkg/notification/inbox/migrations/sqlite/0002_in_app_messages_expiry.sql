-- The partial index serves the purge, which selects rows whose expires_at is set and no later than the cutoff; rows without an expiry are never purged.
CREATE INDEX IF NOT EXISTS in_app_messages_expires_idx ON in_app_messages (expires_at) WHERE expires_at IS NOT NULL;
