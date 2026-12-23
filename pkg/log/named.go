package log

import (
	"context"
	"log/slog"

	"github.com/vislake/speed/pkg/core"
)

// NamedFor takes the logging capability up from reg and returns a logger named after module.
func NamedFor(reg *core.Registry, module string) (*slog.Logger, error) {
	logger, err := core.Resolve[Logger](reg)
	if err != nil {
		return nil, err
	}
	return logger.Named(module), nil
}

// ContextFor derives from ctx a context carrying the logger NamedFor returns for module. When
// the logging capability cannot be resolved it returns ctx unchanged together with NamedFor's
// error. Like WithLogger, the derived context drops attributes bound through WithAttrs on ctx.
func ContextFor(ctx context.Context, reg *core.Registry, module string) (context.Context, error) {
	logger, err := NamedFor(reg, module)
	if err != nil {
		return ctx, err
	}
	return WithLogger(ctx, logger), nil
}
