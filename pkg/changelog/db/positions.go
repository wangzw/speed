package db

import (
	"database/sql"
	"errors"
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
	if err := checkConsumer("Claim", stream, consumer); err != nil {
		return 0, err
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
	if err := checkConsumer("Commit", stream, consumer); err != nil {
		return err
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

func (r *store) Position(tx *gorm.DB, consumer, stream string) (int64, error) {
	session, err := r.session(tx, false)
	if err != nil {
		return 0, err
	}
	if !r.streams.declared(stream) {
		return 0, unknownStream(stream)
	}
	if err = checkConsumer("Position", stream, consumer); err != nil {
		return 0, err
	}
	var pos int64
	err = session.Raw(r.sql.position, consumer, stream).Row().Scan(&pos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("%s: reading the position of consumer %q on stream %q: %w", ModuleName, consumer,
			stream, err)
	}
	return pos, nil
}

func checkConsumer(method, stream, consumer string) error {
	if consumer == "" {
		return fmt.Errorf("%s: %s was handed an empty consumer for stream %q", ModuleName, method, stream)
	}
	if !validText(consumer) {
		return fmt.Errorf("%s: %s was handed a consumer for stream %q that is not valid UTF-8 or contains "+
			"a NUL byte", ModuleName, method, stream)
	}
	return nil
}
