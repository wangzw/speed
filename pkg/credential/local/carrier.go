package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"runtime"
	"sync"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/loop"
	"github.com/vislake/speed/pkg/quiesce"
	"github.com/vislake/speed/pkg/tenant"
)

var (
	_ delivery.Carrier = (*carrier)(nil)
	_ Locals           = (*carrier)(nil)
	_ quiesce.Quiescer = (*carrier)(nil)
)

// errNoTenant answers a call whose context carries no tenant. It wraps no
// delivery sentinel, so the delivery layer never takes it for ErrGone.
var errNoTenant = errors.New("credential.local: the context carries no tenant")

// errStopped answers a registration made after the carrier began to stop.
var errStopped = errors.New("credential.local: the carrier is stopping")

// envKey names an environment: its tenant and its identifier.
type envKey struct {
	tenant string
	id     string
}

// envState is an environment this process holds, open or closing. Root is
// the resolved root and handle the root opened through nofollow; helperSocket
// is the path of the environment's helper socket, empty while closing or when
// no socket-dir is configured.
type envState struct {
	closing      bool
	root         string
	handle       *nofollow.Root
	helperSocket string
}

// deps is what newCarrier builds a carrier from. A nil Clock is the real
// clock and a nil Logger the default logger.
type deps struct {
	DB         *gorm.DB
	Catalog    tenant.Catalog
	Deliveries delivery.Deliveries
	Helpers    delivery.Helpers
	Clock      clock.Clock
	Logger     *slog.Logger
	Config     config
}

// carrier is the local carrier: it implements delivery.Carrier and Locals,
// and is the module's instance.
type carrier struct {
	db         *gorm.DB
	catalog    tenant.Catalog
	deliveries delivery.Deliveries
	helpers    delivery.Helpers
	clock      clock.Clock
	logger     *slog.Logger
	cfg        config

	// mu guards envs. It is never held across a call into the delivery layer
	// or a blocking file or network operation.
	mu   sync.Mutex
	envs map[envKey]envState

	shutdown *stopper

	// signingPlace serializes PlaceSocket and RemoveSocket, which look up,
	// replace and retire the listener at an address. signingMu guards
	// signingAt, the signing listeners this carrier holds by address.
	signingPlace sync.Mutex
	signingMu    sync.Mutex
	signingAt    map[string]*signingListener

	// lifecycleMu guards envLocks, the lock of each environment while an Open
	// or a Close of it holds it, and helperRemovals, the removal of each
	// environment's helper socket while the socket exists.
	lifecycleMu    sync.Mutex
	envLocks       map[envKey]chan struct{}
	helperRemovals map[envKey]func(context.Context) error

	// staleMu guards staleLoop, the loop that closes stale environments,
	// present from startStale to stopStale.
	staleMu   sync.Mutex
	staleLoop *loop.Loop
}

func newCarrier(d deps) *carrier {
	clk := d.Clock
	if clk == nil {
		clk = clock.Real()
	}
	logger := d.Logger
	if logger == nil {
		logger = log.Default()
	}
	return &carrier{
		db:         d.DB,
		catalog:    d.Catalog,
		deliveries: d.Deliveries,
		helpers:    d.Helpers,
		clock:      clk,
		logger:     logger,
		cfg:        d.Config,
		envs:       map[envKey]envState{},
		shutdown:   newStopper(),

		signingAt:      map[string]*signingListener{},
		envLocks:       map[envKey]chan struct{}{},
		helperRemovals: map[envKey]func(context.Context) error{},
	}
}

// Kind returns the carrier kind, "local".
func (c *carrier) Kind() string { return Kind }

// Quiescent reports whether the carrier has no work in flight: the loop that
// closes stale environments, when there is one, has no round to run.
func (c *carrier) Quiescent() bool { return c.staleQuiescent() }

// keyOf names the environment id of the tenant ctx carries.
func keyOf(ctx context.Context, id string) (envKey, error) {
	t, ok := tenant.FromContext(ctx)
	if !ok {
		return envKey{}, errNoTenant
	}
	return envKey{tenant: string(t), id: id}, nil
}

// held returns the state of an environment this process holds.
func (c *carrier) held(key envKey) (envState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.envs[key]
	return st, ok
}

// readEnvironment reads the record of the environment key within the tenant
// ctx carries; found is false when there is none.
func (c *carrier) readEnvironment(ctx context.Context, key envKey) (row environmentRow, found bool, err error) {
	var rows []environmentRow
	if err = c.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", key.tenant, key.id).
		Limit(1).Find(&rows).Error; err != nil {
		return environmentRow{}, false, fmt.Errorf("%s: reading the record of environment %s: %w", ModuleName, key.id, err)
	}
	if len(rows) == 0 {
		return environmentRow{}, false, nil
	}
	return rows[0], true, nil
}

// writableRoot returns the root handle of environment id when this process
// holds it open or closing; a closing environment whose root is gone has no
// handle, and then the handle is nil with a nil error. Otherwise it answers
// ErrNotRunning when the environment has a record and ErrGone when it has none.
func (c *carrier) writableRoot(ctx context.Context, id string) (*nofollow.Root, error) {
	key, err := keyOf(ctx, id)
	if err != nil {
		return nil, err
	}
	if st, ok := c.held(key); ok {
		return st.handle, nil
	}
	_, found, err := c.readEnvironment(ctx, key)
	if err != nil {
		return nil, err
	}
	if found {
		return nil, fmt.Errorf("%w: environment %s is not open in this process", delivery.ErrNotRunning, id)
	}
	return nil, fmt.Errorf("%w: environment %s has no record", delivery.ErrGone, id)
}

// Stat reports on environment id: running when this process holds it open
// and its record names this replica's host, not running when it has a record
// otherwise, and ErrGone when it has none.
func (c *carrier) Stat(ctx context.Context, id string) (delivery.CarrierInfo, error) {
	key, err := keyOf(ctx, id)
	if err != nil {
		return delivery.CarrierInfo{}, err
	}
	row, found, err := c.readEnvironment(ctx, key)
	if err != nil {
		return delivery.CarrierInfo{}, err
	}
	if !found {
		return delivery.CarrierInfo{}, fmt.Errorf("%w: environment %s has no record", delivery.ErrGone, id)
	}
	info := delivery.CarrierInfo{Helper: c.cfg.socketDir != "", Root: row.Root}
	if st, ok := c.held(key); ok && !st.closing && row.Host == c.cfg.host {
		info.Running = true
		info.Arch = runtime.GOARCH
		info.Root = st.root
	}
	return info, nil
}

// DeclareDir returns nil: a local environment needs no declaration.
func (c *carrier) DeclareDir(context.Context, credential.DirRef, string) (any, error) {
	return nil, nil
}

// CheckDir accepts every directory.
func (c *carrier) CheckDir(context.Context, string, credential.DirRef, string) error {
	return nil
}

// start prepares the configured socket directory.
func (c *carrier) start(context.Context) error {
	if c.cfg.socketDir == "" || !localSupported {
		return nil
	}
	return prepareSocketDir(c.cfg.socketDir)
}

// stop stops the carrier's sockets and connections within ctx.
func (c *carrier) stop(ctx context.Context) error {
	return c.shutdown.stop(ctx)
}

// prepareSocketDir creates dir with mode 0700 when it is missing, and
// otherwise requires it to be a directory, not a symbolic link, owned by the
// process's uid with no group or other permission bits.
func prepareSocketDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err = os.Mkdir(dir, 0o700); err != nil {
			return fmt.Errorf("%s: %s %q does not exist and cannot be created; its parent must exist: %w",
				ModuleName, socketDirKey, dir, err)
		}
		//nolint:gosec // G302: a directory needs its search bit, and 0700 is owner-only.
		if err = os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("%s: %s %q: setting its mode to 0700: %w", ModuleName, socketDirKey, dir, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %s %q: %w", ModuleName, socketDirKey, dir, err)
	}
	requirement := fmt.Sprintf("it must be a directory, not a symbolic link, owned by uid %d with no group or other permission bits",
		os.Getuid())
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s: %s %q is a symbolic link; %s", ModuleName, socketDirKey, dir, requirement)
	case !info.IsDir():
		return fmt.Errorf("%s: %s %q is not a directory; %s", ModuleName, socketDirKey, dir, requirement)
	case !ownedByProcess(info):
		return fmt.Errorf("%s: %s %q is owned by another uid; %s", ModuleName, socketDirKey, dir, requirement)
	case info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s: %s %q has mode %04o; %s", ModuleName, socketDirKey, dir, info.Mode().Perm(), requirement)
	}
	return nil
}

// stopper is the carrier's stop framework: the listeners closed and the
// connections waited for when the carrier stops, and the context the answers
// on its sockets run under. Its methods are safe for concurrent use.
type stopper struct {
	mu        sync.Mutex
	stopped   bool
	listeners map[*listenerEntry]struct{}
	conns     map[*connEntry]struct{}
	// idle is closed when the last tracked connection ends; nil while no stop
	// is waiting.
	idle chan struct{}

	answerCtx context.Context
	cancel    context.CancelFunc
}

type listenerEntry struct {
	ln   net.Listener
	file string
}

type connEntry struct {
	conn io.Closer
}

func newStopper() *stopper {
	ctx, cancel := context.WithCancel(context.Background())
	return &stopper{
		listeners: map[*listenerEntry]struct{}{},
		conns:     map[*connEntry]struct{}{},
		answerCtx: ctx,
		cancel:    cancel,
	}
}

// stopping reports whether the stop has begun.
func (s *stopper) stopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// answerContext returns the context an answer on a socket runs under; it is
// canceled when the stop gives up waiting and when the stop ends.
func (s *stopper) answerContext() context.Context { return s.answerCtx }

// stopLevel returns the level of a failure logged under ctx: slog.LevelDebug
// once ctx is canceled, as the stop or a helper socket's removal cancels an
// answer, and level otherwise. A passed deadline keeps level.
func stopLevel(ctx context.Context, level slog.Level) slog.Level {
	if errors.Is(ctx.Err(), context.Canceled) {
		return slog.LevelDebug
	}
	return level
}

// addListener registers ln to be closed when the carrier stops, and file,
// when not empty, to be removed after that. release drops the registration
// without closing anything and may be called more than once. Once the stop
// has begun it answers errStopped and leaves ln to the caller.
func (s *stopper) addListener(ln net.Listener, file string) (release func(), err error) {
	entry := &listenerEntry{ln: ln, file: file}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil, errStopped
	}
	s.listeners[entry] = struct{}{}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.listeners, entry)
	}, nil
}

// track registers a connection being served, which the stop waits for and
// closes when it gives up waiting. done ends the registration and may be
// called more than once.
func (s *stopper) track(conn io.Closer) (done func()) {
	entry := &connEntry{conn: conn}
	s.mu.Lock()
	s.conns[entry] = struct{}{}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.conns, entry)
		if len(s.conns) == 0 && s.idle != nil {
			close(s.idle)
			s.idle = nil
		}
	}
}

// stop sets the stop mark, closes the registered listeners, waits for the
// tracked connections to end and removes the registered files. When ctx ends
// first it cancels the answer context, closes the connections still tracked,
// removes the files and answers ctx's error. It may be called more than once
// and before the carrier starts.
func (s *stopper) stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	entries := make([]*listenerEntry, 0, len(s.listeners))
	for entry := range s.listeners {
		entries = append(entries, entry)
	}
	clear(s.listeners)
	s.mu.Unlock()

	var errs []error
	for _, entry := range entries {
		if err := entry.ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, fmt.Errorf("%s: closing a socket listener: %w", ModuleName, err))
		}
	}
	if err := s.waitIdle(ctx); err != nil {
		s.cancel()
		s.closeTracked()
		errs = append(errs, fmt.Errorf("%s: waiting for the connections being served: %w", ModuleName, err))
	}
	s.cancel()
	for _, entry := range entries {
		if entry.file == "" {
			continue
		}
		if err := os.Remove(entry.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("%s: removing a socket file: %w", ModuleName, err))
		}
	}
	return errors.Join(errs...)
}

// waitIdle waits until no connection is tracked or ctx ends.
func (s *stopper) waitIdle(ctx context.Context) error {
	for {
		s.mu.Lock()
		if len(s.conns) == 0 {
			s.mu.Unlock()
			return nil
		}
		if s.idle == nil {
			s.idle = make(chan struct{})
		}
		idle := s.idle
		s.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// closeTracked closes every connection still tracked.
func (s *stopper) closeTracked() {
	s.mu.Lock()
	conns := make([]io.Closer, 0, len(s.conns))
	for entry := range s.conns {
		conns = append(conns, entry.conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}
