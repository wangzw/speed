package manifest

import (
	"encoding/json"
	"fmt"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// BuildOperation finds the operation with operationID in the fragments of specs,
// with or without an x-speed-mcp extension, and returns the Tool Build would
// build for it after the same checks. An identifier no operation declares fails
// with ErrUnknownOperation; an identifier more than one operation declares, or
// an operation that cannot be built as a tool, fails with
// ErrUnsupportedOperation. The endpoint check and its error are Build's.
// opts.Servers and opts.OnUnknownServer have no effect.
func BuildOperation(specs []core.Resource[speedhttp.Spec], operationID string,
	opts Options,
) (Tool, error) {
	type match struct {
		operation  fragmentOperation
		spec       speedhttp.Spec
		module     string
		components map[string]json.RawMessage
	}
	var matches []match
	for _, resource := range specs {
		operations, components, err := readFragment(resource)
		if err != nil {
			return Tool{}, err
		}
		for _, op := range operations {
			if operationID != "" && op.OperationID == operationID {
				matches = append(matches, match{
					operation:  op,
					spec:       resource.Value,
					module:     resource.Module,
					components: components,
				})
			}
		}
	}
	if len(matches) == 0 {
		return Tool{}, fmt.Errorf("%w: %q", ErrUnknownOperation, operationID)
	}
	if len(matches) > 1 {
		modules := make([]string, 0, len(matches))
		seen := make(map[string]bool, len(matches))
		for _, match := range matches {
			if !seen[match.module] {
				seen[match.module] = true
				modules = append(modules, match.module)
			}
		}
		noun := "module"
		if len(modules) > 1 {
			noun = "modules"
		}
		return Tool{}, fmt.Errorf("%w: the operation %q is declared %d times, by the %s %s",
			ErrUnsupportedOperation, operationID, len(matches), noun, quotedList(modules))
	}

	found := matches[0]
	extension, err := operationExtension(found.operation, found.module)
	if err != nil {
		return Tool{}, err
	}
	return buildDeclaredTool(found.operation, found.spec, found.module, found.components,
		extension, newOperationChecks(opts))
}
