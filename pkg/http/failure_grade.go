package http

import (
	"context"
	"errors"
	"log/slog"
	nethttp "net/http"
)

// ReturnedFailure is a failure an Operation or ReplyOperation handler returned, as the
// entry point is about to answer it.
type ReturnedFailure struct {
	// Operation is the operation's ID.
	Operation string
	// Status is the failure's declared status, 500 when undeclared; a declared status
	// outside 200-599 is answered 500, as Fail does.
	Status int
	// Declared reports whether the operation declares Status for this failure; false means
	// the answer fell back to 500.
	Declared bool
	// Err is the error the handler returned, as returned.
	Err error
}

// FailureGrader decides the log record the entry point writes for a returned failure: its
// level and whether it is written. A module delivers it as an optional capability, as it
// delivers ErrorResponder; without one DefaultFailureGrade decides. The record's message and
// its operation, status and error attributes stay the entry point's, and so does the gin
// error entry of a 500 fallback. A panic in GradeFailure is answered as a defect by the
// recovery layer.
type FailureGrader interface {
	// GradeFailure returns the level and whether to write the record for f. ctx is the
	// request's context. It is called once for each returned failure, before the response is
	// written, concurrently across requests.
	GradeFailure(ctx context.Context, f ReturnedFailure) (level slog.Level, record bool)
}

// DefaultFailureGrade is the grading applied when no module delivers a FailureGrader,
// exported so a grader can defer to it. By the first case that holds it returns
// (slog.LevelDebug, true) when ctx.Err() != nil and f.Err matches context.Canceled or
// context.DeadlineExceeded; (slog.LevelError, true) when !f.Declared; (slog.LevelDebug,
// true) when f.Status == 503 and f.Err matches ErrDraining; (slog.LevelWarn, true) when
// f.Status >= 500; and (0, false) otherwise.
func DefaultFailureGrade(ctx context.Context, f ReturnedFailure) (slog.Level, bool) {
	return gradeReturnedFailure(ctx.Err(), f)
}

func gradeReturnedFailure(ctxErr error, f ReturnedFailure) (slog.Level, bool) {
	switch {
	case ctxErr != nil && (errors.Is(f.Err, context.Canceled) || errors.Is(f.Err, context.DeadlineExceeded)):
		return slog.LevelDebug, true
	case !f.Declared:
		return slog.LevelError, true
	case f.Status == nethttp.StatusServiceUnavailable && errors.Is(f.Err, ErrDraining):
		return slog.LevelDebug, true
	case f.Status >= nethttp.StatusInternalServerError:
		return slog.LevelWarn, true
	default:
		return 0, false
	}
}

type failureGraderKey struct{}

func withFailureGrader(ctx context.Context, grader FailureGrader) context.Context {
	if grader == nil {
		return ctx
	}
	return context.WithValue(ctx, failureGraderKey{}, grader)
}

func failureGraderFrom(ctx context.Context) FailureGrader {
	grader, _ := ctx.Value(failureGraderKey{}).(FailureGrader)
	return grader
}
