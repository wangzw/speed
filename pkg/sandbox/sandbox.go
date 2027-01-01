// Package sandbox is the agent sandbox capability's interface package. It
// carries the contract types, the Sandboxes and Pinger interfaces a caller
// takes up, the Runtime interface a backend implements, the image allow-list
// decision, the sentinels, the in-instance path constants and the audit event
// type names. It registers no module.
package sandbox

import (
	"context"
	"io"
	"io/fs"
	"time"
)

// Sandboxes is the lifecycle interface of sandboxes and their commands,
// delivered exclusively by the sandbox.manager module. The tenant always comes
// from ctx.
type Sandboxes interface {
	Create(ctx context.Context, d Declaration) (Sandbox, error)
	Get(ctx context.Context, id string) (Sandbox, error)
	List(ctx context.Context, q ListQuery) ([]Sandbox, error)
	Suspend(ctx context.Context, id string, opts SuspendOptions) error
	Resume(ctx context.Context, id string) error
	Destroy(ctx context.Context, id string) error

	Run(ctx context.Context, id string, spec CommandSpec) (Command, error)
	Command(ctx context.Context, commandID string) (Command, error)
	Output(ctx context.Context, commandID string, q OutputQuery) (OutputReader, error)
	DiscardOutput(ctx context.Context, commandID string) error
	Cancel(ctx context.Context, commandID string) error
	Commands(ctx context.Context, id string, q CommandQuery) ([]Command, error)
	// WriteInput writes the bytes of r to the command's standard input and
	// returns the number of bytes written; with closeAfter true it closes the
	// standard input once written. r may be nil.
	WriteInput(ctx context.Context, commandID string, r io.Reader, closeAfter bool) (int64, error)
	Resize(ctx context.Context, commandID string, size TerminalSize) error

	// WriteFile writes the size bytes of r to path inside the sandbox. path
	// must be a clean absolute path, with no trailing slash, "." or ".."
	// element or repeated slash; any other path answers ErrInvalidRequest.
	WriteFile(ctx context.Context, id, path string, r io.Reader, size int64, opts WriteOptions) error
	ReadFile(ctx context.Context, id, path string) (io.ReadCloser, error)
	// RemoveFile removes path inside the sandbox. It succeeds when the path
	// or its parent does not exist. path must be a clean absolute path, with
	// no trailing slash, "." or ".." element or repeated slash; any other
	// path answers ErrInvalidRequest.
	RemoveFile(ctx context.Context, id, path string) error
}

// Pinger reports whether the backend is reachable now. The sandbox.manager
// module delivers it exclusively, beside Sandboxes.
type Pinger interface {
	// Ping asks the backend once and answers nil, or an error wrapping
	// ErrRuntimeUnavailable, and ctx's error as well when ctx ended. It reads
	// no stored state and no tenant, and ends within the exec-timeout setting.
	// With the Docker backend a /_ping status outside 200 to 399 fails the
	// probe. A nil answer says only that the backend answered the probe
	// successfully, not that anything else, such as creating a compute
	// instance, is available.
	Ping(ctx context.Context) error
}

// WriteOptions are the options of WriteFile; the zero value is the default.
type WriteOptions struct {
	// Mode is the permission bits of the new file; zero takes 0644 and then
	// the run identity's mask. Bits beyond the permission bits are refused.
	Mode fs.FileMode
	// Parents true creates the directories missing on the path.
	Parents bool
}

// State is the lifecycle state of a sandbox.
type State string

const (
	// StateRunning holds a quota slot and can execute commands; while being
	// created or resumed the compute instance may not be ready yet.
	StateRunning State = "running"
	// StateSuspended uses no CPU or memory and cannot execute commands.
	StateSuspended State = "suspended"
)

// SuspendOptions are the options of Suspend.
type SuspendOptions struct {
	// Force suspends without refusing because commands are running: the
	// compute instance is released anyway and those commands are recorded as
	// lost.
	Force bool
}

// SuspendReason says why a sandbox is suspended.
type SuspendReason string

const (
	// SuspendRequested is the caller's Suspend.
	SuspendRequested SuspendReason = "requested"
	// SuspendForced is the caller's Suspend with Force.
	SuspendForced SuspendReason = "forced"
	// SuspendInstanceLost means reconciliation found the compute instance no
	// longer running.
	SuspendInstanceLost SuspendReason = "instance-lost"
)

// Declaration is what a caller states to create a sandbox.
type Declaration struct {
	// IdempotencyKey is optional and unique among the tenant's undestroyed
	// sandboxes.
	IdempotencyKey string
	Image          string
	User           User
	Mounts         []Mount
	// Env is stored encrypted and kept in the compute instance's
	// configuration.
	Env map[string]string
	// Ports are the ports to publish; empty publishes none.
	Ports  []Port
	Limits Limits
	// Isolated true makes the sandbox unreachable from other sandboxes;
	// outbound traffic is unaffected. False lets it reach the other sandboxes
	// that are not isolated.
	Isolated bool
	// Calls true lets processes in the sandbox send requests to business
	// modules through CallPath.
	Calls bool
	// Preparation is what the backend writes as root before every start of
	// the compute instance; the zero value writes nothing. A declaration that
	// carries any item is refused with ErrInvalidRequest when the backend's
	// Capabilities do not report Preparation.
	Preparation Preparation
	// Labels are opaque to this capability.
	Labels map[string]string
}

// Protocol is a transport protocol of a published port.
type Protocol string

const (
	TCP Protocol = "tcp"
	UDP Protocol = "udp"
)

// Port is one port inside a sandbox to publish.
type Port struct {
	Port uint16
	// Protocol empty means tcp.
	Protocol Protocol
}

// PublishedPort is the address at which a published port is reachable from
// outside the sandbox.
type PublishedPort struct {
	Port     uint16
	Protocol Protocol
	// Host is the address the backend gives.
	Host string
	// HostPort is allocated by the backend; the caller cannot choose it.
	HostPort uint16
}

// User is the run identity of a sandbox.
type User struct {
	UID uint32
	GID uint32
}

// Mount mounts a path of a declared source into a sandbox.
type Mount struct {
	// Source is the name of the mount source.
	Source string
	// SubPath is a relative path under the source, naming a directory or a
	// single file; empty means the source's root.
	SubPath string
	// Target is an absolute path inside the sandbox.
	Target   string
	ReadOnly bool
}

// Preparation lists the root-owned entries a backend writes into a compute
// instance before every start of it, so that programs mounted read-only run as
// if installed. It is fixed at Create.
type Preparation struct {
	// Passwd, when set, adds an /etc/passwd entry for the run identity; an
	// existing entry for its uid is left alone.
	Passwd *PasswdEntry
	// Links are symbolic links under LinkDir.
	Links []Link
}

// PasswdEntry holds the fields of an /etc/passwd entry the caller chooses. The
// uid and gid are Declaration.User's, the password field is "x" and the comment
// field is empty.
type PasswdEntry struct {
	// Name starts with a lower-case letter or an underscore, continues with
	// lower-case letters, digits, underscores or hyphens, and has at most 32
	// bytes.
	Name string
	// Home and Shell are clean absolute paths with no colon and no control
	// character. The backend does not create Home.
	Home  string
	Shell string
}

// Link is one symbolic link under LinkDir.
type Link struct {
	// Name is one path segment: not empty, not "." or "..", with no slash and
	// no control character, and at most 255 bytes.
	Name string
	// Target is the link's content: a clean absolute path whose innermost
	// enclosing mount is read-only.
	Target string
}

// Limits are the resource limits of a sandbox. A zero CPUMillis, MemoryBytes
// or PIDs takes the default from the settings, and a zero default means no
// limit; DiskBytes has no default. Defaults are fixed at creation, and
// Sandbox.Limits holds the values in effect afterwards: when the backend does
// not honour a disk limit, its DiskBytes is zero.
type Limits struct {
	// CPUMillis is in thousandths of a CPU.
	CPUMillis   int64
	MemoryBytes int64
	PIDs        int64
	// DiskBytes takes effect only when the backend honours it; see
	// Capabilities.
	DiskBytes int64
}

// Sandbox is the state of one sandbox.
type Sandbox struct {
	ID    string
	State State
	// SuspendReason and SuspendedAt are set when State is suspended.
	SuspendReason  SuspendReason
	SuspendedAt    *time.Time
	IdempotencyKey string
	Image          string
	User           User
	Mounts         []Mount
	// Ports are the ports declared for publishing.
	Ports []Port
	// Published holds the current address of each port, only while running.
	Published   []PublishedPort
	Limits      Limits
	Isolated    bool
	Calls       bool
	Preparation Preparation
	// Arch is the processor architecture of the compute instance, spelled as
	// GOARCH; it is empty until a compute instance has been created.
	Arch      string
	Labels    map[string]string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ListQuery selects the sandboxes List returns.
type ListQuery struct {
	// Labels must each be equal.
	Labels map[string]string
	Limit  int
	// After is the ID of the last sandbox of the previous page; empty starts
	// from the beginning.
	After string
}

// CommandSpec declares a command to run in a sandbox.
type CommandSpec struct {
	// IdempotencyKey is optional and unique among the sandbox's commands.
	IdempotencyKey string
	Argv           []string
	// Dir is the working directory; empty means the image's working directory.
	Dir string
	// Env is handed only to this command's process and is not stored.
	Env map[string]string
	// Timeout zero takes the command-timeout setting, unless NoTimeout is true.
	Timeout time.Duration
	// NoTimeout true runs the command with no time limit, whatever
	// command-timeout says, and the setting is not read; Timeout must then be
	// zero, or Run answers ErrInvalidRequest.
	NoTimeout bool
	// Stdin true makes the command's standard input an open pipe, written
	// through WriteInput and closed explicitly. False connects it to the null
	// device.
	Stdin bool
	// NoOutput true does not keep the command's output: it is read as usual
	// and then discarded.
	NoOutput bool
	// TTY non-nil runs the command in a pseudo-terminal of this size: standard
	// input, stdout and stderr are all attached to the terminal and the output
	// is one stream recorded under Stdout. Nil allocates no terminal.
	TTY *TerminalSize
}

// TerminalSize is the size of a pseudo-terminal.
type TerminalSize struct {
	Rows uint16
	Cols uint16
}

// CommandState is the state of a command.
type CommandState string

const (
	CommandRunning  CommandState = "running"
	CommandFinished CommandState = "finished"
)

// Reason says how a finished command ended.
type Reason string

const (
	// ReasonExited means the process ended by itself; see Command.ExitCode.
	ReasonExited Reason = "exited"
	// ReasonTimeout means it was ended after its timeout.
	ReasonTimeout Reason = "timeout"
	// ReasonCancelled means it was ended by Cancel.
	ReasonCancelled Reason = "cancelled"
	// ReasonOOM means its first process was ended by the out-of-memory killer.
	ReasonOOM Reason = "oom"
	// ReasonDestroyed means it ended with the sandbox's destruction. It is
	// recorded only in the store: a command whose sandbox is destroyed does
	// not exist for the caller.
	ReasonDestroyed Reason = "destroyed"
	// ReasonLost means the command never started, or its session holds no
	// process and its exit status cannot be known.
	ReasonLost Reason = "lost"
)

// Command is the state of one command.
type Command struct {
	ID             string
	SandboxID      string
	IdempotencyKey string
	Argv           []string
	Dir            string
	// Timeout is the value in effect; zero means no limit.
	Timeout time.Duration
	Stdin   bool
	// TTY is the size as declared.
	TTY   *TerminalSize
	State CommandState
	// Reason is set when State is finished.
	Reason Reason
	// ExitCode is meaningful when Reason is exited.
	ExitCode int
	NoOutput bool
	// OOMKilled true means an out-of-memory kill happened in the sandbox
	// while the command ran; the victim may be a child process of this
	// command or a process of another command in the same sandbox.
	OOMKilled  bool
	StartedAt  time.Time
	FinishedAt *time.Time
}

// CommandQuery selects the commands Commands returns.
type CommandQuery struct {
	// State empty does not filter by state.
	State CommandState
	Limit int
	// After is the ID of the last command of the previous page; empty starts
	// from the beginning.
	After string
	// IdempotencyKey non-empty selects only the command of the sandbox that
	// holds this key, so at most one command is returned, and none when no
	// command holds it. The query never starts a command.
	IdempotencyKey string
}

// Stream names one output stream of a command.
type Stream string

const (
	Stdout Stream = "stdout"
	Stderr Stream = "stderr"
)

// OutputReader returns the bytes of one stream. The bytes one Read returns are
// contiguous in the stream and never span a gap. Offset is the position
// reading has reached: the requested offset at first, then just past the last
// byte returned or past deleted output a Read skipped. It changes only in
// Read, never decreases and does not block. After a Read returns n bytes they
// start at Offset() - n; a start ahead of the earlier Offset means the output
// in between has been deleted, and after Read returns io.EOF, an Offset past
// the last byte returned means the end of the stream has been deleted.
type OutputReader interface {
	io.ReadCloser
	Offset() int64
}

// OutputQuery selects the output Output returns.
type OutputQuery struct {
	Stream Stream
	// Offset is the byte offset to read from.
	Offset int64
	// Follow reads until the command has finished and its output is read.
	Follow bool
}

// Runtime is the backend interface: the creation, release and removal of
// compute instances and the execution of commands pass through it.
type Runtime interface {
	Name() string
	// Capabilities says which optional features the backend honours under its
	// current configuration.
	Capabilities() Capabilities
	// Ensure makes the sandbox's compute instance exist and run, with the
	// image, identity, mounts, environment, ports and limits of inst, and
	// returns the current address of each published port and the instance's
	// architecture. Before every start of the instance, Instance.Generation is
	// written to GenerationPath and, by a backend whose Capabilities report
	// Preparation, Instance.Preparation is written; on return the matching
	// entry of Instance.Supervisor is at the path SupervisorPath gives, and the
	// entries already there are left alone.
	Ensure(ctx context.Context, inst Instance) (EnsureResult, error)
	// Release stops the compute instance from using CPU and memory. The record
	// directory and mount contents are unaffected. It succeeds when the
	// instance does not exist.
	Release(ctx context.Context, sandboxID string) error
	// Remove deletes the compute instance and the record directory. It is
	// idempotent.
	Remove(ctx context.Context, sandboxID string) error
	// Exec runs a command inside the running compute instance as the sandbox's
	// run identity, waits for it to end and returns the exit code. Background
	// processes it leaves behind keep running after Exec returns. When ctx
	// ends or the calling process exits, Exec closes that process's standard
	// input and does not end it. When the process did not start it returns an
	// error rather than an exit code; the error wraps ErrSupervisorUnavailable
	// when the file to execute is not in the compute instance, and other
	// causes do not use that sentinel. An instance that is not running
	// answers ErrRuntimeUnavailable.
	Exec(ctx context.Context, sandboxID string, req ExecRequest) (int, error)
	// Observe lists every compute instance under this deployment and whether
	// it is running, including stopped ones and ones of which only the record
	// directory remains.
	Observe(ctx context.Context) ([]Observed, error)
	// Ping asks the backend whether it takes calls now and answers nil, or an
	// error wrapping ErrRuntimeUnavailable. It touches no compute instance.
	Ping(ctx context.Context) error
}

// EnsureResult is the result of Runtime.Ensure.
type EnsureResult struct {
	// Ports is the current address of each published port.
	Ports []PublishedPort
	// Arch is the processor architecture of the compute instance, spelled as
	// GOARCH.
	Arch string
}

// CallHandler serves the requests sent under one service name. Business
// modules each deliver their own, side by side.
type CallHandler interface {
	// Service is the service name the handler serves.
	Service() string
	// HandleCall answers one request from the sandbox sandboxID.
	HandleCall(ctx context.Context, sandboxID string, request []byte) ([]byte, error)
}

// Capabilities says which optional features a backend honours.
type Capabilities struct {
	// DiskLimit means Limits.DiskBytes is honoured.
	DiskLimit bool
	// Isolation means Isolated is honoured.
	Isolation bool
	// Preparation means Declaration.Preparation is honoured: Ensure writes
	// Instance.Preparation before every start of the instance.
	Preparation bool
}

// Instance is what a backend needs to make a compute instance run.
type Instance struct {
	SandboxID string
	Image     string
	User      User
	Mounts    []Mount
	Env       map[string]string
	Ports     []Port
	Limits    Limits
	Isolated  bool
	// Preparation is the declaration's; a backend sees items only when its
	// Capabilities report Preparation.
	Preparation Preparation
	// Generation is the sequence number of the sandbox row's current
	// acquisition.
	Generation int64
	// Supervisor holds the supervisor program per architecture, keyed by the
	// GOARCH spelling. The backend takes the one matching the instance's
	// architecture.
	Supervisor map[string][]byte
}

// ExecRequest is a command for Runtime.Exec.
type ExecRequest struct {
	Argv   []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Observed is one compute instance a backend reports.
type Observed struct {
	SandboxID string
	Running   bool
}
