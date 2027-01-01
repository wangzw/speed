package db

import (
	"fmt"

	"github.com/vislake/speed/pkg/db"
)

const (
	streamsTable   = "changelog_streams"
	entriesTable   = "changelog_entries"
	positionsTable = "changelog_positions"
	notifyChannel  = "speed_changelog"
	sweepBatchSize = 1000

	// entryColumns selects an entry's columns in the order scanEntries reads them.
	entryColumns = `SELECT pos, kind, entry_key, tenant, data, at_ms FROM ` + entriesTable
)

// statements is the SQL one dialect runs, written once for each engine the
// database capability delivers. Every statement is raw SQL so it bypasses the
// tenant filter and the audit capture; every instant comes from the database's
// own clock.
type statements struct {
	// appendCounter allocates and returns the stream's next position. Argument:
	// stream.
	appendCounter string
	// appendEntry writes one entry. Arguments: stream, position, kind, key,
	// tenant, data; the instant is the database's clock.
	appendEntry string
	// startLock inserts the stream's counter at 0 when missing or writes its
	// last value back unchanged, and returns it, taking the row lock an append
	// takes on PostgreSQL and the write lock on SQLite. Argument: stream.
	startLock string
	// startSet sets the stream's counter to a start position. Arguments: after,
	// stream.
	startSet string
	// notify signals listeners on PostgreSQL inside the appending transaction.
	// Argument: stream. Empty on SQLite, which wakes through the watcher.
	notify string
	// latest reads the stream's highest visible position. Argument: stream.
	latest string
	// floor reads the lowest position still kept for the stream. Arguments:
	// stream, stream.
	floor string
	// readEntries reads up to a limit of entries after a position. Arguments:
	// stream, after, limit.
	readEntries string
	// readEntriesByKey reads up to a limit of entries with one key after a
	// position, oldest first. Arguments: stream, key, after, limit.
	readEntriesByKey string
	// readNewestByKey reads up to a limit of entries with one key, newest
	// first. Arguments: stream, key, limit.
	readNewestByKey string
	// claimInsert creates a consumer's row at 0 when it is missing. Arguments:
	// consumer, stream.
	claimInsert string
	// claimRead reads and locks the consumer's row on PostgreSQL. Arguments:
	// consumer, stream.
	claimRead string
	// position reads the consumer's row without locking it. Arguments:
	// consumer, stream.
	position string
	// commit upserts the consumer's position. Arguments: consumer, stream, pos.
	commit string
	// counters reads every stream's highest committed position.
	counters string
	// sweepBoundary reads the position below which entries are older than the
	// stream's retention. Arguments: stream, retention in milliseconds, stream.
	sweepBoundary string
	// sweepDelete deletes up to sweepBatchSize entries of the stream below a
	// boundary position. Arguments: stream, boundary, stream, boundary.
	sweepDelete string
}

func statementsFor(dialect db.Dialect) (statements, error) {
	switch dialect {
	case db.Postgres:
		// clock_timestamp() moves within a transaction, so an append's instant is
		// the moment the entry is written; FOR UPDATE holds the consumer's row
		// lock until the reader's transaction ends.
		return build(`CAST(EXTRACT(EPOCH FROM clock_timestamp()) * 1000 AS BIGINT)`, " FOR UPDATE",
			`SELECT pg_notify('`+notifyChannel+`', ?)`), nil
	case db.SQLite:
		// SQLite runs one writer at a time, so no row lock is needed; 'now'
		// reads one instant throughout the statement.
		return build(`CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)`, "", ""), nil
	default:
		return statements{}, fmt.Errorf("no statements are written for the %q dialect; this module "+
			"supports the dialects the database capability delivers, %s and %s", dialect, db.Postgres, db.SQLite)
	}
}

func build(now, lock, notify string) statements {
	return statements{
		appendCounter: `INSERT INTO ` + streamsTable + ` (stream, last) VALUES (?, 1) ` +
			`ON CONFLICT (stream) DO UPDATE SET last = ` + streamsTable + `.last + 1 RETURNING last`,
		appendEntry: `INSERT INTO ` + entriesTable + ` (stream, pos, kind, entry_key, tenant, data, at_ms) ` +
			`VALUES (?, ?, ?, ?, ?, ?, ` + now + `)`,
		startLock: `INSERT INTO ` + streamsTable + ` (stream, last) VALUES (?, 0) ` +
			`ON CONFLICT (stream) DO UPDATE SET last = ` + streamsTable + `.last RETURNING last`,
		startSet:         `UPDATE ` + streamsTable + ` SET last = ? WHERE stream = ?`,
		notify:           notify,
		latest:           `SELECT last FROM ` + streamsTable + ` WHERE stream = ?`,
		floor:            `SELECT COALESCE((SELECT MIN(pos) FROM ` + entriesTable + ` WHERE stream = ?), ` + `COALESCE((SELECT last FROM ` + streamsTable + ` WHERE stream = ?), 0) + 1)`,
		readEntries:      entryColumns + ` WHERE stream = ? AND pos > ? ORDER BY pos ASC LIMIT ?`,
		readEntriesByKey: entryColumns + ` WHERE stream = ? AND entry_key = ? AND pos > ? ORDER BY pos ASC LIMIT ?`,
		readNewestByKey:  entryColumns + ` WHERE stream = ? AND entry_key = ? ORDER BY pos DESC LIMIT ?`,
		claimInsert:      `INSERT INTO ` + positionsTable + ` (consumer, stream, pos) VALUES (?, ?, 0) ON CONFLICT (consumer, stream) DO NOTHING`,
		claimRead:        `SELECT pos FROM ` + positionsTable + ` WHERE consumer = ? AND stream = ?` + lock,
		position:         `SELECT pos FROM ` + positionsTable + ` WHERE consumer = ? AND stream = ?`,
		commit:           `INSERT INTO ` + positionsTable + ` (consumer, stream, pos) VALUES (?, ?, ?) ON CONFLICT (consumer, stream) DO UPDATE SET pos = excluded.pos`,
		counters:         `SELECT stream, last FROM ` + streamsTable,
		sweepBoundary:    `SELECT COALESCE((SELECT MIN(pos) FROM ` + entriesTable + ` WHERE stream = ? AND at_ms >= ` + now + ` - ?), ` + `(SELECT last FROM ` + streamsTable + ` WHERE stream = ?) + 1, 1)`,
		sweepDelete:      `DELETE FROM ` + entriesTable + ` WHERE stream = ? AND pos < ? AND pos IN (SELECT pos FROM ` + entriesTable + ` WHERE stream = ? AND pos < ? ORDER BY pos LIMIT ` + fmt.Sprint(sweepBatchSize) + `)`,
	}
}
