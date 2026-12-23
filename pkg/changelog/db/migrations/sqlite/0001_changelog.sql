-- The change log: one counter row per stream, one row per entry, and one
-- position row per consumer and stream.
--
-- Every instant is milliseconds since the Unix epoch read from the database's
-- clock. Positions are assigned by incrementing the stream's counter row inside
-- the appending transaction; SQLite has one writer, so positions become visible
-- in commit order.
CREATE TABLE IF NOT EXISTS changelog_streams (
    stream TEXT    PRIMARY KEY,
    last   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS changelog_entries (
    stream    TEXT    NOT NULL,
    pos       INTEGER NOT NULL,
    kind      TEXT    NOT NULL,
    entry_key TEXT    NOT NULL,
    tenant    TEXT    NOT NULL,
    data      TEXT    NOT NULL,
    at_ms     INTEGER NOT NULL,
    PRIMARY KEY (stream, pos)
);

CREATE TABLE IF NOT EXISTS changelog_positions (
    consumer TEXT    NOT NULL,
    stream   TEXT    NOT NULL,
    pos      INTEGER NOT NULL,
    PRIMARY KEY (consumer, stream)
);
