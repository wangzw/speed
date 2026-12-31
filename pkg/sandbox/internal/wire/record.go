package wire

import (
	"fmt"
	"path/filepath"
	"strconv"
)

// Paths inside the sandbox. They carry the same values as the constants of the
// root package. The functions below take the record directory's root as an
// argument; RecordDir is only the production default.
const (
	RecordDir      = "/.speed-sandbox-record"
	SupervisorDir  = "/.speed-sandbox"
	GenerationPath = SupervisorDir + "/generation"
	// CallPath is the program a process in the sandbox runs to send a request out.
	CallPath = SupervisorDir + "/call"
)

// Names inside the record directory. CommandsDir, BootFile, ClaimFile,
// StatusFile, StdoutDir, StderrDir and WorkDirFile, and the position of the
// command directory, are fixed across versions: a supervisor of any age reads and writes them. The
// other names follow the compatibility rule of their formats.
const (
	CommandsDir = "commands"
	BootFile    = "boot"
	ClaimFile   = "claim"
	StatusFile  = "status"
	ProcFile    = "proc"
	CtlSocket   = "ctl"
	// CallsSocket is the socket serve-calls listens on, directly under the record
	// directory's root. Its name and the messages that cross it, see WriteSocketRequest and
	// WriteSocketReply, are fixed across versions: call and serve-calls may be of different ones.
	CallsSocket = "calls"
	// The stream directories and the segment names inside them are fixed because any
	// version of idle must read them to measure the streams' lengths when it declares a
	// command lost.
	StdoutDir = "stdout"
	StderrDir = "stderr"

	// WorkDirFile sits directly under the record directory's root, not under
	// commands. idle writes its working directory there and run reads it when
	// the request's Dir is empty. The content is the absolute path as text,
	// without a trailing newline; a missing file or content that is not an
	// absolute path means "/". The format is fixed across versions.
	WorkDirFile = "workdir"
)

// SegmentSize is the most bytes one output segment holds.
const SegmentSize = 1 << 20

// segmentNameWidth is the digit count of a segment name: the width of the
// largest int64.
const segmentNameWidth = 19

// CommandDir returns root/commands/<commandID>. The caller passes a command
// identifier it has already validated as a single path element.
func CommandDir(root, commandID string) string {
	return filepath.Join(root, CommandsDir, commandID)
}

// SegmentName returns the file name of the segment that starts at offset: the
// offset as a zero-padded decimal of fixed width, so sorting names sorts
// offsets. offset must not be negative. The format never changes across
// versions: any version of idle must read the segment names of any other when
// it declares a command lost.
func SegmentName(offset int64) string {
	return fmt.Sprintf("%0*d", segmentNameWidth, offset)
}

// ParseSegmentName returns the offset a segment name stands for. It accepts
// only what SegmentName produces, a format that never changes across versions;
// any other name in the directory is an untrusted input and is an error.
func ParseSegmentName(name string) (int64, error) {
	if len(name) != segmentNameWidth {
		return 0, fmt.Errorf("wire: segment name %q is not %d digits", name, segmentNameWidth)
	}
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return 0, fmt.Errorf("wire: segment name %q is not decimal", name)
		}
	}
	offset, err := strconv.ParseInt(name, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("wire: segment name %q: %w", name, err)
	}
	return offset, nil
}

// Sealed reports whether a segment is sealed, that is no longer written: it is
// full, the stream has a later segment, or the command's status is written.
func Sealed(size int64, hasLater, statusWritten bool) bool {
	return size >= SegmentSize || hasLater || statusWritten
}
