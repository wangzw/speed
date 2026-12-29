package wire

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
)

// SessionMembers scans /proc and returns the processes whose session id is sid.
//
// When marker is not empty, only processes whose environment holds an entry equal,
// byte for byte, to marker are returned. The entry is a whole NAME=value string, so
// "A=b" does not match "A=bc" or "XA=b".
//
// Processes that exit during the scan, or whose files cannot be read, are skipped.
// Only an unreadable /proc is an error.
func SessionMembers(sid int, marker string) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("wire: scanning /proc: %w", err)
	}
	var members []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		session, err := parseStatSession(stat)
		if err != nil || session != sid {
			continue
		}
		if marker != "" {
			environ, err := os.ReadFile("/proc/" + entry.Name() + "/environ")
			if err != nil || !environHas(environ, marker) {
				continue
			}
		}
		members = append(members, pid)
	}
	return members, nil
}

// environHas reports whether the NUL-separated environment holds entry as a whole entry.
func environHas(environ []byte, entry string) bool {
	for _, item := range bytes.Split(environ, []byte{0}) {
		if string(item) == entry {
			return true
		}
	}
	return false
}

// parseStatSession returns the session id of a /proc/<pid>/stat text. The second field is
// the process name in parentheses and may hold spaces and parentheses, so the fields are
// read after the last closing parenthesis: state, parent, process group, session.
func parseStatSession(stat []byte) (int, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, errors.New("wire: malformed stat: no closing parenthesis")
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 4 {
		return 0, errors.New("wire: malformed stat: too few fields")
	}
	sid, err := strconv.Atoi(string(fields[3]))
	if err != nil {
		return 0, fmt.Errorf("wire: malformed stat session: %w", err)
	}
	return sid, nil
}
