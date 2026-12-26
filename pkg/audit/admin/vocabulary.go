package admin

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
)

var (
	actionNamePattern  = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	outcomeNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// mergedVocabulary is the vocabulary of every declaring module in one set, each
// group sorted by name and each term's aliases sorted.
type mergedVocabulary struct {
	actions  []audit.ActionTerm
	outcomes []audit.OutcomeTerm
}

// declaredTerm is one term as one module declared it.
type declaredTerm struct {
	module   string
	name     string
	titleKey string
	kind     audit.OutcomeKind
	aliases  []string
}

// mergedTerm accumulates the declarations of one name.
type mergedTerm struct {
	name      string
	titleKey  string
	keyModule string
	kind      audit.OutcomeKind
	firstMod  string
	aliases   map[string]struct{}
}

type aliasOwner struct {
	name   string
	module string
}

// mergeVocabulary merges the declarations of every module, which arrive in
// module-name order. It fails on a name outside its character rule, an outcome
// kind outside the closed set, a name declared with two kinds or two title
// keys, and an alias that is another term's name or alias, naming the term and
// the modules that declared the two sides.
func mergeVocabulary(declared []core.Resource[audit.Vocabulary]) (mergedVocabulary, error) {
	var actions, outcomes []declaredTerm
	for _, d := range declared {
		for _, a := range d.Value.Actions {
			actions = append(actions, declaredTerm{module: d.Module, name: a.Name, titleKey: a.TitleKey, aliases: a.Aliases})
		}
		for _, o := range d.Value.Outcomes {
			outcomes = append(outcomes, declaredTerm{module: d.Module, name: o.Name, titleKey: o.TitleKey, kind: o.Kind, aliases: o.Aliases})
		}
	}
	mergedActions, err := mergeTerms("action", actionNamePattern, actions)
	if err != nil {
		return mergedVocabulary{}, err
	}
	mergedOutcomes, err := mergeTerms("outcome", outcomeNamePattern, outcomes)
	if err != nil {
		return mergedVocabulary{}, err
	}
	var out mergedVocabulary
	for _, t := range mergedActions {
		out.actions = append(out.actions, audit.ActionTerm{Name: t.name, TitleKey: t.titleKey, Aliases: sortedAliases(t)})
	}
	for _, t := range mergedOutcomes {
		out.outcomes = append(out.outcomes, audit.OutcomeTerm{Name: t.name, TitleKey: t.titleKey, Kind: t.kind, Aliases: sortedAliases(t)})
	}
	return out, nil
}

func sortedAliases(t *mergedTerm) []string {
	aliases := make([]string, 0, len(t.aliases))
	for a := range t.aliases {
		aliases = append(aliases, a)
	}
	slices.Sort(aliases)
	return aliases
}

func mergeTerms(what string, namePattern *regexp.Regexp, declared []declaredTerm) ([]*mergedTerm, error) {
	byName := map[string]*mergedTerm{}
	for _, d := range declared {
		if !namePattern.MatchString(d.name) {
			return nil, fmt.Errorf("%s: %s declares the %s name %q, which does not match %s",
				ModuleName, d.module, what, d.name, namePattern)
		}
		if what == "outcome" {
			switch d.kind {
			case audit.OutcomeKindSuccess, audit.OutcomeKindFailure, audit.OutcomeKindOther:
			default:
				return nil, fmt.Errorf("%s: %s declares the outcome %q with the kind %q, which is not one of success, failure, other",
					ModuleName, d.module, d.name, d.kind)
			}
		}
		t := byName[d.name]
		if t == nil {
			t = &mergedTerm{name: d.name, kind: d.kind, firstMod: d.module, aliases: map[string]struct{}{}}
			byName[d.name] = t
		}
		if t.kind != d.kind {
			return nil, fmt.Errorf("%s: the %s %q is declared with the kind %q by %s and %q by %s",
				ModuleName, what, d.name, t.kind, t.firstMod, d.kind, d.module)
		}
		if d.titleKey == "" {
			continue
		}
		if t.titleKey == "" {
			t.titleKey, t.keyModule = d.titleKey, d.module
		} else if t.titleKey != d.titleKey {
			return nil, fmt.Errorf("%s: the %s %q is declared with the title key %q by %s and %q by %s",
				ModuleName, what, d.name, t.titleKey, t.keyModule, d.titleKey, d.module)
		}
	}

	owners := map[string]aliasOwner{}
	for _, d := range declared {
		for _, alias := range d.aliases {
			if alias == "" {
				return nil, fmt.Errorf("%s: %s declares an empty alias for the %s %q", ModuleName, d.module, what, d.name)
			}
			if alias == d.name {
				continue
			}
			if other, isName := byName[alias]; isName {
				return nil, fmt.Errorf("%s: the alias %q of the %s %q declared by %s is the name of another %s, declared by %s",
					ModuleName, alias, what, d.name, d.module, what, other.firstMod)
			}
			if owner, held := owners[alias]; held && owner.name != d.name {
				return nil, fmt.Errorf("%s: the alias %q is declared for the %s %q by %s and for %q by %s",
					ModuleName, alias, what, owner.name, owner.module, d.name, d.module)
			}
			owners[alias] = aliasOwner{name: d.name, module: d.module}
			byName[d.name].aliases[alias] = struct{}{}
		}
	}

	merged := make([]*mergedTerm, 0, len(byName))
	for _, t := range byName {
		merged = append(merged, t)
	}
	slices.SortFunc(merged, func(a, b *mergedTerm) int {
		switch {
		case a.name < b.name:
			return -1
		case a.name > b.name:
			return 1
		}
		return 0
	})
	return merged, nil
}

// title renders a term's title key in the request's language, and is empty when
// there is no key, no localizer, or no entry for the key in either the request's
// language or the default language.
func (p *product) title(ctx context.Context, key string) string {
	if key == "" || p.localizer == nil {
		return ""
	}
	if rendered := p.localizer.Localize(ctx, i18n.Key(key), nil); rendered != key {
		return rendered
	}
	return ""
}

func (p *product) vocabularyView(ctx context.Context) AuditAdminVocabulary {
	view := AuditAdminVocabulary{
		Actions:  make([]AuditAdminActionTerm, len(p.vocab.actions)),
		Outcomes: make([]AuditAdminOutcomeTerm, len(p.vocab.outcomes)),
	}
	for i, a := range p.vocab.actions {
		view.Actions[i] = AuditAdminActionTerm{Name: a.Name, Title: p.title(ctx, a.TitleKey), Aliases: slices.Clone(a.Aliases)}
	}
	for i, o := range p.vocab.outcomes {
		view.Outcomes[i] = AuditAdminOutcomeTerm{Name: o.Name, Title: p.title(ctx, o.TitleKey), Kind: string(o.Kind), Aliases: slices.Clone(o.Aliases)}
	}
	return view
}
