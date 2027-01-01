package manager

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

//go:embed migrations
var migrationRoot embed.FS

// migrations holds the migration files, one subdirectory per dialect.
var migrations = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		panic("sandbox.manager: the embedded migration tree: " + err.Error())
	}
	return sub
}()

const (
	sandboxesTable = "sandboxes"
	labelsTable    = "sandbox_labels"
	commandsTable  = "sandbox_commands"
	slotsTable     = "sandbox_slots"
)

// deploymentScope is the sandbox_slots scope of the one row that counts the
// whole deployment. It is outside tenant.IsIdentifier's domain, so no tenant's
// own row can collide with it.
const deploymentScope = ""

// Row states. The running and suspended values are the root package's; the
// tombstone has no exported name because a destroyed sandbox is never handed to
// a caller.
const (
	rowStateRunning   = string(sandbox.StateRunning)
	rowStateSuspended = string(sandbox.StateSuspended)
	rowStateDestroyed = "destroyed"

	rowCommandRunning  = string(sandbox.CommandRunning)
	rowCommandFinished = string(sandbox.CommandFinished)
)

// sandboxRow is one row of sandboxes.
//
// Structured columns hold JSON text and Env is sealed by the database
// capability on write; the codec is in this file and nothing else reads the
// text. Every instant is epoch milliseconds, and LeaseUntil is compared only
// with the database clock. Generation counts lease acquisitions and releases
// and every state change; a row is inserted with a lease already held at
// generation 1.
type sandboxRow struct {
	tenant.Model
	ID             string  `gorm:"column:id;primaryKey"`
	State          string  `gorm:"column:state;not null"`
	IdempotencyKey *string `gorm:"column:idempotency_key"`
	Image          string  `gorm:"column:image;not null"`
	UID            int64   `gorm:"column:uid;not null"`
	GID            int64   `gorm:"column:gid;not null"`
	Mounts         string  `gorm:"column:mounts;not null"`
	Env            string  `gorm:"column:env;not null;serializer:encrypted"`
	Ports          string  `gorm:"column:ports;not null"`
	Limits         string  `gorm:"column:limits;not null"`
	Isolated       bool    `gorm:"column:isolated;not null"`
	DeclaredLimits string  `gorm:"column:declared_limits;not null"`
	SuspendReason  string  `gorm:"column:suspend_reason;not null"`
	SuspendedAt    *int64  `gorm:"column:suspended_at"`
	// Published is NULL until a running sandbox has had its addresses written;
	// the JSON text "[]" is a written empty list, which is a different fact.
	Published   *string `gorm:"column:published"`
	Generation  int64   `gorm:"column:generation;not null"`
	LeaseHolder string  `gorm:"column:lease_holder;not null"`
	LeaseUntil  int64   `gorm:"column:lease_until;not null"`
	// Calls is whether the sandbox takes outbound calls. CallsHolder and
	// CallsLeaseUntil are the mark and the expiry, on the database clock, of
	// the replica that serves them; they are independent of the lease.
	// ResumePending is set from a resume's acquisition until its hand-back.
	// Arch is empty until an Ensure has reported one.
	Calls           bool   `gorm:"column:calls;not null"`
	CallsHolder     string `gorm:"column:calls_holder;not null"`
	CallsLeaseUntil int64  `gorm:"column:calls_lease_until;not null"`
	ResumePending   bool   `gorm:"column:resume_pending;not null"`
	Arch            string `gorm:"column:arch;not null"`
	Preparation     string `gorm:"column:preparation;not null"`
	CreatedAt       int64  `gorm:"column:created_at;not null;autoCreateTime:false"`
	UpdatedAt       int64  `gorm:"column:updated_at;not null;autoUpdateTime:false"`
}

func (sandboxRow) TableName() string { return sandboxesTable }

// labelRow is one row of sandbox_labels.
type labelRow struct {
	tenant.Model
	SandboxID string `gorm:"column:sandbox_id;primaryKey"`
	Key       string `gorm:"column:key;primaryKey"`
	Value     string `gorm:"column:value;not null"`
}

func (labelRow) TableName() string { return labelsTable }

// commandRow is one row of sandbox_commands. Argv and Dir are sealed on write;
// Timeout and DeclaredTimeout are milliseconds, DeclaredTimeout being
// declaredNoTimeout for a command that declared NoTimeout; TTY is NULL when no
// pseudo terminal was declared; Reason is empty until the command has finished.
type commandRow struct {
	tenant.Model
	ID              string  `gorm:"column:id;primaryKey"`
	SandboxID       string  `gorm:"column:sandbox_id;not null"`
	IdempotencyKey  *string `gorm:"column:idempotency_key"`
	Argv            string  `gorm:"column:argv;not null;serializer:encrypted"`
	Dir             string  `gorm:"column:dir;not null;serializer:encrypted"`
	Timeout         int64   `gorm:"column:timeout;not null"`
	DeclaredTimeout int64   `gorm:"column:declared_timeout;not null"`
	Stdin           bool    `gorm:"column:stdin;not null"`
	TTY             *string `gorm:"column:tty"`
	State           string  `gorm:"column:state;not null"`
	Reason          string  `gorm:"column:reason;not null"`
	ExitCode        int64   `gorm:"column:exit_code;not null"`
	NoOutput        bool    `gorm:"column:no_output;not null"`
	OOMKilled       bool    `gorm:"column:oom_killed;not null"`
	StartedAt       int64   `gorm:"column:started_at;not null"`
	FinishedAt      *int64  `gorm:"column:finished_at"`
	AttemptedAt     int64   `gorm:"column:attempted_at;not null"`
}

func (commandRow) TableName() string { return commandsTable }

// slotRow is one row of sandbox_slots: the running count of one scope.
type slotRow struct {
	// Scope is a tenant identifier, or deploymentScope for the deployment as
	// a whole.
	Scope   string `gorm:"column:scope;primaryKey"`
	Running int64  `gorm:"column:running;not null"`
}

func (slotRow) TableName() string { return slotsTable }

// newSandboxRow builds the row Create inserts: running, at generation 0, with no
// lease and nothing published. limits are the values in force after defaults;
// the declaration's own limits are kept apart for the idempotency comparison.
// at is the creation instant in epoch milliseconds.
func newSandboxRow(tenantID tenant.ID, id string, d sandbox.Declaration, limits sandbox.Limits,
	at int64,
) (sandboxRow, error) {
	mounts, err := encodeColumnList("mounts", d.Mounts)
	if err != nil {
		return sandboxRow{}, err
	}
	env, err := encodeColumnMap("env", d.Env)
	if err != nil {
		return sandboxRow{}, err
	}
	ports, err := encodeColumnList("ports", d.Ports)
	if err != nil {
		return sandboxRow{}, err
	}
	effective, err := encodeColumnValue("limits", limits)
	if err != nil {
		return sandboxRow{}, err
	}
	declared, err := encodeColumnValue("declared_limits", d.Limits)
	if err != nil {
		return sandboxRow{}, err
	}
	preparation, err := encodePreparation(d.Preparation)
	if err != nil {
		return sandboxRow{}, err
	}
	return sandboxRow{
		TenantID:       tenantID,
		ID:             id,
		State:          rowStateRunning,
		IdempotencyKey: optionalText(d.IdempotencyKey),
		Image:          d.Image,
		UID:            int64(d.User.UID),
		GID:            int64(d.User.GID),
		Mounts:         mounts,
		Env:            env,
		Ports:          ports,
		Limits:         effective,
		Isolated:       d.Isolated,
		DeclaredLimits: declared,
		Calls:          d.Calls,
		Preparation:    preparation,
		CreatedAt:      at,
		UpdatedAt:      at,
	}, nil
}

// newLabelRows builds a sandbox's label rows ordered by key.
func newLabelRows(tenantID tenant.ID, sandboxID string, labels map[string]string) []labelRow {
	rows := make([]labelRow, 0, len(labels))
	for key, value := range labels {
		rows = append(rows, labelRow{TenantID: tenantID, SandboxID: sandboxID, Key: key, Value: value})
	}
	slices.SortFunc(rows, func(a, b labelRow) int {
		switch {
		case a.Key < b.Key:
			return -1
		case a.Key > b.Key:
			return 1
		default:
			return 0
		}
	})
	return rows
}

// declaredNoTimeout is the declared_timeout of a command that declared
// NoTimeout, apart from zero, which means no timeout was given.
const declaredNoTimeout = -1

// newCommandRow builds the row Run inserts: running, attempted and started at
// the given instant in epoch milliseconds. timeout is the value in force; the
// spec's own is kept apart for the idempotency comparison, as
// declaredNoTimeout when the spec declares NoTimeout.
func newCommandRow(tenantID tenant.ID, id, sandboxID string, spec sandbox.CommandSpec, timeout time.Duration,
	at int64,
) (commandRow, error) {
	argv, err := encodeColumnList("argv", spec.Argv)
	if err != nil {
		return commandRow{}, err
	}
	var tty *string
	if spec.TTY != nil {
		text, encodeErr := encodeColumnValue("tty", *spec.TTY)
		if encodeErr != nil {
			return commandRow{}, encodeErr
		}
		tty = &text
	}
	declared := spec.Timeout.Milliseconds()
	if spec.NoTimeout {
		declared = declaredNoTimeout
	}
	return commandRow{
		TenantID:        tenantID,
		ID:              id,
		SandboxID:       sandboxID,
		IdempotencyKey:  optionalText(spec.IdempotencyKey),
		Argv:            argv,
		Dir:             spec.Dir,
		Timeout:         timeout.Milliseconds(),
		DeclaredTimeout: declared,
		Stdin:           spec.Stdin,
		TTY:             tty,
		State:           rowCommandRunning,
		NoOutput:        spec.NoOutput,
		StartedAt:       at,
		AttemptedAt:     at,
	}, nil
}

// view is the caller-facing form of a row. Suspension details are set only for
// a suspended row and Published only for a running row that has had its
// addresses written, so a stale value left by an earlier state never reaches
// a caller. A destroyed row is a tombstone and has no view. A column that does
// not decode is an internal error and wraps no sentinel.
func (r sandboxRow) view(labels []labelRow) (sandbox.Sandbox, error) {
	if r.State != rowStateRunning && r.State != rowStateSuspended {
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: the row's state %q has no caller-facing form", r.ID, r.State)
	}
	declared, err := r.decodeDeclaration()
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	out := sandbox.Sandbox{
		ID:          r.ID,
		State:       sandbox.State(r.State),
		Image:       r.Image,
		User:        declared.user,
		Mounts:      declared.mounts,
		Ports:       declared.ports,
		Limits:      declared.limits,
		Isolated:    r.Isolated,
		Calls:       r.Calls,
		Preparation: declared.preparation,
		Arch:        r.Arch,
		CreatedAt:   time.UnixMilli(r.CreatedAt).UTC(),
		UpdatedAt:   time.UnixMilli(r.UpdatedAt).UTC(),
	}
	if r.IdempotencyKey != nil {
		out.IdempotencyKey = *r.IdempotencyKey
	}
	if len(labels) > 0 {
		out.Labels = make(map[string]string, len(labels))
		for _, l := range labels {
			out.Labels[l.Key] = l.Value
		}
	}
	if r.State == rowStateSuspended {
		out.SuspendReason = sandbox.SuspendReason(r.SuspendReason)
		if r.SuspendedAt != nil {
			at := time.UnixMilli(*r.SuspendedAt).UTC()
			out.SuspendedAt = &at
		}
	}
	if r.State == rowStateRunning && r.Published != nil {
		published, decodeErr := decodeColumnValue[[]sandbox.PublishedPort](r.ID, "published", *r.Published)
		if decodeErr != nil {
			return sandbox.Sandbox{}, decodeErr
		}
		if published == nil {
			published = []sandbox.PublishedPort{}
		}
		out.Published = published
	}
	return out, nil
}

// instance is what a backend needs to make this sandbox's compute instance run,
// with the generation the caller's acquisition reached and the supervisor
// programs to place in it.
func (r sandboxRow) instance(generation int64, supervisors map[string][]byte) (sandbox.Instance, error) {
	declared, err := r.decodeDeclaration()
	if err != nil {
		return sandbox.Instance{}, err
	}
	return sandbox.Instance{
		SandboxID:   r.ID,
		Image:       r.Image,
		User:        declared.user,
		Mounts:      declared.mounts,
		Env:         declared.env,
		Ports:       declared.ports,
		Limits:      declared.limits,
		Isolated:    r.Isolated,
		Preparation: declared.preparation,
		Generation:  generation,
		Supervisor:  supervisors,
	}, nil
}

type decodedDeclaration struct {
	user        sandbox.User
	mounts      []sandbox.Mount
	env         map[string]string
	ports       []sandbox.Port
	limits      sandbox.Limits
	preparation sandbox.Preparation
}

func (r sandboxRow) decodeDeclaration() (decodedDeclaration, error) {
	var out decodedDeclaration
	if r.UID < 0 || r.UID > math.MaxUint32 || r.GID < 0 || r.GID > math.MaxUint32 {
		return out, fmt.Errorf("sandbox %s: uid %d or gid %d is outside the range of a user identifier", r.ID, r.UID, r.GID)
	}
	out.user = sandbox.User{UID: uint32(r.UID), GID: uint32(r.GID)}
	var err error
	if out.mounts, err = decodeColumnList[sandbox.Mount](r.ID, "mounts", r.Mounts); err != nil {
		return out, err
	}
	if out.env, err = decodeColumnMap(r.ID, "env", r.Env); err != nil {
		return out, err
	}
	if out.ports, err = decodeColumnList[sandbox.Port](r.ID, "ports", r.Ports); err != nil {
		return out, err
	}
	if out.limits, err = decodeColumnValue[sandbox.Limits](r.ID, "limits", r.Limits); err != nil {
		return out, err
	}
	if out.preparation, err = decodePreparation(r.ID, r.Preparation); err != nil {
		return out, err
	}
	return out, nil
}

// encodePreparation stores a declaration without items as "{}", the column's
// default.
func encodePreparation(p sandbox.Preparation) (string, error) {
	if !declaresPreparation(p) {
		return "{}", nil
	}
	return encodeColumnValue("preparation", p)
}

// decodePreparation is the inverse of encodePreparation; no links decode to nil.
func decodePreparation(owner, text string) (sandbox.Preparation, error) {
	p, err := decodeColumnValue[sandbox.Preparation](owner, "preparation", text)
	if len(p.Links) == 0 {
		p.Links = nil
	}
	return p, err
}

// view is the caller-facing form of a command row. Reason is set only once the
// command has finished. A column that does not decode is an internal error and
// wraps no sentinel.
func (r commandRow) view() (sandbox.Command, error) {
	if r.State != rowCommandRunning && r.State != rowCommandFinished {
		return sandbox.Command{}, fmt.Errorf("command %s: the row's state %q is not a command state", r.ID, r.State)
	}
	argv, err := decodeColumnList[string](r.ID, "argv", r.Argv)
	if err != nil {
		return sandbox.Command{}, err
	}
	out := sandbox.Command{
		ID:        r.ID,
		SandboxID: r.SandboxID,
		Argv:      argv,
		Dir:       r.Dir,
		Timeout:   time.Duration(r.Timeout) * time.Millisecond,
		Stdin:     r.Stdin,
		State:     sandbox.CommandState(r.State),
		ExitCode:  int(r.ExitCode),
		NoOutput:  r.NoOutput,
		OOMKilled: r.OOMKilled,
		StartedAt: time.UnixMilli(r.StartedAt).UTC(),
	}
	if r.IdempotencyKey != nil {
		out.IdempotencyKey = *r.IdempotencyKey
	}
	if r.TTY != nil {
		size, decodeErr := decodeColumnValue[sandbox.TerminalSize](r.ID, "tty", *r.TTY)
		if decodeErr != nil {
			return sandbox.Command{}, decodeErr
		}
		out.TTY = &size
	}
	if r.State == rowCommandFinished {
		out.Reason = sandbox.Reason(r.Reason)
		if r.FinishedAt != nil {
			at := time.UnixMilli(*r.FinishedAt).UTC()
			out.FinishedAt = &at
		}
	}
	return out, nil
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// encodeColumnValue is the one encoding of a structured column: JSON text.
func encodeColumnValue(column string, v any) (string, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("sandbox row: encoding column %s: %w", column, err)
	}
	return string(body), nil
}

// encodeColumnList encodes a list; an empty list and a nil one are both "[]", so
// two declarations that differ only in that spelling store the same text.
func encodeColumnList[T any](column string, list []T) (string, error) {
	if len(list) == 0 {
		return "[]", nil
	}
	return encodeColumnValue(column, list)
}

// encodeColumnMap is encodeColumnList for a map: empty and nil are both "{}".
func encodeColumnMap(column string, m map[string]string) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	return encodeColumnValue(column, m)
}

// decodeColumnList decodes a list column; an empty list decodes to nil, the
// inverse of encodeColumnList.
func decodeColumnList[T any](owner, column, text string) ([]T, error) {
	list, err := decodeColumnValue[[]T](owner, column, text)
	if len(list) == 0 {
		return nil, err
	}
	return list, err
}

// decodeColumnMap is decodeColumnList for a map column.
func decodeColumnMap(owner, column, text string) (map[string]string, error) {
	m, err := decodeColumnValue[map[string]string](owner, column, text)
	if len(m) == 0 {
		return nil, err
	}
	return m, err
}

func decodeColumnValue[T any](owner, column, text string) (T, error) {
	var out T
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		var zero T
		return zero, fmt.Errorf("row %s: column %s does not decode: %w", owner, column, err)
	}
	return out, nil
}
