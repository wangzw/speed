package db

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core"
)

const (
	maxStreamNameBytes = 200
	// maxKeyBytes bounds a Key so that a row of the (stream, entry_key, pos) index stays well below
	// the 2704 bytes PostgreSQL allows a btree row.
	maxKeyBytes = 1024
)

var (
	// ErrInvalidStream reports a Stream declaration whose name is empty, longer
	// than 200 bytes, not valid UTF-8, or contains a NUL byte, or whose
	// Retention is negative. Startup fails with an error wrapping it.
	ErrInvalidStream = errors.New("changelog.db: a stream declaration is not a valid shape")
	// ErrDuplicateStream reports two Stream declarations in force that share a
	// name, even when one module declared both. Startup fails with an error
	// wrapping it and naming both modules.
	ErrDuplicateStream = errors.New("changelog.db: two stream declarations share a name")
)

type streams struct {
	names     map[string]struct{}
	retention map[string]time.Duration
	ordered   []string
}

func (s streams) declared(name string) bool {
	_, ok := s.names[name]
	return ok
}

func (s streams) withRetention() []string {
	var out []string
	for _, name := range s.ordered {
		if s.retention[name] > 0 {
			out = append(out, name)
		}
	}
	return out
}

// collectStreams gathers the changelog.Stream declarations in force over the
// same domain db.Migrations collects its migrations: the declaring set minus
// the participating modules resolution stood down. Duplicates are checked over
// that same domain.
func collectStreams(reg *core.Registry) (streams, error) {
	declared := core.Resources[changelog.Stream](reg)
	out := streams{
		names:     make(map[string]struct{}, len(declared)),
		retention: make(map[string]time.Duration, len(declared)),
	}
	seen := make(map[string]string, len(declared))
	for _, res := range declared {
		if !streamInForce(reg, res.Module) {
			continue
		}
		s := res.Value
		if err := validateStream(s, res.Module); err != nil {
			return streams{}, err
		}
		if other, duplicate := seen[s.Name]; duplicate {
			return streams{}, fmt.Errorf("%w: stream %q is declared by %s and %s",
				ErrDuplicateStream, s.Name, other, res.Module)
		}
		seen[s.Name] = res.Module
		out.names[s.Name] = struct{}{}
		out.retention[s.Name] = s.Retention
		out.ordered = append(out.ordered, s.Name)
	}
	sort.Strings(out.ordered)
	return out, nil
}

func streamInForce(reg *core.Registry, module string) bool {
	if !reg.Declaring(module) {
		return false
	}
	if reg.Participating(module) {
		if state, known := reg.Enablement(module); known && state.State == core.StateDisabled {
			return false
		}
	}
	return true
}

func validateStream(s changelog.Stream, module string) error {
	switch {
	case len(s.Name) == 0:
		return fmt.Errorf("%w: %s declares the stream %q with an empty name", ErrInvalidStream, module, s.Name)
	case len(s.Name) > maxStreamNameBytes:
		return fmt.Errorf("%w: %s declares the stream %q with a name of %d bytes, over the %d-byte limit",
			ErrInvalidStream, module, s.Name, len(s.Name), maxStreamNameBytes)
	case !utf8.ValidString(s.Name):
		return fmt.Errorf("%w: %s declares the stream %q, whose name is not valid UTF-8",
			ErrInvalidStream, module, s.Name)
	case strings.ContainsRune(s.Name, 0):
		return fmt.Errorf("%w: %s declares the stream %q, whose name contains a NUL byte",
			ErrInvalidStream, module, s.Name)
	case s.Retention < 0:
		return fmt.Errorf("%w: %s declares the stream %q with a negative retention of %s",
			ErrInvalidStream, module, s.Name, s.Retention)
	}
	return nil
}
