package db

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
)

func (r *store) ReadByKey(tx *gorm.DB, stream, key string, after int64, limit int) (changelog.Page, error) {
	session, limit, err := r.keyReadSession(tx, "ReadByKey", stream, key, limit)
	if err != nil {
		return changelog.Page{}, err
	}
	after = max(after, 0)
	floor, err := r.readFloor(session, stream)
	if err != nil {
		return changelog.Page{}, err
	}
	if after < floor-1 {
		return beforeFloor("ReadByKey", stream, after, floor)
	}
	if r.beforeReadEntries != nil {
		r.beforeReadEntries()
	}
	entries, err := scanEntries(session, stream, fmt.Sprintf("by key after position %d", after), limit+1,
		r.sql.readEntriesByKey, stream, key, after, limit+1)
	if err != nil {
		return changelog.Page{}, err
	}
	floor, err = r.readFloor(session, stream)
	if err != nil {
		return changelog.Page{}, err
	}
	if after < floor-1 {
		return beforeFloor("ReadByKey", stream, after, floor)
	}
	entries, more := cutPage(entries, limit)
	next := after
	if len(entries) > 0 {
		next = entries[len(entries)-1].Position
	}
	return changelog.Page{Entries: entries, Next: next, More: more, Floor: floor}, nil
}

func (r *store) NewestByKey(tx *gorm.DB, stream, key string, limit int) ([]changelog.Entry, error) {
	session, limit, err := r.keyReadSession(tx, "NewestByKey", stream, key, limit)
	if err != nil {
		return nil, err
	}
	return scanEntries(session, stream, "by key from the newest entry", limit, r.sql.readNewestByKey, stream,
		key, limit)
}

// keyReadSession runs the checks ReadByKey and NewestByKey make before any statement and returns
// the session and the capped limit.
func (r *store) keyReadSession(tx *gorm.DB, method, stream, key string, limit int) (*gorm.DB, int, error) {
	session, err := r.session(tx, false)
	if err != nil {
		return nil, 0, err
	}
	if !r.streams.declared(stream) {
		return nil, 0, unknownStream(stream)
	}
	limit, err = pageLimit(method, stream, limit)
	if err != nil {
		return nil, 0, err
	}
	if !validText(key) {
		return nil, 0, fmt.Errorf("%s: %s was handed a key for stream %q that is not valid UTF-8 or contains "+
			"a NUL byte", ModuleName, method, stream)
	}
	if len(key) > maxKeyBytes {
		return nil, 0, fmt.Errorf("%s: %s was handed a key of %d bytes for stream %q, over the %d-byte limit",
			ModuleName, method, len(key), stream, maxKeyBytes)
	}
	return session, limit, nil
}
