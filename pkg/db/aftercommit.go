package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"runtime/debug"
	"sync"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/log"
)

// ErrNoAfterCommit reports a function handed to AfterCommit that no one would run after a commit.
// It is a run-time class AfterCommit returns, not a startup sentinel.
var ErrNoAfterCommit = errors.New("db: no one will run this function after a commit")

// AfterCommit registers fn with the nearest scope ctx carries, a transaction Transact began or a
// Pending, to run once that transaction has committed. When ctx carries no scope, the scope has
// ended, or Transact found the enclosing transaction foreign, it registers nothing and returns an
// error wrapping ErrNoAfterCommit. A nil fn is no work and returns nil. It is safe for concurrent
// use; the functions one goroutine registers run in its order.
func AfterCommit(ctx context.Context, fn func(context.Context)) error {
	if fn == nil {
		return nil
	}
	s, _ := ctx.Value(scopeKey{}).(*scope)
	if s == nil {
		return fmt.Errorf("%w: the context carries neither a transaction Transact began nor a "+
			"WithAfterCommit scope", ErrNoAfterCommit)
	}
	return s.add(fn)
}

// Transact runs fn in a transaction on handle and hands fn a ctx, derived from the ctx argument,
// carrying the transaction's scope; that ctx is also tx's statement context, in place of the one
// handle carried. On a handle outside any transaction it begins one with opts, and once it has
// committed runs the registered functions once each, in registration order, on the calling
// goroutine, before returning, each with the ctx fn received. On a handle inside a transaction it
// opens a savepoint: when the enclosing Transact or Pending covers that transaction, the
// savepoint's functions join it if fn returns nil and are dropped otherwise; when neither does,
// registration in fn answers ErrNoAfterCommit. It returns fn's error, GORM's for the begin, the
// savepoint or the commit, or an error wrapping ErrNoAfterCommit when a savepoint succeeded after
// the enclosing scope had ended, and drops the functions then and when fn panics, which propagates
// after the rollback. A function that panics is logged at Error through log.FromContext, the rest
// still run, and Transact returns nil.
func Transact(ctx context.Context, handle *gorm.DB, fn func(ctx context.Context, tx *gorm.DB) error,
	opts ...*sql.TxOptions,
) error {
	if handle == nil || handle.Config == nil || handle.Statement == nil {
		return errors.New("db: Transact was handed no handle to begin a transaction on")
	}
	if pool, nested := openTransaction(handle); nested {
		return transactNested(ctx, handle, pool, fn)
	}
	root := &scope{}
	ctx = withScope(ctx, root)
	defer root.end()
	err := handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		root.bind(tx.Statement.ConnPool)
		return fn(ctx, tx)
	}, opts...)
	fns := root.end()
	if err != nil {
		return err
	}
	runAll(ctx, fns)
	return nil
}

func transactNested(ctx context.Context, handle *gorm.DB, pool gorm.ConnPool,
	fn func(ctx context.Context, tx *gorm.DB) error,
) error {
	parent := enclosing(pool, ctx, handle.Statement.Context)
	if parent == nil {
		ctx = withScope(ctx, &scope{ended: true, refusal: "the enclosing transaction was begun neither by " +
			"Transact nor under a WithAfterCommit scope"})
		return handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return fn(ctx, tx) })
	}
	child := &scope{tx: pool, vouched: parent.vouched}
	ctx = withScope(ctx, child)
	defer child.end()
	err := handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return fn(ctx, tx) })
	fns := child.end()
	if err != nil {
		return err
	}
	return parent.add(fns...)
}

// openTransaction reports the transaction a handle is in by GORM's own test for a nested
// Transaction.
func openTransaction(handle *gorm.DB) (gorm.ConnPool, bool) {
	committer, ok := handle.Statement.ConnPool.(gorm.TxCommitter)
	if !ok || committer == nil {
		return nil, false
	}
	return handle.Statement.ConnPool, true
}

func enclosing(pool gorm.ConnPool, contexts ...context.Context) *scope {
	for _, ctx := range contexts {
		if ctx == nil {
			continue
		}
		if s, _ := ctx.Value(scopeKey{}).(*scope); s != nil && s.covers(pool) {
			return s
		}
	}
	return nil
}

// samePool compares the pools only when both dynamic values are comparable, since == on an
// incomparable one panics.
func samePool(a, b gorm.ConnPool) bool {
	if a == nil || b == nil {
		return false
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	return va.Type() == vb.Type() && va.Comparable() && vb.Comparable() && a == b
}

// Pending is a scope its holder runs once the transaction it covers has committed, or discards.
// Its methods are safe for concurrent use.
type Pending struct {
	scope *scope
}

// WithAfterCommit returns a context carrying a fresh Pending, and the Pending. AfterCommit on the
// context registers with it, and a Transact nested in a transaction under the context joins it:
// the holder vouches that the context is used only within the transaction the Pending covers.
func WithAfterCommit(ctx context.Context) (context.Context, *Pending) {
	s := &scope{vouched: true}
	return withScope(ctx, s), &Pending{scope: s}
}

// Run ends the Pending and runs its functions once each, in registration order, with ctx. A
// function that panics is logged at Error through log.FromContext(ctx) and the rest still run.
// Registration after Run, including from a function it runs, answers ErrNoAfterCommit, and Run
// after Run or Discard runs nothing.
func (p *Pending) Run(ctx context.Context) {
	if p == nil || p.scope == nil {
		return
	}
	runAll(ctx, p.scope.end())
}

// Discard ends the Pending and drops its functions. Registration afterwards answers
// ErrNoAfterCommit.
func (p *Pending) Discard() {
	if p == nil || p.scope == nil {
		return
	}
	p.scope.end()
}

type scopeKey struct{}

func withScope(ctx context.Context, s *scope) context.Context {
	return context.WithValue(ctx, scopeKey{}, s)
}

type scope struct {
	mu      sync.Mutex
	ended   bool
	refusal string
	fns     []func(context.Context)
	// tx is the pool of the transaction a Transact scope belongs to; a vouched scope is a
	// Pending's, which belongs to whatever transaction its holder runs it under.
	tx      gorm.ConnPool
	vouched bool
}

func (s *scope) add(fns ...func(context.Context)) error {
	if len(fns) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return fmt.Errorf("%w: %s", ErrNoAfterCommit, s.refusal)
	}
	s.fns = append(s.fns, fns...)
	return nil
}

func (s *scope) bind(pool gorm.ConnPool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tx = pool
}

func (s *scope) covers(pool gorm.ConnPool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.ended:
		return false
	case s.vouched:
		return true
	default:
		return samePool(s.tx, pool)
	}
}

func (s *scope) end() []func(context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil
	}
	s.ended = true
	s.refusal = "the transaction or scope it would join has ended"
	fns := s.fns
	s.fns = nil
	return fns
}

func runAll(ctx context.Context, fns []func(context.Context)) {
	for _, fn := range fns {
		runRecovering(ctx, fn)
	}
}

// runRecovering tells a panic from a return by a flag rather than by recover's value, so that
// panic(nil) under GODEBUG=panicnil=1 is logged too.
func runRecovering(ctx context.Context, fn func(context.Context)) {
	returned := false
	defer func() {
		if returned {
			return
		}
		value := recover()
		log.FromContext(ctx).Error("db: a function registered to run after a commit panicked; "+
			"the functions after it still run",
			slog.Any("panic", value), slog.String("stack", string(debug.Stack())))
	}()
	fn(ctx)
	returned = true
}
