-- The reads by key: ReadByKey scans one key's entries of a stream after a
-- position in position order, and NewestByKey scans them from the newest back,
-- both as a range of this index rather than of the whole stream.
CREATE INDEX IF NOT EXISTS changelog_entries_key ON changelog_entries (stream, entry_key, pos);
