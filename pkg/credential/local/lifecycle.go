package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"

	"gorm.io/gorm/clause"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
	"github.com/vislake/speed/pkg/tenant"
)

// lifecycleKey names one environment of one carrier in lifecycleTables.
type lifecycleKey struct {
	c   *carrier
	env envKey
}

// lifecycleTables holds what Open and Close keep for an environment besides
// its state: the lock that makes them exclude each other, present while one
// of them runs, and the removal of the environment's helper socket, present
// while the socket exists.
var lifecycleTables = struct {
	mu      sync.Mutex
	locks   map[lifecycleKey]chan struct{}
	helpers map[lifecycleKey]func(context.Context) error
}{
	locks:   map[lifecycleKey]chan struct{}{},
	helpers: map[lifecycleKey]func(context.Context) error{},
}

// lockEnv takes the lock of environment key, waiting while another Open or
// Close of it holds the lock. It answers an error wrapping ctx's error when
// ctx ends while it waits.
func (c *carrier) lockEnv(ctx context.Context, key envKey) (unlock func(), err error) {
	k := lifecycleKey{c: c, env: key}
	for {
		lifecycleTables.mu.Lock()
		busy, taken := lifecycleTables.locks[k]
		if !taken {
			mine := make(chan struct{})
			lifecycleTables.locks[k] = mine
			lifecycleTables.mu.Unlock()
			return func() {
				lifecycleTables.mu.Lock()
				delete(lifecycleTables.locks, k)
				lifecycleTables.mu.Unlock()
				close(mine)
			}, nil
		}
		lifecycleTables.mu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, fmt.Errorf("%s: waiting for another open or close of environment %s: %w",
				ModuleName, key.id, ctx.Err())
		}
	}
}

// hasHelperRemoval reports whether environment key has a helper socket.
func (c *carrier) hasHelperRemoval(key envKey) bool {
	lifecycleTables.mu.Lock()
	defer lifecycleTables.mu.Unlock()
	_, ok := lifecycleTables.helpers[lifecycleKey{c: c, env: key}]
	return ok
}

// keepHelperRemoval records remove as the removal of the helper socket of
// environment key.
func (c *carrier) keepHelperRemoval(key envKey, remove func(context.Context) error) {
	lifecycleTables.mu.Lock()
	defer lifecycleTables.mu.Unlock()
	lifecycleTables.helpers[lifecycleKey{c: c, env: key}] = remove
}

// removeHelperSocket removes the helper socket of environment key, when it
// has one, and forgets the removal whether or not it succeeds: a removal
// that fails has still closed the listener and deleted the socket file.
func (c *carrier) removeHelperSocket(ctx context.Context, key envKey) error {
	k := lifecycleKey{c: c, env: key}
	lifecycleTables.mu.Lock()
	remove, ok := lifecycleTables.helpers[k]
	delete(lifecycleTables.helpers, k)
	lifecycleTables.mu.Unlock()
	if !ok {
		return nil
	}
	return remove(ctx)
}

// closeRoot closes h when there is one.
func closeRoot(h *nofollow.Root) {
	if h != nil {
		_ = h.Close()
	}
}

// Open records environment id with s.Root, resolved once, as its root and
// makes it running on this host, then synchronizes what is delivered into it
// and waits for that. An environment this process already holds open keeps
// its helper socket, and its root handle when the resolved root is the same.
// When the synchronization fails the environment stays open and another Open
// does it again.
func (c *carrier) Open(ctx context.Context, id string, s LocalSpec) error {
	if !localSupported {
		return fmt.Errorf("%w: local environments are not supported on %s", delivery.ErrUnsupported, runtime.GOOS)
	}
	if id == "" {
		return fmt.Errorf("%s: an environment to open needs an identifier", ModuleName)
	}
	key, err := keyOf(ctx, id)
	if err != nil {
		return err
	}
	root, err := resolveRoot(s.Root)
	if err != nil {
		return fmt.Errorf("%s: opening environment %s: %w", ModuleName, id, err)
	}
	unlock, err := c.lockEnv(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	if err = c.openHeld(ctx, key, root); err != nil {
		return err
	}
	if err = c.deliveries.Sync(ctx, delivery.Environment{Kind: Kind, ID: id}); err != nil {
		return fmt.Errorf("%s: synchronizing environment %s after opening it: %w", ModuleName, id, err)
	}
	return nil
}

// resolveRoot resolves root, which must be absolute, through its symbolic
// links and requires the result to be a directory owned by the process's uid.
func resolveRoot(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("the root %q is not an absolute path: %w", root, fs.ErrInvalid)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolving the root %q: %w", root, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("the root %q: %w", resolved, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("the root %q is not a directory: %w", resolved, fs.ErrInvalid)
	}
	if !ownedByProcess(info) {
		return "", fmt.Errorf("the root %q is not owned by uid %d: %w", resolved, os.Getuid(), fs.ErrPermission)
	}
	return resolved, nil
}

// openHeld makes environment key open on root, under the environment's lock:
// it opens the root handle and the helper socket the environment lacks,
// writes the record and puts the open state in memory. When it fails it
// closes what it opened and leaves the memory as it was.
func (c *carrier) openHeld(ctx context.Context, key envKey, root string) error {
	prev, held := c.held(key)
	held = held && !prev.closing
	next := envState{root: root}
	var opened *nofollow.Root
	if held && prev.root == root {
		next.handle = prev.handle
	} else {
		handle, err := nofollow.Open(root)
		if err != nil {
			return fmt.Errorf("%s: opening the root of environment %s: %w", ModuleName, key.id, err)
		}
		opened = handle
		next.handle = handle
	}
	created := false
	if held && prev.helperSocket != "" && c.hasHelperRemoval(key) {
		next.helperSocket = prev.helperSocket
	} else if c.cfg.socketDir != "" {
		path, remove, err := c.helperSockOpen(key)
		if err != nil {
			closeRoot(opened)
			return err
		}
		next.helperSocket = path
		c.keepHelperRemoval(key, remove)
		created = true
	}
	if err := c.writeEnvironment(ctx, key, root); err != nil {
		if created {
			if removeErr := c.removeHelperSocket(ctx, key); removeErr != nil {
				err = errors.Join(err, removeErr)
			}
			if held {
				c.mu.Lock()
				prev.helperSocket = ""
				c.envs[key] = prev
				c.mu.Unlock()
			}
		}
		closeRoot(opened)
		return err
	}
	c.mu.Lock()
	c.envs[key] = next
	c.mu.Unlock()
	if held && opened != nil {
		closeRoot(prev.handle)
	}
	return nil
}

// writeEnvironment inserts the record of environment key, or updates it,
// with root, this replica's host and the present moment.
func (c *carrier) writeEnvironment(ctx context.Context, key envKey, root string) error {
	row := environmentRow{
		TenantID: tenant.ID(key.tenant),
		ID:       key.id,
		Root:     root,
		Host:     c.cfg.host,
		OpenedAt: c.clock.Now().UnixMilli(),
	}
	err := c.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"root", "host", "opened_at"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("%s: writing the record of environment %s: %w", ModuleName, key.id, err)
	}
	return nil
}

// closeGiveUp decides, from the record read again under the environment's
// lock, whether a close is given up: row is that record when found is true,
// and open reports whether this process holds the environment open.
type closeGiveUp func(row environmentRow, found, open bool) bool

// Close withdraws what was delivered into environment id, removes its
// placed directories and its helper socket, releases its plan and deletes
// its record. An environment without a record succeeds; one recorded for
// another host answers ErrElsewhere after this process lets go of it. A
// failed step answers its error and the next Close carries on.
func (c *carrier) Close(ctx context.Context, id string) error {
	key, err := keyOf(ctx, id)
	if err != nil {
		return err
	}
	return c.closeEnv(ctx, key, nil)
}

// closeEnv closes environment key under its lock, as Close does, unless
// giveUp, when not nil, gives the close up; then it does nothing and
// succeeds. The record is read within ctx, which may be cross-tenant.
func (c *carrier) closeEnv(ctx context.Context, key envKey, giveUp closeGiveUp) error {
	unlock, err := c.lockEnv(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	row, found, err := c.readEnvironment(ctx, key)
	if err != nil {
		return err
	}
	prev, held := c.held(key)
	if giveUp != nil && giveUp(row, found, held && !prev.closing) {
		return nil
	}
	if !found {
		return c.dropResidue(ctx, key)
	}
	if row.Host != c.cfg.host {
		elsewhere := fmt.Errorf("%w: environment %s is recorded for host %q", ErrElsewhere, key.id, row.Host)
		return errors.Join(elsewhere, c.dropResidue(ctx, key))
	}
	entered, err := c.catalog.EnterRegistered(ctx, tenant.ID(key.tenant))
	if err != nil {
		return fmt.Errorf("%s: entering the tenant of environment %s: %w", ModuleName, key.id, err)
	}
	return c.closeSteps(entered, key, row, prev, held)
}

// dropResidue lets go of what this process still holds of environment key:
// its state, its root handle and its helper socket.
func (c *carrier) dropResidue(ctx context.Context, key envKey) error {
	c.mu.Lock()
	st, ok := c.envs[key]
	delete(c.envs, key)
	c.mu.Unlock()
	if ok {
		closeRoot(st.handle)
	}
	return c.removeHelperSocket(ctx, key)
}

// rootGone reports whether err, from opening a root, says that the root no
// longer exists as a directory.
func rootGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// closeSteps runs the steps of a close of environment key, recorded as row,
// within ctx, which belongs to the environment's tenant. prev is the state
// this process held before, when held is true. While the steps run the
// environment is closing; when one fails the state goes back to prev.
func (c *carrier) closeSteps(ctx context.Context, key envKey, row environmentRow, prev envState, held bool) (err error) {
	state := envState{closing: true, root: row.Root}
	var opened *nofollow.Root
	if held {
		state.root = prev.root
		state.handle = prev.handle
	} else {
		handle, openErr := nofollow.Open(row.Root)
		switch {
		case openErr == nil:
			opened = handle
			state.handle = handle
		case !rootGone(openErr):
			return fmt.Errorf("%s: opening the root of environment %s to close it: %w", ModuleName, key.id, openErr)
		}
	}
	c.mu.Lock()
	c.envs[key] = state
	c.mu.Unlock()

	helperRemoved := false
	defer func() {
		if err == nil {
			return
		}
		c.mu.Lock()
		if held {
			if helperRemoved {
				prev.helperSocket = ""
			}
			c.envs[key] = prev
		} else {
			delete(c.envs, key)
		}
		c.mu.Unlock()
		closeRoot(opened)
	}()

	env := delivery.Environment{Kind: Kind, ID: key.id}
	if err = c.deliveries.Withdraw(ctx, env); err != nil {
		return fmt.Errorf("%s: withdrawing from environment %s: %w", ModuleName, key.id, err)
	}
	status, err := c.deliveries.Status(ctx, env)
	switch {
	case errors.Is(err, delivery.ErrNotFound):
		err = nil
	case err != nil:
		return fmt.Errorf("%s: reading the plan status of environment %s: %w", ModuleName, key.id, err)
	default:
		for _, dir := range status.Dirs {
			if err = c.UnplaceDir(ctx, key.id, dir.Mount.Target); err != nil {
				return err
			}
		}
	}
	helperRemoved = true
	if err = c.removeHelperSocket(ctx, key); err != nil {
		return err
	}
	if err = c.deliveries.Forget(ctx, env); err != nil {
		return fmt.Errorf("%s: releasing the plan of environment %s: %w", ModuleName, key.id, err)
	}
	if err = c.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", key.tenant, key.id).
		Delete(&environmentRow{}).Error; err != nil {
		return fmt.Errorf("%s: deleting the record of environment %s: %w", ModuleName, key.id, err)
	}
	c.mu.Lock()
	delete(c.envs, key)
	c.mu.Unlock()
	closeRoot(state.handle)
	return nil
}
