package sqlitetest

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

const logModuleName = "sqlitetest.log"

// logModule returns the descriptor of the module that provides log.Logger by writing each
// record, as text, to tb.Log.
func logModule(tb testing.TB) core.Module {
	sink := logSink{tb: tb}
	return core.Module{
		Name:     logModuleName,
		Provides: []core.Provision{{Token: (*log.Logger)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return sink, nil },
	}
}

type logSink struct{ tb testing.TB }

func (s logSink) Named(name string) *slog.Logger {
	handler := slog.NewTextHandler(tbWriter(s), &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(handler).With(log.ModuleAttrKey, name)
}

func (logSink) Redaction() log.Redaction { return noRules{} }

type tbWriter struct{ tb testing.TB }

func (w tbWriter) Write(p []byte) (int, error) {
	w.tb.Log(strings.TrimSuffix(string(p), "\n"))
	return len(p), nil
}

type noRules struct{}

func (noRules) AddKeys(...string)              {}
func (noRules) AddPattern(string, log.Matcher) {}
