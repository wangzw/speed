-- The change log: one counter row per stream, one row per entry, and one
-- position row per consumer and stream.
--
-- Every instant is milliseconds since the Unix epoch read from the database's
-- clock, so replicas whose own clocks differ agree on the retention cut-off.
-- Positions are assigned by incrementing the stream's counter row inside the
-- appending transaction; the row lock is held until that transaction ends, so
-- positions become visible in commit order.
CREATE TABLE IF NOT EXISTS changelog_streams (
    stream TEXT   PRIMARY KEY,
    last   BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS changelog_entries (
    stream    TEXT   NOT NULL,
    pos       BIGINT NOT NULL,
    kind      TEXT   NOT NULL,
    entry_key TEXT   NOT NULL,
    tenant    TEXT   NOT NULL,
    data      TEXT   NOT NULL,
    at_ms     BIGINT NOT NULL,
    PRIMARY KEY (stream, pos)
);

CREATE TABLE IF NOT EXISTS changelog_positions (
    consumer TEXT   NOT NULL,
    stream   TEXT   NOT NULL,
    pos      BIGINT NOT NULL,
    PRIMARY KEY (consumer, stream)
);
