package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	speeddb "github.com/vislake/speed/pkg/db"
)

const (
	maxReadLimit    = 1000
	emptyData       = "{}"
	appendSavepoint = "changelog_append"
)

func (r *store) Append(tx *gorm.DB, stream string, rec changelog.Record) (int64, error) {
	session, err := r.session(tx, true)
	if err != nil {
		return 0, err
	}
	if !r.streams.declared(stream) {
		return 0, unknownStream(stream)
	}
	if textErr := validateRecordText(stream, rec); textErr != nil {
		return 0, textErr
	}
	data, err := recordData(stream, rec.Kind, rec.Data)
	if err != nil {
		return 0, err
	}
	savepoint := r.dialect == speeddb.SQLite
	if savepoint {
		if err := session.Exec("SAVEPOINT " + appendSavepoint).Error; err != nil {
			return 0, fmt.Errorf("%s: opening the append savepoint of stream %q: %w", ModuleName, stream, err)
		}
	}
	rollback := func(cause error) error {
		if !savepoint {
			return cause
		}
		if rbErr := session.Exec("ROLLBACK TO SAVEPOINT " + appendSavepoint).Error; rbErr != nil {
			return fmt.Errorf("%w; rolling the append savepoint back also failed: %w", cause, rbErr)
		}
		if relErr := session.Exec("RELEASE SAVEPOINT " + appendSavepoint).Error; relErr != nil {
			return fmt.Errorf("%w; releasing the append savepoint also failed: %w", cause, relErr)
		}
		return cause
	}
	var pos int64
	if err := session.Raw(r.sql.appendCounter, stream).Row().Scan(&pos); err != nil {
		return 0, rollback(fmt.Errorf("%s: allocating the next position of stream %q: %w", ModuleName, stream, err))
	}
	if err := session.Exec(r.sql.appendEntry, stream, pos, rec.Kind, rec.Key, rec.Tenant,
		string(data)).Error; err != nil {
		return 0, rollback(fmt.Errorf("%s: writing position %d of stream %q: %w", ModuleName, pos, stream, err))
	}
	if r.sql.notify != "" {
		if err := session.Exec(r.sql.notify, stream).Error; err != nil {
			return 0, rollback(fmt.Errorf("%s: notifying listeners of stream %q: %w", ModuleName, stream, err))
		}
	}
	if savepoint {
		if err := session.Exec("RELEASE SAVEPOINT " + appendSavepoint).Error; err != nil {
			return 0, rollback(fmt.Errorf("%s: releasing the append savepoint of stream %q: %w",
				ModuleName, stream, err))
		}
	}
	if r.watch != nil {
		r.watch.enqueue(stream, pos, time.Now(), tx.Statement.ConnPool)
	}
	return pos, nil
}

func (r *store) Read(tx *gorm.DB, stream string, after int64, limit int) (changelog.Page, error) {
	session, err := r.session(tx, false)
	if err != nil {
		return changelog.Page{}, err
	}
	if !r.streams.declared(stream) {
		return changelog.Page{}, unknownStream(stream)
	}
	limit, err = pageLimit("Read", stream, limit)
	if err != nil {
		return changelog.Page{}, err
	}
	if after < 0 {
		after = 0
	}
	floor, err := r.readFloor(session, stream)
	if err != nil {
		return changelog.Page{}, err
	}
	if after < floor-1 {
		return beforeFloor("Read", stream, after, floor)
	}
	if r.beforeReadEntries != nil {
		r.beforeReadEntries()
	}
	entries, more, err := r.readEntries(session, stream, after, limit)
	if err != nil {
		return changelog.Page{}, err
	}
	if len(entries) > 0 && entries[0].Position != after+1 {
		current, ferr := r.readFloor(session, stream)
		if ferr != nil {
			return changelog.Page{}, ferr
		}
		return beforeFloor("Read", stream, after, current)
	}
	next := after
	if len(entries) > 0 {
		next = entries[len(entries)-1].Position
	}
	return changelog.Page{Entries: entries, Next: next, More: more, Floor: floor}, nil
}

func (r *store) Latest(tx *gorm.DB, stream string) (int64, error) {
	session, err := r.session(tx, false)
	if err != nil {
		return 0, err
	}
	if !r.streams.declared(stream) {
		return 0, unknownStream(stream)
	}
	var last int64
	err = session.Raw(r.sql.latest, stream).Row().Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("%s: reading the latest position of stream %q: %w", ModuleName, stream, err)
	}
	return last, nil
}

func (r *store) Changed(stream string) <-chan struct{} {
	if !r.streams.declared(stream) {
		return closedSignal
	}
	return r.sig.changed(stream)
}

// session checks the handle a method was handed and returns a clean session on
// the same connection and context. requireTransaction demands a transaction
// session for the methods that write, Append, StartAfter, Claim and Commit;
// every method that only reads accepts a handle or a derived session outside
// one.
func (r *store) session(tx *gorm.DB, requireTransaction bool) (*gorm.DB, error) {
	if tx == nil || tx.Statement == nil {
		return nil, fmt.Errorf("%w: %s was handed no session, and a session has to name the database the "+
			"database capability delivered", changelog.ErrNoTransaction, ModuleName)
	}
	if requireTransaction {
		committer, ok := tx.Statement.ConnPool.(gorm.TxCommitter)
		if !ok || committer == nil || isNilPointer(committer) {
			return nil, fmt.Errorf("%w: %s was handed a session outside a transaction; call it on the session "+
				"the transaction hands its closure", changelog.ErrNoTransaction, ModuleName)
		}
	}
	if pool := speeddb.PoolOf(tx); pool != speeddb.PoolOf(r.handle) {
		return nil, fmt.Errorf("%w: %s writes the change log of the database the database capability "+
			"delivered, and this session was opened on another connection pool", changelog.ErrOtherDatabase,
			ModuleName)
	}
	ctx := tx.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return tx.Session(&gorm.Session{NewDB: true, Context: ctx}), nil
}

func unknownStream(stream string) error {
	return fmt.Errorf("%w: stream %q is not declared in this assembly", changelog.ErrUnknownStream, stream)
}

func validateRecordText(stream string, rec changelog.Record) error {
	for _, field := range []struct {
		name  string
		value string
	}{
		{"Kind", rec.Kind},
		{"Key", rec.Key},
		{"Tenant", rec.Tenant},
	} {
		if !validText(field.value) {
			return fmt.Errorf("%s: the record appended to stream %q carries a %s that is not valid UTF-8 or "+
				"contains a NUL byte", ModuleName, stream, field.name)
		}
	}
	if len(rec.Key) > maxKeyBytes {
		return fmt.Errorf("%s: the record appended to stream %q carries a Key of %d bytes, over the %d-byte "+
			"limit", ModuleName, stream, len(rec.Key), maxKeyBytes)
	}
	return nil
}

func validText(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0
}

func recordData(stream, kind string, data json.RawMessage) ([]byte, error) {
	if len(data) == 0 {
		return []byte(emptyData), nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, fmt.Errorf("%s: the record appended to stream %q with kind %q does not carry a JSON "+
			"object as Data", ModuleName, stream, kind)
	}
	return []byte(data), nil
}

func (r *store) readFloor(session *gorm.DB, stream string) (int64, error) {
	var floor int64
	if err := session.Raw(r.sql.floor, stream, stream).Row().Scan(&floor); err != nil {
		return 0, fmt.Errorf("%s: reading the floor of stream %q: %w", ModuleName, stream, err)
	}
	return floor, nil
}

func pageLimit(method, stream string, limit int) (int, error) {
	if limit < 1 {
		return 0, fmt.Errorf("%s: %s was handed limit %d for stream %q, and a limit is at least 1", ModuleName,
			method, limit, stream)
	}
	return min(limit, maxReadLimit), nil
}

func (r *store) readEntries(session *gorm.DB, stream string, after int64, limit int) ([]changelog.Entry, bool, error) {
	entries, err := scanEntries(session, stream, fmt.Sprintf("after position %d", after), limit+1,
		r.sql.readEntries, stream, after, limit+1)
	if err != nil {
		return nil, false, err
	}
	entries, more := cutPage(entries, limit)
	return entries, more, nil
}

func cutPage(entries []changelog.Entry, limit int) ([]changelog.Entry, bool) {
	if len(entries) > limit {
		return entries[:limit], true
	}
	return entries, false
}

func scanEntries(session *gorm.DB, stream, what string, capacity int, query string, args ...any,
) ([]changelog.Entry, error) {
	rows, err := session.Raw(query, args...).Rows()
	if err != nil {
		return nil, fmt.Errorf("%s: reading stream %q %s: %w", ModuleName, stream, what, err)
	}
	defer func() { _ = rows.Close() }()
	entries := make([]changelog.Entry, 0, capacity)
	for rows.Next() {
		var (
			entry changelog.Entry
			data  string
			atMS  int64
		)
		if err := rows.Scan(&entry.Position, &entry.Kind, &entry.Key, &entry.Tenant, &data, &atMS); err != nil {
			return nil, fmt.Errorf("%s: reading an entry of stream %q: %w", ModuleName, stream, err)
		}
		entry.Stream = stream
		entry.Data = json.RawMessage(data)
		entry.At = time.UnixMilli(atMS).UTC()
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: reading stream %q %s: %w", ModuleName, stream, what, err)
	}
	return entries, nil
}

func beforeFloor(method, stream string, after, floor int64) (changelog.Page, error) {
	return changelog.Page{Floor: floor}, fmt.Errorf("%w: %s of stream %q asked for entries after position "+
		"%d, and the lowest position still kept is %d", changelog.ErrBeforeFloor, method, stream, after, floor)
}

func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}
