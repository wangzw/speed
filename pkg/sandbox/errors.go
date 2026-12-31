package sandbox

import "errors"

// The sentinels of this capability. Callers match them with errors.Is.
var (
	// ErrSandboxNotFound is the answer for a sandbox this tenant cannot see:
	// an unknown id, another tenant's sandbox and a destroyed one are alike.
	ErrSandboxNotFound = errors.New("sandbox: sandbox not found")
	// ErrCommandNotFound is the answer for a command this tenant cannot see,
	// including one whose sandbox was destroyed.
	ErrCommandNotFound = errors.New("sandbox: command not found")
	// ErrStateConflict means the state of the sandbox or command does not
	// allow the action.
	ErrStateConflict = errors.New("sandbox: state conflict")
	// ErrCommandsRunning means commands are running in the sandbox, so
	// Suspend is refused.
	ErrCommandsRunning = errors.New("sandbox: commands running")
	// ErrSandboxBusy means another operation that changes the compute
	// instance holds the sandbox; retry later.
	ErrSandboxBusy = errors.New("sandbox: sandbox busy")
	// ErrIdempotencyConflict means the idempotency key is taken by a sandbox
	// with a different declaration or a command with different content.
	ErrIdempotencyConflict = errors.New("sandbox: idempotency conflict")
	// ErrQuotaExceeded means the tenant's number of running sandboxes is at
	// its limit.
	ErrQuotaExceeded = errors.New("sandbox: quota exceeded")
	// ErrCapacityExceeded means the deployment's number of running sandboxes
	// is at its limit.
	ErrCapacityExceeded = errors.New("sandbox: capacity exceeded")
	// ErrImageNotAllowed means the image is not on the allow list.
	ErrImageNotAllowed = errors.New("sandbox: image not allowed")
	// ErrImageUnusable means the image cannot be fetched, is not a Linux
	// image, or the root directory, SupervisorDir, RecordDir, ScratchDir or an
	// existing supervisor program in the compute instance does not meet the
	// requirements.
	ErrImageUnusable = errors.New("sandbox: image unusable")
	// ErrMountNotAllowed means a mount source is undeclared, the path leaves
	// the source's root through a symbolic link, the mount location in the
	// sandbox has been replaced by a symbolic link, or the path to mount does
	// not exist.
	ErrMountNotAllowed = errors.New("sandbox: mount not allowed")
	// ErrInvalidRequest means the declaration or request is malformed.
	ErrInvalidRequest = errors.New("sandbox: invalid request")
	// ErrFileNotFound means the path of ReadFile or the parent directory of
	// WriteFile does not exist.
	ErrFileNotFound = errors.New("sandbox: file not found")
	// ErrSupervisorUnavailable means no supervisor program matches the
	// compute instance's architecture, or it cannot be reached after being
	// placed in the instance.
	ErrSupervisorUnavailable = errors.New("sandbox: supervisor unavailable")
	// ErrRuntimeUnavailable means the backend is absent, unreachable, or a
	// backend call failed.
	ErrRuntimeUnavailable = errors.New("sandbox: runtime unavailable")
	// ErrInvalidConfig means the configuration cannot run.
	ErrInvalidConfig = errors.New("sandbox: invalid config")
)
