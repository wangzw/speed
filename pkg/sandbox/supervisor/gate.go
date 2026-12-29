//go:build linux

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func init() { runLeaderBody = gateRun }

const (
	// gateExitNotFound is the exit code when the program cannot be found.
	gateExitNotFound = 127
	// gateExitCannotRun is the exit code when the program or its working directory is there
	// but the command cannot be started in it.
	gateExitCannotRun = 126

	// gateDefaultPath is searched when the command's environment has no PATH.
	gateDefaultPath = "/usr/local/bin:/usr/bin:/bin"
)

// errGateNoInterpreter replaces the ENOENT execve reports for a program that is there: the
// interpreter its #! line names, or the loader of an ELF file, is missing.
var errGateNoInterpreter = errors.New("interpreter or loader not found")

// gateRun is the first process's body once it is released: it becomes the command.
func gateRun(spec runLeaderSpec) int {
	return gateExec(spec, os.Stderr, syscall.Exec)
}

// gateExec changes into the working directory, finds the program and replaces the process
// with it. It returns only when that failed, with the exit code to use: 126 for a working
// directory it cannot enter and for a program that is there but cannot be run, its
// interpreter or loader missing included, 127 for a program that is not there. The cause goes to stderr as one line, which the command's
// stderr stream records. There is no fallback to a shell.
func gateExec(spec runLeaderSpec, stderr io.Writer, execve func(path string, argv, env []string) error) int {
	if len(spec.Argv) == 0 {
		complain(stderr, "no program to run\n")
		return gateExitCannotRun
	}
	if err := os.Chdir(spec.Dir); err != nil {
		complain(stderr, "cannot change to the working directory: %s\n", gateReason(err))
		return gateExitCannotRun
	}
	name := spec.Argv[0]
	path, err := gateLookPath(name, spec.Env)
	if err == nil {
		err = execve(path, spec.Argv, spec.Env)
		if errors.Is(err, syscall.ENOENT) {
			if _, statErr := os.Stat(path); statErr == nil {
				err = errGateNoInterpreter
			}
		}
	}
	complain(stderr, "%s: %s\n", name, gateReason(err))
	return gateExitCodeForErrno(err)
}

// gateExitCodeForErrno maps the error of a lookup or an execve to the exit code: 127 for
// ENOENT and ENOTDIR, which mean the program or one of its path components is missing, 126
// for everything else. gateExec has already replaced an ENOENT for a program that is there
// with errGateNoInterpreter.
func gateExitCodeForErrno(err error) int {
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
		return gateExitNotFound
	}
	return gateExitCannotRun
}

// gateReason is the system's wording of err without the operation and path of a PathError.
func gateReason(err error) string {
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return errno.Error()
	}
	return err.Error()
}

// gateLookPath resolves name against the PATH of env, the command's environment. A name with
// a slash is used as it is. A candidate counts when it is a regular file with an execute
// bit. When none is found the error is EACCES if some candidate was there but not runnable,
// otherwise ENOENT.
func gateLookPath(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	pathValue, ok := gateEnvValue(env, "PATH")
	if !ok {
		pathValue = gateDefaultPath
	}
	denied := false
	for dir := range strings.SplitSeq(pathValue, ":") {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
		denied = true
	}
	if denied {
		return "", syscall.EACCES
	}
	return "", syscall.ENOENT
}

// gateEnvValue returns the value of the last NAME=value entry in env named name.
func gateEnvValue(env []string, name string) (string, bool) {
	value, found := "", false
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, name+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}
