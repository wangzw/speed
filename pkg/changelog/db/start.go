package db

import (
	"fmt"
	"math"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
)

func (r *store) StartAfter(tx *gorm.DB, stream string, after int64) error {
	session, err := r.session(tx, true)
	if err != nil {
		return err
	}
	if !r.streams.declared(stream) {
		return unknownStream(stream)
	}
	if after < 0 || after == math.MaxInt64 {
		return fmt.Errorf("%s: StartAfter was handed %d for stream %q, and a start position must be "+
			"non-negative and below math.MaxInt64", ModuleName, after, stream)
	}
	var last int64
	if err := session.Raw(r.sql.startLock, stream).Row().Scan(&last); err != nil {
		return fmt.Errorf("%s: locking the counter of stream %q: %w", ModuleName, stream, err)
	}
	if last == after {
		return nil
	}
	if last != 0 {
		return fmt.Errorf("%w: StartAfter was handed %d for stream %q, whose last position is %d",
			changelog.ErrStarted, after, stream, last)
	}
	if err := session.Exec(r.sql.startSet, after, stream).Error; err != nil {
		return fmt.Errorf("%s: setting the start of stream %q to %d: %w", ModuleName, stream, after, err)
	}
	return nil
}
