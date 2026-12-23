package db

import (
	"fmt"

	"gorm.io/gorm"
)

func (r *store) Claim(tx *gorm.DB, consumer, stream string) (int64, error) {
	session, err := r.session(tx, true)
	if err != nil {
		return 0, err
	}
	if !r.streams.declared(stream) {
		return 0, unknownStream(stream)
	}
	if consumer == "" {
		return 0, fmt.Errorf("%s: Claim was handed an empty consumer for stream %q", ModuleName, stream)
	}
	if !validText(consumer) {
		return 0, fmt.Errorf("%s: Claim was handed a consumer for stream %q that is not valid UTF-8 or contains "+
			"a NUL byte", ModuleName, stream)
	}
	if err := session.Exec(r.sql.claimInsert, consumer, stream).Error; err != nil {
		return 0, fmt.Errorf("%s: claiming consumer %q on stream %q: %w", ModuleName, consumer, stream, err)
	}
	var pos int64
	if err := session.Raw(r.sql.claimRead, consumer, stream).Row().Scan(&pos); err != nil {
		return 0, fmt.Errorf("%s: reading the position of consumer %q on stream %q: %w", ModuleName, consumer,
			stream, err)
	}
	return pos, nil
}

func (r *store) Commit(tx *gorm.DB, consumer, stream string, pos int64) error {
	session, err := r.session(tx, true)
	if err != nil {
		return err
	}
	if !r.streams.declared(stream) {
		return unknownStream(stream)
	}
	if consumer == "" {
		return fmt.Errorf("%s: Commit was handed an empty consumer for stream %q", ModuleName, stream)
	}
	if !validText(consumer) {
		return fmt.Errorf("%s: Commit was handed a consumer for stream %q that is not valid UTF-8 or contains "+
			"a NUL byte", ModuleName, stream)
	}
	if pos < 0 {
		return fmt.Errorf("%s: Commit was handed position %d for consumer %q on stream %q, and a position "+
			"cannot be negative", ModuleName, pos, consumer, stream)
	}
	if err := session.Exec(r.sql.commit, consumer, stream, pos).Error; err != nil {
		return fmt.Errorf("%s: committing position %d for consumer %q on stream %q: %w", ModuleName, pos,
			consumer, stream, err)
	}
	return nil
}
