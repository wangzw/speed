package preferences

import (
	"fmt"
	"sort"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/notification"
)

// taxonomy is the read-only set of notification types collected in New:
// the type-key to notification.TypeSpec mapping, ordered by type key, and the
// group-to-group-title-key mapping the taxonomy view renders from.
type taxonomy struct {
	keys           []string
	byKey          map[string]notification.TypeSpec
	groupTitleKeys map[string]string
}

func buildTaxonomy(resources []core.Resource[notification.TypeSpec]) (taxonomy, error) {
	tax := taxonomy{
		byKey:          make(map[string]notification.TypeSpec, len(resources)),
		groupTitleKeys: make(map[string]string),
	}
	declaredBy := make(map[string]string, len(resources))
	type groupTitle struct {
		key    string
		module string
	}
	groupTitles := make(map[string]groupTitle, len(resources))
	for _, resource := range resources {
		spec := resource.Value
		if err := notification.ValidateTypeSpec(spec); err != nil {
			return taxonomy{}, fmt.Errorf("%w: the type %q declared by %q: %w",
				notification.ErrInvalidConfig, spec.Key, resource.Module, err)
		}
		if first, taken := declaredBy[spec.Key]; taken {
			return taxonomy{}, fmt.Errorf("%w: the type %q is declared by both %q and %q; a type key is "+
				"globally unique", notification.ErrInvalidConfig, spec.Key, first, resource.Module)
		}
		declaredBy[spec.Key] = resource.Module
		if spec.GroupTitleKey != "" {
			held, taken := groupTitles[spec.Group]
			switch {
			case !taken:
				groupTitles[spec.Group] = groupTitle{key: spec.GroupTitleKey, module: resource.Module}
			case held.key != spec.GroupTitleKey:
				return taxonomy{}, fmt.Errorf("%w: the group %q carries the title key %q declared by %q and "+
					"%q declared by %q", notification.ErrInvalidConfig, spec.Group, held.key, held.module,
					spec.GroupTitleKey, resource.Module)
			}
		}
		tax.byKey[spec.Key] = spec
	}
	for group, held := range groupTitles {
		tax.groupTitleKeys[group] = held.key
	}
	tax.keys = make([]string, 0, len(tax.byKey))
	for key := range tax.byKey {
		tax.keys = append(tax.keys, key)
	}
	sort.Strings(tax.keys)
	return tax, nil
}

func (p *product) Types() []notification.TypeSpec { return p.taxonomy.Types() }

func (p *product) Type(key string) (notification.TypeSpec, bool) { return p.taxonomy.Type(key) }

// groupTitleKey answers the message key a group's readable name renders from:
// the key a declaration of the group names, or empty when none names one.
func (t taxonomy) groupTitleKey(group string) string { return t.groupTitleKeys[group] }

// Types returns a copy of the taxonomy, ordered by type key. Each spec's slices
// are copied too, so a caller changing what it was handed does not disturb what
// the module holds.
func (t taxonomy) Types() []notification.TypeSpec {
	out := make([]notification.TypeSpec, len(t.keys))
	for i, key := range t.keys {
		out[i] = copySpec(t.byKey[key])
	}
	return out
}

func (t taxonomy) Type(key string) (notification.TypeSpec, bool) {
	spec, ok := t.byKey[key]
	if !ok {
		return notification.TypeSpec{}, false
	}
	return copySpec(spec), true
}

func copySpec(spec notification.TypeSpec) notification.TypeSpec {
	spec.DefaultChannels = append([]notification.Channel(nil), spec.DefaultChannels...)
	spec.RecipientVisibleParams = append([]string(nil), spec.RecipientVisibleParams...)
	return spec
}
