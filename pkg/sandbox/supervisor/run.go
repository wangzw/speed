//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() { register(wire.SubRun, runHandle) }

const (
	// runExitCallFailed is the exit code of a call that failed: the request could not be read
	// or was invalid, the boot generation was unreadable, the record directory could not be
	// prepared, or the supervisor process did not report. No end frame is written with it.
	runExitCallFailed = 1

	// runRoleEnv selects the role of a re-executed program. It is set only on the child that
	// run starts and on the first process, and the role entries remove it from their own
	// environment, so a command never sees it. Its value is one of the runRole constants.
	runRoleEnv = "SPEED_SUPERVISOR_ROLE"
	// runRoleSupervisor is the process run starts and leaves behind to supervise one command.
	runRoleSupervisor = "supervisor"
	// runRoleLeader is the first process of a command: it waits for its release, then
	// becomes the command.
	runRoleLeader = "leader"

	// runPlanFD and runReportFD are the descriptors a supervisor process finds its plan and
	// its report pipe on. runLeaderFD is the one a first process finds its spec and release on.
	runPlanFD   = 3
	runReportFD = 4
	runLeaderFD = 3

	// runPlanLimit and runLeaderSpecLimit bound what a role reads from its pipe.
	runPlanLimit       = 4 << 20
	runLeaderSpecLimit = 8 << 20

	// runWorkDirWait is how long run waits for idle to write the workdir file, polling every
	// runWorkDirPoll.
	runWorkDirWait = 2 * time.Second
	runWorkDirPoll = 50 * time.Millisecond

	runDirMode os.FileMode = 0o750
)

// runReport is the single byte a supervisor process writes on its report pipe.
type runReport byte

const (
	// runReportStarted means the command was claimed and started.
	runReportStarted runReport = 'S'
	// runReportAbandoned means another call had already claimed the command, so nothing started.
	runReportAbandoned runReport = 'A'
)

// runSelf says how run re-executes the program. Production uses the program's own path and
// wire.Args(wire.SubRun, id); a test points it at the test binary.
type runSelf struct {
	Path string
	Args []string
	// Env holds further NAME=value entries for the child, after the inherited environment.
	Env []string
}

// command returns a command that runs the program in the given role, with the inherited
// environment, Env and the role variable.
func (s runSelf) command(role string) *exec.Cmd {
	cmd := exec.Command(s.Path, s.Args...) //nolint:gosec // G204: the path is this program's own executable.
	env := append(os.Environ(), s.Env...)
	cmd.Env = append(env, runRoleEnv+"="+role)
	return cmd
}

// runConfig holds what the run handler takes from the environment, so the code below takes
// it as parameters. The handler binds it to the production values.
type runConfig struct {
	// Root is the record directory.
	Root string
	// GenerationPath is the file holding the boot generation.
	GenerationPath string
	Self           runSelf
	// Sleep waits for one poll interval of the workdir wait; tests replace it.
	Sleep func(time.Duration)
}

// runSupervisorPlan is what run hands the supervisor process through its plan pipe: the
// request and everything run decided. Nothing of it appears in arguments or environment.
type runSupervisorPlan struct {
	Root      string          `json:"root"`
	CommandID string          `json:"command_id"`
	Dir       string          `json:"dir"`
	Self      runSelf         `json:"self"`
	Request   wire.RunRequest `json:"request"`
}

// runLeaderSpec is what a supervisor process hands the first process: the program line, the
// complete environment of the command and the directory to run it in.
type runLeaderSpec struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
	Dir  string   `json:"dir"`
}

// runSupervisorBody and runLeaderBody are the bodies of the two roles. supervise.go and
// gate.go set them in init; a role whose body is not set fails.
//
// The supervisor body gets the plan and a report function that sends the one report byte
// and closes the report pipe; ending without reporting tells run the start failed. The
// leader body gets the spec once the supervisor has released it, with the pipe closed and
// the role variable removed; it returns only when it could not become the command, with the
// exit code to use.
var (
	runSupervisorBody func(ctx context.Context, plan runSupervisorPlan, report func(runReport)) int
	runLeaderBody     func(spec runLeaderSpec) int
)

// runSendLeaderSpec writes the first process's spec as a header frame. The supervisor calls it
// and then runReleaseLeader once the claim is made; closing the pipe without the release
// makes the first process exit. A spec can be large, so the caller writes it from a goroutine.
func runSendLeaderSpec(w io.Writer, spec runLeaderSpec) error {
	p, err := wire.EncodeHeader(spec)
	if err != nil {
		return err
	}
	return wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: p})
}

// runReleaseLeader lets the first process go ahead.
func runReleaseLeader(w io.Writer) error {
	return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
}

// runHandle is the run subcommand. With the role variable unset it is the call the manager
// makes; with it set the same program is a supervisor process or a first process.
func runHandle(ctx context.Context, inv invocation) int {
	switch role := os.Getenv(runRoleEnv); role {
	case "":
		self, err := os.Executable()
		if err != nil {
			complain(inv.Stderr, "run: cannot locate the program\n")
			return runExitCallFailed
		}
		return runExecute(ctx, runConfig{
			Root:           inv.Root,
			GenerationPath: wire.GenerationPath,
			Self:           runSelf{Path: self, Args: wire.Args(wire.SubRun, inv.CommandID)},
			Sleep:          time.Sleep,
		}, inv)
	case runRoleSupervisor:
		_ = os.Unsetenv(runRoleEnv)
		unix.CloseOnExec(runPlanFD)
		unix.CloseOnExec(runReportFD)
		return runSupervisorMain(ctx, runSupervisorBody,
			os.NewFile(runPlanFD, "plan"), os.NewFile(runReportFD, "report"), inv.Stderr)
	case runRoleLeader:
		_ = os.Unsetenv(runRoleEnv)
		unix.CloseOnExec(runLeaderFD)
		return runLeaderMain(runLeaderBody, os.NewFile(runLeaderFD, "leader"), inv.Stderr)
	default:
		complain(inv.Stderr, "run: unknown role\n")
		return runExitCallFailed
	}
}

// runSupervisorMain is the supervisor role's entry: it reads the plan to its end, closes
// the plan pipe and calls body. It closes the report pipe when body returns.
func runSupervisorMain(ctx context.Context, body func(context.Context, runSupervisorPlan, func(runReport)) int,
	planPipe io.ReadCloser, reportPipe io.WriteCloser, stderr io.Writer,
) int {
	data, err := io.ReadAll(io.LimitReader(planPipe, runPlanLimit+1))
	_ = planPipe.Close()
	var plan runSupervisorPlan
	if err != nil || len(data) > runPlanLimit || wire.DecodeHeader(data, &plan) != nil || plan.Request.Validate() != nil {
		_ = reportPipe.Close()
		complain(stderr, "run: the supervisor plan is unusable\n")
		return runExitCallFailed
	}
	if body == nil {
		_ = reportPipe.Close()
		complain(stderr, "run: no supervisor body\n")
		return runExitCallFailed
	}
	var reported bool
	report := func(r runReport) {
		if reported {
			return
		}
		reported = true
		_, _ = reportPipe.Write([]byte{byte(r)})
		_ = reportPipe.Close()
	}
	code := body(ctx, plan, report)
	if !reported {
		_ = reportPipe.Close()
	}
	return code
}

// runLeaderMain is the first process's entry: it reads the spec frame and waits for the
// release frame. A pipe that closes first, or a frame that is not the release, ends the
// process with exit code 1, which nothing records. After the release it closes the pipe
// and calls body.
func runLeaderMain(body func(runLeaderSpec) int, pipe io.ReadCloser, stderr io.Writer) int {
	spec, released := runReadLeaderSpec(pipe)
	_ = pipe.Close()
	if !released {
		return runExitCallFailed
	}
	if body == nil {
		complain(stderr, "run: no first process body\n")
		return runExitCallFailed
	}
	return body(spec)
}

func runReadLeaderSpec(r io.Reader) (spec runLeaderSpec, released bool) {
	f, err := wire.ReadFrame(r, runLeaderSpecLimit)
	if err != nil || f.Kind != wire.KindHeader || wire.DecodeHeader(f.Payload, &spec) != nil {
		return spec, false
	}
	f, err = wire.ReadFrame(r, runLeaderSpecLimit)
	return spec, err == nil && f.Kind == wire.KindEnd
}

// runExecute is the manager's call: it validates the request, prepares the command's record
// directory and starts the supervisor process. It returns the exit code of the call.
func runExecute(ctx context.Context, cfg runConfig, inv invocation) int {
	req, err := runReadRequest(inv.Stdin)
	if err != nil {
		complain(inv.Stderr, "run: the request is unusable\n")
		return runExitCallFailed
	}
	generation, err := persistReadGeneration(cfg.GenerationPath)
	if err != nil {
		complain(inv.Stderr, "run: the boot generation is unreadable\n")
		return runExitCallFailed
	}
	if req.Generation < generation {
		return runRespond(inv, wire.CodeStaleGeneration)
	}
	created, err := runCreateCommandDir(cfg.Root, inv.CommandID, generation)
	if err != nil {
		complain(inv.Stderr, "run: the command directory cannot be prepared\n")
		return runExitCallFailed
	}
	if !created {
		return runRespond(inv, wire.CodeOK)
	}
	plan := runSupervisorPlan{
		Root:      cfg.Root,
		CommandID: inv.CommandID,
		Dir:       runResolveDir(cfg.Root, req.Dir, cfg.Sleep),
		Self:      cfg.Self,
		Request:   req,
	}
	if err := runStartSupervisor(ctx, cfg.Self, plan); err != nil {
		complain(inv.Stderr, "run: the supervisor did not report\n")
		return runExitCallFailed
	}
	return runRespond(inv, wire.CodeOK)
}

// runReadRequest reads the header frame and the end frame that follows it.
func runReadRequest(r io.Reader) (wire.RunRequest, error) {
	var req wire.RunRequest
	bad := errors.New("malformed request")
	f, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || f.Kind != wire.KindHeader || wire.DecodeMessage(f.Payload, &req) != nil {
		return req, bad
	}
	f, err = wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || f.Kind != wire.KindEnd {
		return req, bad
	}
	return req, nil
}

// runRespond writes the response and the end frame.
func runRespond(inv invocation, code wire.Code) int {
	p, err := wire.EncodeMessage(wire.RunResponse{Code: code})
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: p})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "run: the response could not be written\n")
		return runExitCallFailed
	}
	return 0
}

// runCreateCommandDir makes <root>/commands/<id> with mkdir, so of two calls for the same
// command one wins, then the two stream directories and the boot file holding generation.
// created is false when the directory already existed, which means the command was started
// before and nothing more is to be done.
func runCreateCommandDir(root, id string, generation int64) (bool, error) {
	commands := filepath.Join(root, wire.CommandsDir)
	if err := os.Mkdir(commands, runDirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return false, err
	}
	info, err := os.Lstat(commands)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s is not a directory", wire.CommandsDir)
	}
	dir := wire.CommandDir(root, id)
	if err := os.Mkdir(dir, runDirMode); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	for _, stream := range []string{wire.StdoutDir, wire.StderrDir} {
		if err := os.Mkdir(filepath.Join(dir, stream), runDirMode); err != nil {
			return false, err
		}
	}
	if err := persistWriteFile(filepath.Join(dir, wire.BootFile), wire.EncodeBoot(generation)); err != nil {
		return false, err
	}
	return true, nil
}

// runResolveDir returns the directory the command runs in: dir when it is set, otherwise the
// mirrored working directory idle recorded. When idle has not written it yet, the wait is
// at most runWorkDirWait, after which the directory is "/".
func runResolveDir(root, dir string, sleep func(time.Duration)) string {
	if dir != "" {
		return dir
	}
	found, ok := persistReadWorkDir(root)
	for waited := time.Duration(0); !ok && waited < runWorkDirWait; waited += runWorkDirPoll {
		sleep(runWorkDirPoll)
		found, ok = persistReadWorkDir(root)
	}
	return found
}

// runStartSupervisor re-executes the program as a supervisor process in a new session with
// no standard streams, hands it the plan through a pipe and waits for its report. Either
// report counts as success. A report pipe that closes without one is an error.
func runStartSupervisor(ctx context.Context, self runSelf, plan runSupervisorPlan) error {
	payload, err := wire.EncodeHeader(plan)
	if err != nil {
		return err
	}
	planR, planW, err := os.Pipe()
	if err != nil {
		return err
	}
	reportR, reportW, err := os.Pipe()
	if err != nil {
		_ = planR.Close()
		_ = planW.Close()
		return err
	}
	defer func() { _ = reportR.Close() }()
	cmd := self.command(runRoleSupervisor)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{planR, reportW}
	err = cmd.Start()
	_ = planR.Close()
	_ = reportW.Close()
	if err != nil {
		_ = planW.Close()
		return err
	}
	go func() { _ = cmd.Wait() }()
	go func() {
		_, _ = planW.Write(payload)
		_ = planW.Close()
	}()

	got := make(chan runReport, 1)
	go func() {
		var b [1]byte
		if n, _ := reportR.Read(b[:]); n == 1 {
			got <- runReport(b[0])
			return
		}
		close(got)
	}()
	select {
	case r, ok := <-got:
		if !ok || (r != runReportStarted && r != runReportAbandoned) {
			return errors.New("no report")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
