package manager

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"log/slog"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/credential/internal/nofollow"
)

const (
	// rootMarkerFile is the file directly under directory-root that holds the
	// root's marker.
	rootMarkerFile = ".credential-root"
	// rootMarkerMode is the permission of the marker file.
	rootMarkerMode fs.FileMode = 0o600
	// rootMarkerLimit bounds how much of the marker file is read; the marker is
	// far shorter, so a longer file cannot be it.
	rootMarkerLimit = 256
)

// The reasons a root is judged not mounted. They are the cause field of the log
// line and carry nothing a path or an error text would.
const (
	rootCauseUnsupported = "unsupported"
	rootCauseUnreadable  = "root-unreadable"
	rootCauseMissing     = "marker-missing"
	rootCauseMismatch    = "marker-mismatch"
	rootCauseUnwritable  = "marker-unwritable"
	rootCauseDatabase    = "database"
)

// rootVerdict is the last judgement of a rootGuard.
type rootVerdict int

const (
	rootVerdictUnknown rootVerdict = iota
	rootVerdictMounted
	rootVerdictUnmounted
)

// rootGuard judges whether directory-root is mounted: the root holds the
// marker file whose content is the marker in credential_roots. A guard keeps
// only the last verdict, so that the log line is written when the verdict
// changes and not at every judgement.
type rootGuard struct {
	m *manager

	mu   sync.Mutex
	last rootVerdict
}

func newRootGuard(m *manager) *rootGuard { return &rootGuard{m: m} }

// ensure judges the root afresh and reports whether it is mounted. When the
// table has no row it inserts one with a new marker, and when the row says the
// marker file is not written it writes the file and records that; a root that
// cannot be read, or a database that cannot be read, is not mounted and
// changes no row.
func (g *rootGuard) ensure(ctx context.Context) bool {
	if g.m.cfg.directoryRoot == "" {
		return false
	}
	cause := g.judge(ctx)
	if ctx.Err() != nil {
		return false
	}
	g.record(cause)
	return cause == ""
}

// judge returns the reason the root is not mounted, or "" when it is.
func (g *rootGuard) judge(ctx context.Context) string {
	root, err := nofollow.Open(g.m.cfg.directoryRoot)
	switch {
	case errors.Is(err, nofollow.ErrUnsupported):
		return rootCauseUnsupported
	case err != nil:
		return rootCauseUnreadable
	}
	defer func() { _ = root.Close() }()

	row, err := g.row(ctx)
	if err != nil {
		return rootCauseDatabase
	}
	if !row.MarkerWritten {
		if err = root.WriteFile(rootMarkerFile, rootMarkerMode, []byte(row.Marker)); err != nil {
			return rootCauseUnwritable
		}
		if err = g.markWritten(ctx, row.Marker); err != nil {
			return rootCauseDatabase
		}
		return ""
	}
	content, err := root.ReadFile(rootMarkerFile, rootMarkerLimit)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return rootCauseMissing
	case err != nil:
		return rootCauseUnreadable
	case string(content) != row.Marker:
		return rootCauseMismatch
	}
	return ""
}

// row returns the one row of credential_roots. A table without one gets a row
// with a new marker; when another replica inserts first, the insert does
// nothing and the row read back is that replica's.
func (g *rootGuard) row(ctx context.Context) (rootRow, error) {
	var rows []rootRow
	find := func(db *gorm.DB) error {
		return db.Where("singleton = ?", rootSingletonValue).Limit(1).Find(&rows).Error
	}
	if err := find(g.m.db.WithContext(ctx)); err != nil {
		return rootRow{}, err
	}
	if len(rows) == 0 {
		fresh := newRootRow(rand.Text())
		err := g.m.transact(ctx, func(tx *gorm.DB) error {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&fresh).Error; err != nil {
				return err
			}
			return find(tx)
		})
		if err != nil {
			return rootRow{}, err
		}
	}
	if len(rows) != 1 {
		return rootRow{}, errors.New("credential.manager: the root table holds no row after an insert")
	}
	return rows[0], nil
}

// markWritten records that the marker file was written. Updating a row that
// another replica already set changes nothing.
func (g *rootGuard) markWritten(ctx context.Context, marker string) error {
	return g.m.transact(ctx, func(tx *gorm.DB) error {
		return tx.Model(&rootRow{}).
			Where("singleton = ? AND marker = ? AND marker_written = ?", rootSingletonValue, marker, false).
			Update("marker_written", true).Error
	})
}

// record keeps the verdict and logs a change of it: a Warn when a root judged
// mounted is not, an Info when a root judged not mounted is again. A first
// verdict of not mounted writes nothing.
func (g *rootGuard) record(cause string) {
	verdict := rootVerdictMounted
	if cause != "" {
		verdict = rootVerdictUnmounted
	}
	g.mu.Lock()
	previous := g.last
	g.last = verdict
	g.mu.Unlock()
	switch {
	case verdict == rootVerdictUnmounted && previous == rootVerdictMounted:
		g.m.logger.Warn("credential.manager: the directory root is not mounted",
			slog.String("missing", "directory-root marker"), slog.String("cause", cause))
	case verdict == rootVerdictMounted && previous == rootVerdictUnmounted:
		g.m.logger.Info("credential.manager: the directory root is mounted again")
	}
}
