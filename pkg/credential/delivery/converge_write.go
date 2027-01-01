package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
)

// reasonPlaceFailed marks a directory the environment could not take.
const reasonPlaceFailed = "place-failed"

// The outcome labels of the credential.deliveries counter. Its form label is
// formFile for a file row and formHelper for a helper program, conf file or
// signing socket row.
const (
	outcomeWritten  = "written"
	outcomeRemoved  = "removed"
	outcomeFailed   = "failed"
	outcomeCanceled = "canceled"
)

// writeState is what step 5 has found so far.
type writeState struct {
	// incomplete is set once a row or a directory is left out of line.
	incomplete bool
	// failed counts the rows and directories that could not be written, and
	// failure describes the first.
	failed  int
	failure error
	// heldConfs names the conf files whose helper program was to be removed
	// and may still be there; step 5 leaves them for the next convergence.
	heldConfs map[string]bool
}

func (s *writeState) fail(cause error) {
	s.failed++
	if s.failure == nil {
		s.failure = cause
	}
}

// err describes the failures; nil when there were none.
func (s *writeState) err() error {
	if s.failed == 0 {
		return nil
	}
	return fmt.Errorf("%d deliveries failed, the first: %w", s.failed, s.failure)
}

// callVerdict is what a carrier call that did not succeed means for the rest
// of step 5.
type callVerdict int

const (
	// verdictFailed: the thing could not be written; record and report it,
	// then go on.
	verdictFailed callVerdict = iota
	// verdictUnsure: the call was cut short, so whether it took effect is
	// unknown; go on.
	verdictUnsure
	// verdictStop: the environment cannot be written now; stop step 5 without
	// a failure.
	verdictStop
)

// writeRows takes step 5 and, when everything is then in line, step 6. A
// carrier that answers ErrNotRunning or ErrBusy stops it without an error; one
// that answers ErrGone stops it with an error wrapping ErrGone. Any other
// failure is recorded and reported, the rest is still tried, and the failures
// are answered at the end.
func (e *convergeEngine) writeRows(ctx context.Context, c *convergence) error {
	var st writeState
	desired := make(map[rowKey]desiredRow, len(c.desired))
	for _, want := range c.desired {
		desired[rowKey{want.class, want.path}] = want
		st.incomplete = st.incomplete || want.deferred
	}
	rows, err := e.deliveryRows(ctx, c)
	if err != nil {
		return err
	}
	if err = e.reportDeferred(ctx, c, rows, &st); err != nil {
		return err
	}
	stopped, err := e.writeEach(ctx, c, desired, rows, &st)
	if err == nil && !stopped {
		stopped, err = e.placeDirs(ctx, c, &st)
	}
	if err != nil {
		return err
	}
	if !stopped && !st.incomplete && st.failed == 0 && c.settled() {
		if err = e.finish(ctx, c); err != nil {
			return err
		}
	}
	return st.err()
}

// deliveryRows reads the delivery rows of c's environment in the order step 5
// takes them: the rows whose thing should no longer exist first, in
// removalOrder, then the others by class and path.
func (e *convergeEngine) deliveryRows(ctx context.Context, c *convergence) ([]deliveryRow, error) {
	var rows []deliveryRow
	err := e.inLease(ctx, c, func(tx *gorm.DB) error {
		if err := tx.Where("tenant_id = ? AND kind = ? AND id = ?", c.tenantID, c.env.Kind, c.env.ID).
			Order("class, path").Find(&rows).Error; err != nil {
			return fmt.Errorf("credential.delivery: reading the deliveries of %s:%s: %w", c.env.Kind, c.env.ID, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b deliveryRow) int {
		return cmp.Compare(stepStage(a), stepStage(b))
	})
	return rows, nil
}

// stepStage is where step 5 takes r: a row whose thing should no longer exist
// at its removalStage, every other row after all of those.
func stepStage(r deliveryRow) int {
	if r.DesiredDigest != "" {
		return len(removalOrder)
	}
	return removalStage(r.Class)
}

// writeEach brings in line every row that is not. A row whose desired row is
// deferred is left alone, and so is a row whose content is not at hand: the
// certain row of an item that keeps its current state. The conf file of a
// helper program whose removal did not succeed in this step is left too. A
// row that should not exist, holds nothing and is certain is deleted without
// a carrier call; one that should exist and is already in line counts as
// delivered and loses its reason and its report mark.
func (e *convergeEngine) writeEach(ctx context.Context, c *convergence, desired map[rowKey]desiredRow, rows []deliveryRow, st *writeState) (bool, error) {
	for _, have := range rows {
		want, named := desired[rowKey{have.Class, have.Path}]
		switch {
		case named && want.deferred:
			continue
		case have.Class == classConf && st.heldConfs[have.Path]:
			st.incomplete = true
			continue
		case have.DesiredDigest == have.WrittenDigest && !have.Uncertain && !have.Writing:
			if err := e.settleRow(ctx, c, have); err != nil {
				return false, err
			}
			continue
		case have.DesiredDigest != "" && (!named || want.digest != have.DesiredDigest):
			st.incomplete = true
			continue
		}
		stopped, err := e.writeRow(ctx, c, have, want, st)
		if err != nil || stopped {
			return stopped, err
		}
	}
	return false, nil
}

// settleRow finishes with have, which is in line: it is deleted when it should
// not exist, and otherwise clears what is left of an earlier failure or
// deferral.
func (e *convergeEngine) settleRow(ctx context.Context, c *convergence, have deliveryRow) error {
	switch {
	case have.DesiredDigest == "":
		return e.inLease(ctx, c, func(tx *gorm.DB) error { return e.deleteRow(tx, c, have) })
	case have.Reason != "" || have.FailureNotified:
		return e.inLease(ctx, c, func(tx *gorm.DB) error {
			return e.updateRow(tx, c, have, map[string]any{"reason": "", "failure_notified": false})
		})
	}
	return nil
}

// writeRow marks have as being written, makes the carrier call that brings it
// in line and records how the call ended.
func (e *convergeEngine) writeRow(ctx context.Context, c *convergence, have deliveryRow, want desiredRow, st *writeState) (bool, error) {
	if err := e.inLease(ctx, c, func(tx *gorm.DB) error {
		return e.updateRow(tx, c, have, map[string]any{"writing": true})
	}); err != nil {
		return false, err
	}
	removing := have.DesiredDigest == ""
	shape, outcome := formHelper, outcomeWritten
	if have.Class == classFile {
		shape = formFile
	}
	if removing {
		outcome = outcomeRemoved
	}
	if socketMoves(have, want) {
		cut, callErr := e.carrierCall(ctx, c, func(callCtx context.Context) error {
			return c.carrier.RemoveSocket(callCtx, c.env.ID, HelperTarget{Path: have.Path, Socket: have.Socket})
		})
		if callErr != nil {
			return e.callFailed(ctx, c, have, shape, cut, callErr, st)
		}
		e.d.recordDelivery(ctx, c.env.Kind, string(shape), outcomeRemoved)
	}
	cut, callErr := e.carrierCall(ctx, c, func(callCtx context.Context) error {
		switch {
		case have.Class == classSocket && removing:
			return c.carrier.RemoveSocket(callCtx, c.env.ID, HelperTarget{Path: have.Path, Socket: have.Socket})
		case have.Class == classSocket:
			target := helperAt(c.plan, have.Path)
			target.Socket = want.socket
			return c.carrier.PlaceSocket(callCtx, c.env.ID, target)
		case removing:
			return c.carrier.RemoveFile(callCtx, c.env.ID, have.Path)
		default:
			return c.carrier.WriteFile(callCtx, c.env.ID, have.Path, want.mode, want.content)
		}
	})
	if callErr == nil {
		e.d.recordDelivery(ctx, c.env.Kind, string(shape), outcome)
		return false, e.inLease(ctx, c, func(tx *gorm.DB) error { return e.recordWritten(tx, c, have, want) })
	}
	return e.callFailed(ctx, c, have, shape, cut, callErr, st)
}

// socketMoves reports whether the signing socket row have stands at a socket
// other than the one want places: the old location has to be removed before the
// new one is placed. A row that never held anything has no old location to
// remove.
func socketMoves(have deliveryRow, want desiredRow) bool {
	return have.Class == classSocket && have.DesiredDigest != "" && have.Socket != "" && have.Socket != want.socket &&
		(have.WrittenDigest != "" || have.Uncertain || have.Writing)
}

// callFailed handles the end of the carrier call that was to bring have in
// line and did not succeed: it counts the call, as canceled when the
// cancellation of ctx cut it short and as failed otherwise, a passed deadline
// included, and, as classify decides, stops step 5, leaves the row being
// written, or records and reports the failure. shape is the form of the call.
func (e *convergeEngine) callFailed(ctx context.Context, c *convergence, have deliveryRow, shape form, cut bool, callErr error, st *writeState) (bool, error) {
	outcome := outcomeFailed
	if cut && errors.Is(ctx.Err(), context.Canceled) {
		outcome = outcomeCanceled
	}
	e.d.recordDelivery(ctx, c.env.Kind, string(shape), outcome)
	verdict, err := e.classify(ctx, c, cut, callErr)
	if err != nil {
		return false, err
	}
	if have.Class == classHelper && have.DesiredDigest == "" {
		if st.heldConfs == nil {
			st.heldConfs = map[string]bool{}
		}
		st.heldConfs[have.Path+confSuffix] = true
	}
	switch verdict {
	case verdictStop:
		return true, e.inLease(ctx, c, func(tx *gorm.DB) error {
			return e.updateRow(tx, c, have, map[string]any{"writing": false})
		})
	case verdictUnsure:
		e.logWriteFailed(ctx, c, have.Path, callErr)
		st.incomplete = true
		return false, nil
	}
	e.logWriteFailed(ctx, c, have.Path, callErr)
	st.fail(fmt.Errorf("%s %s: %w", have.Class, have.Path, callErr))
	return false, e.failRow(ctx, c, have)
}

// carrierCall makes one carrier call under write-timeout, read for this call,
// in a context derived from the lease context. cut reports that the context
// had ended when the call returned.
func (e *convergeEngine) carrierCall(ctx context.Context, c *convergence, call func(context.Context) error) (cut bool, err error) {
	callCtx, cancel := clock.WithTimeout(c.lease.leaseContext(), e.d.clock, e.d.tunables.writeTimeout(ctx))
	defer cancel()
	err = call(callCtx)
	return callCtx.Err() != nil, err
}

// classify tells what a carrier call that answered callErr means. A call cut
// short by the end of the lease answers errLeaseLost, and one cut short by the
// end of ctx answers ctx's error; ErrGone is answered as it is.
func (*convergeEngine) classify(ctx context.Context, c *convergence, cut bool, callErr error) (callVerdict, error) {
	switch {
	case cut && ctx.Err() != nil:
		return 0, ctx.Err()
	case cut && c.lease.leaseContext().Err() != nil:
		return 0, fmt.Errorf("%w: %w", errLeaseLost, callErr)
	case cut:
		return verdictUnsure, nil
	case errors.Is(callErr, ErrGone):
		return 0, callErr
	case errors.Is(callErr, ErrNotRunning), errors.Is(callErr, ErrBusy):
		return verdictStop, nil
	}
	return verdictFailed, nil
}

// recordWritten records that the carrier brought have in line with want: a row
// that should not exist is deleted, any other takes its desired digest as the
// written one with the versions and expiry it derives from, and is certain. A
// signing socket row takes the socket it was placed at.
func (e *convergeEngine) recordWritten(tx *gorm.DB, c *convergence, have deliveryRow, want desiredRow) error {
	if have.DesiredDigest == "" {
		return e.deleteRow(tx, c, have)
	}
	versions, err := encodeVersions(want.versions)
	if err != nil {
		return err
	}
	var expiresAt any
	if want.expiresAt != nil {
		expiresAt = *want.expiresAt
	}
	values := map[string]any{
		"written_digest": have.DesiredDigest, "versions": versions, "expires_at": expiresAt,
		"writing": false, "uncertain": false, "reason": "", "failure_notified": false,
	}
	if have.Class == classSocket {
		values["socket"] = want.socket
	}
	return e.updateRow(tx, c, have, values)
}

// deleteRow deletes the delivery row have.
func (*convergeEngine) deleteRow(tx *gorm.DB, c *convergence, have deliveryRow) error {
	if err := tx.Where("tenant_id = ? AND kind = ? AND id = ? AND class = ? AND path = ?",
		c.tenantID, c.env.Kind, c.env.ID, have.Class, have.Path).Delete(&deliveryRow{}).Error; err != nil {
		return fmt.Errorf("credential.delivery: deleting %s %s of %s:%s: %w", have.Class, have.Path, c.env.Kind, c.env.ID, err)
	}
	return nil
}

// placeDirs places every directory that is neither lost nor placed and whose
// location was obtained. A directory without a location leaves the
// convergence incomplete unless Directory answered credential.ErrUnavailable
// for it.
func (e *convergeEngine) placeDirs(ctx context.Context, c *convergence, st *writeState) (bool, error) {
	for i := range c.dirs {
		dir := c.dirs[i]
		if dir.Deleted || dir.Placed {
			continue
		}
		ref, ok := c.fetched.refs[dir.Alias]
		if !ok {
			st.incomplete = st.incomplete || !c.fetched.unavailable[dir.Alias]
			continue
		}
		cut, callErr := e.carrierCall(ctx, c, func(callCtx context.Context) error {
			return c.carrier.PlaceDir(callCtx, c.env.ID, ref, dir.Target)
		})
		if callErr == nil {
			dir.Placed, dir.Reason, dir.Notified = true, "", false
			if err := e.inLease(ctx, c, func(tx *gorm.DB) error { return e.writeDir(tx, c, i, dir) }); err != nil {
				return false, err
			}
			continue
		}
		verdict, err := e.classify(ctx, c, cut, callErr)
		if err != nil {
			return false, err
		}
		switch verdict {
		case verdictStop:
			return true, nil
		case verdictUnsure:
			e.logWriteFailed(ctx, c, dir.Target, callErr)
			st.incomplete = true
			continue
		}
		e.logWriteFailed(ctx, c, dir.Target, callErr)
		st.fail(fmt.Errorf("directory %s: %w", dir.Target, callErr))
		if err = e.failDir(ctx, c, i, dir); err != nil {
			return false, err
		}
	}
	return false, nil
}

// writeDir records dir as the i-th directory of c's plan row.
func (e *convergeEngine) writeDir(tx *gorm.DB, c *convergence, i int, dir dirRecord) error {
	dirs := slices.Clone(c.dirs)
	dirs[i] = dir
	encoded, err := encodeDirs(dirs)
	if err != nil {
		return err
	}
	if err = e.planRows(tx, c).Update("dirs", encoded).Error; err != nil {
		return fmt.Errorf("credential.delivery: recording directory %s of %s:%s: %w", dir.Target, c.env.Kind, c.env.ID, err)
	}
	c.dirs = dirs
	return nil
}

// logWriteFailed logs that the thing at path could not be written into c's
// environment.
func (e *convergeEngine) logWriteFailed(ctx context.Context, c *convergence, path string, cause error) {
	e.d.logger.WarnContext(ctx, "credential.delivery: a delivery could not be written into the environment",
		slog.String("kind", c.env.Kind),
		slog.String("environment_id", c.env.ID),
		slog.String("path", path),
		slog.String("cause", cause.Error()))
}
