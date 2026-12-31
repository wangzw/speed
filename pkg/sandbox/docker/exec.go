package docker

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/sandbox"
)

// execNotFoundExitCode is the exit code the daemon reports for a process that did not start
// because the file to execute is not in the container.
const execNotFoundExitCode = 127

// Exec runs req.Argv in the sandbox's running container through calls.Exec, which carries the
// attachment, the standard input and the context's semantics, and returns the exit code.
//
// A process that did not start is an error, not an exit code: a process id of zero with exit code
// 127 wraps sandbox.ErrSupervisorUnavailable, any other process that did not start does not. A
// container that is not running refuses the exec, which wraps sandbox.ErrRuntimeUnavailable.
//
// A call may last as long as the container runs: the backend sets no time limit on it and sends
// nothing to keep the connection alive. When the container is stopped or removed the daemon ends
// the stream and Exec returns at once, with the exit code if the daemon can still report one and
// otherwise with an error wrapping sandbox.ErrRuntimeUnavailable. A caller that holds a call open
// for the life of the instance takes either return as the connection ending and does not tell
// them apart.
func (r *dockerRuntime) Exec(ctx context.Context, sandboxID string, req sandbox.ExecRequest) (int, error) {
	res, err := r.calls.Exec(ctx, sandboxID, containerName(r.deployment, sandboxID), req)
	if err != nil {
		return 0, err
	}
	if res.PID == 0 {
		if res.ExitCode == execNotFoundExitCode {
			return 0, fmt.Errorf("%w: the file to execute is not in the container", sandbox.ErrSupervisorUnavailable)
		}
		return 0, fmt.Errorf("%s: the process did not start, exit code %d", opExec, res.ExitCode)
	}
	return res.ExitCode, nil
}
