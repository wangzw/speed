package delivery

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// queueDrainLimit caps how many queued environments one drain converges at
// once. It takes the value of the rounds' limit and keeps a count of its own.
const queueDrainLimit = roundConcurrency

// queueKey identifies one queued environment.
type queueKey struct {
	tenant string
	env    Environment
}

// pendingHolders is the holder queue: a set of environments kept in the order
// they were first pushed. It is safe for concurrent use.
type pendingHolders struct {
	d *deliverer

	mu     sync.Mutex
	queued map[queueKey]struct{}
	order  []queueKey
}

func newHolderQueue(d *deliverer) holderQueue {
	return &pendingHolders{d: d, queued: map[queueKey]struct{}{}}
}

// HolderChanged queues h of tenantID for a background convergence and wakes
// the queue loop; a holder whose kind has no carrier is ignored. It never
// waits for the convergence.
func (d *deliverer) HolderChanged(_ context.Context, tenantID string, h credential.Holder) {
	if _, ok := d.carriers.carrier(h.Kind); !ok {
		return
	}
	d.queue.push(tenantID, h)
}

func (q *pendingHolders) push(tenantID string, env Environment) {
	q.add([]queueKey{{tenant: tenantID, env: env}})
	q.d.wakeQueue()
}

// add queues the keys that are not queued yet.
func (q *pendingHolders) add(keys []queueKey) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, k := range keys {
		if _, ok := q.queued[k]; ok {
			continue
		}
		q.queued[k] = struct{}{}
		q.order = append(q.order, k)
	}
}

// take empties the queue and returns what it held.
func (q *pendingHolders) take() []queueKey {
	q.mu.Lock()
	defer q.mu.Unlock()
	taken := q.order
	q.order = nil
	clear(q.queued)
	return taken
}

// drain converges what the queue holds when it is called, at most
// queueDrainLimit environments at once; what is pushed meanwhile waits for the
// next drain. A failed environment is logged and dropped. When ctx ends, the
// environments not started yet go back to the queue and drain answers
// ctx.Err().
func (q *pendingHolders) drain(ctx context.Context) error {
	taken := q.take()
	var group errgroup.Group
	group.SetLimit(queueDrainLimit)
	for i, k := range taken {
		if ctx.Err() != nil {
			q.add(taken[i:])
			break
		}
		group.Go(func() error {
			q.converge(ctx, k)
			return nil
		})
	}
	_ = group.Wait()
	return ctx.Err()
}

// converge converges one queued environment in the background way. The
// environment is dropped when its tenant is deleted or unknown, or when it
// has no plan or its plan is withdrawn.
func (q *pendingHolders) converge(ctx context.Context, k queueKey) {
	d := q.d
	id := tenant.ID(k.tenant)
	held, found, err := d.txCatalog.GetTx(ctx, d.db.WithContext(ctx), id)
	if err != nil {
		q.logFailure(ctx, k, err)
		return
	}
	if !found || held.Status == tenant.StatusDeleted {
		return
	}
	entered, err := d.catalog.EnterRegistered(ctx, id)
	if err != nil {
		q.logFailure(ctx, k, err)
		return
	}
	row, _, planned, err := d.readPlan(d.db.WithContext(entered), k.tenant, k.env)
	if err != nil {
		q.logFailure(ctx, k, err)
		return
	}
	if !planned || row.Withdrawn {
		return
	}
	if err = d.converger.converge(entered, k.env, false); err != nil && !errors.Is(err, errLeaseLost) {
		q.logFailure(ctx, k, err)
	}
}

func (q *pendingHolders) logFailure(ctx context.Context, k queueKey, cause error) {
	q.d.logger.DebugContext(ctx, "credential.delivery: a queued environment did not converge",
		slog.String("kind", k.env.Kind),
		slog.String("environment_id", k.env.ID),
		slog.String("cause", cause.Error()))
}
