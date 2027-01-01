package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const primarySource = "the primary config source"

func validatePrimary(m *manifest, content map[string]any) error {
	return validateDocument(m, content, primarySource, LayerPrimary)
}

// validateDocument walks the whole document and reports every key-level
// problem in walk order: one problem comes back as its *KeyError, several as
// an errors.Join of them.
func validateDocument(m *manifest, content map[string]any, label string, layer Layer) error {
	var problems []error
	validateDocumentSection(m, nil, content, make(map[string][]string), label, layer, &problems)
	switch len(problems) {
	case 0:
		return nil
	case 1:
		return problems[0]
	default:
		return errors.Join(problems...)
	}
}

func validateDocumentSection(m *manifest, written []string, section map[string]any, given map[string][]string, label string, layer Layer, problems *[]error) {
	prefix := strings.Join(written, ".")
	for _, key := range slices.Sorted(maps.Keys(section)) {
		path := joinPath(prefix, key)
		raw := section[key]
		spelled := append(slices.Clone(written), key)

		if item, declared := m.byPath[path]; declared {
			if !item.origins.has(OriginPrimary) {
				*problems = append(*problems, &KeyError{
					Path:     path,
					Layer:    layer,
					Redacted: item.item.Sensitive,
					Err: fmt.Errorf("%w: %s gives %q, which module %q "+
						"declares but does not accept from the primary source: it reads %s. Letting "+
						"it through would swallow a value written on purpose",
						ErrUnknownKey, label, path, item.module, originNames(item.origins)),
				})
				continue
			}
			if earlier, twice := given[path]; twice {
				*problems = append(*problems, &KeyError{
					Path:     path,
					Layer:    layer,
					Redacted: item.item.Sensitive,
					Spelled:  [][]string{earlier, spelled},
					Err: fmt.Errorf("%w: %s gives %q twice, once written as "+
						"the keys %q and once as %q, and only one of the two could take effect. Give "+
						"it once", ErrMalformedConfig, label, path, earlier, spelled),
				})
				continue
			}
			given[path] = spelled
			continue
		}

		if _, interior := m.interior[path]; interior {
			child, isSection := raw.(map[string]any)
			if !isSection {
				*problems = append(*problems, &KeyError{
					Path:  path,
					Layer: layer,
					Err: fmt.Errorf("%w: %s gives a value at %q, which is a "+
						"section holding input items rather than an input item of its own",
						ErrUnknownKey, label, path),
				})
				continue
			}
			validateDocumentSection(m, spelled, child, given, label, layer, problems)
			continue
		}

		if module, section := m.sections[path]; section {
			child, isSection := raw.(map[string]any)
			if !isSection {
				*problems = append(*problems, &KeyError{
					Path:  path,
					Layer: layer,
					Err: fmt.Errorf("%w: %s gives a value at %q, which module %q declares as a "+
						"section holding input items rather than an input item of its own",
						ErrUnknownKey, label, path, module),
				})
				continue
			}
			validateDocumentSection(m, spelled, child, given, label, layer, problems)
			continue
		}

		*problems = append(*problems, &KeyError{
			Path:  path,
			Layer: layer,
			Err: fmt.Errorf("%w: %s gives %q, which no module declares. "+
				"Check the spelling, and check that the module owning it is imported: the manifest "+
				"is collected from the modules this binary carries",
				ErrUnknownKey, label, path),
		})
	}
}

func originNames(o Origin) string {
	var names []string
	if o.has(OriginPrimary) {
		names = append(names, "the primary config source")
	}
	if o.has(OriginEnv) {
		names = append(names, "the environment")
	}
	if o.has(OriginFlag) {
		names = append(names, "the command line")
	}
	if len(names) == 0 {
		return "no source at all"
	}
	return strings.Join(names, ", ")
}
