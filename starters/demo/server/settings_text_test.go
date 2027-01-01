package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db/sqlite"
	eventmemory "github.com/vislake/speed/pkg/event/memory"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

var settingsTextLocales = []string{"zh-CN", "en-US"}

// TestEveryDeclaredSettingTextHasBothLocales holds the three rules of the platform settings text on
// the demo assembly: a declared title, description, option label or rule key has an entry in zh-CN
// and en-US, every item of every declaring module declares a title and a description, and every
// text rule declares a RuleKey.
func TestEveryDeclaredSettingTextHasBothLocales(t *testing.T) {
	t.Parallel()
	schemas := core.Resources[settings.Schema](core.ProcessRegistry)
	if len(schemas) == 0 {
		t.Fatal("the process registry declares no settings schema")
	}
	var catalogs []i18n.Catalog
	for _, resource := range core.Resources[i18n.Catalog](core.ProcessRegistry) {
		catalogs = append(catalogs, resource.Value)
	}
	entries := catalogEntries(t, catalogs)
	for _, problem := range settingsTextProblems(declaredSettings(t, schemas), entries) {
		t.Error(problem)
	}
}

// missingSample carries the leaves of the namespace TestSettingsTextCheckNamesWhatIsMissing builds.
type missingSample struct {
	Mode string `config:"mode"`
	Bare int    `config:"bare"`
	Half int    `config:"half"`
}

// TestSettingsTextCheckNamesWhatIsMissing holds that the check fails on a missing entry and on a
// partly titled namespace, and names the namespace, the key and the locale.
func TestSettingsTextCheckNamesWhatIsMissing(t *testing.T) {
	t.Parallel()
	schemas := []core.Resource[settings.Schema]{{Module: "demo.sample", Value: settings.Schema{
		Namespace: "demo.sample",
		Mounts:    []settings.Mount{{Value: &missingSample{Mode: "a"}}},
		Items: map[string]settings.Item{
			"mode": {
				TitleKey:       "demo.sample.mode.title",
				DescriptionKey: "demo.sample.mode.description",
				Control:        settings.ControlSelect,
				Options:        []settings.Option{{Value: "a", LabelKey: "demo.sample.mode.option.a"}},
			},
			"half": {TitleKey: "demo.sample.half.title"},
		},
	}}}
	entries := map[string]map[string]bool{
		"zh-CN": {
			"demo.sample.mode.title":       true,
			"demo.sample.mode.description": true,
			"demo.sample.mode.option.a":    true,
			"demo.sample.half.title":       true,
		},
		"en-US": {
			"demo.sample.mode.title": true,
		},
	}
	got := strings.Join(settingsTextProblems(declaredSettings(t, schemas), entries), "\n")
	for _, want := range []string{
		`demo.sample: "demo.sample.mode.description" has no en-US entry`,
		`demo.sample: "demo.sample.mode.option.a" has no en-US entry`,
		`demo.sample: "demo.sample.half.title" has no en-US entry`,
		`demo.sample: item "demo.sample.bare" has no TitleKey`,
		`demo.sample: item "demo.sample.bare" has no DescriptionKey`,
		`demo.sample: item "demo.sample.half" has no DescriptionKey`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the problems do not carry %q, got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "zh-CN entry") {
		t.Errorf("the check reports a zh-CN entry as missing though it is present:\n%s", got)
	}
}

// sampleSettings carries the leaves of the namespace the check is held to: mode has an Items
// entry, limit has none and is a setting item all the same.
type sampleSettings struct {
	Mode  string `config:"mode"`
	Limit int    `config:"limit"`
}

// moreSettings carries the leaf of a second schema the same module declares.
type moreSettings struct {
	Depth int `config:"depth"`
}

// TestSettingsTextCheckCoversALeafWithoutAnItemsEntry holds that a leaf a mount declares without an
// Items entry belongs to its titled namespace, so the check reports its missing title and description.
// The namespace is the declaring module, as the platform view reports it, so a second schema of the
// module is held to the same rule.
func TestSettingsTextCheckCoversALeafWithoutAnItemsEntry(t *testing.T) {
	t.Parallel()
	schemas := []core.Resource[settings.Schema]{
		{Module: "demo.sample", Value: settings.Schema{
			Namespace: "demo.sample",
			Mounts:    []settings.Mount{{Value: &sampleSettings{Mode: "a"}}},
			Items: map[string]settings.Item{
				"mode": {TitleKey: "demo.sample.mode.title", DescriptionKey: "demo.sample.mode.description"},
			},
		}},
		{Module: "demo.sample", Value: settings.Schema{
			Namespace: "demo.sample.more",
			Mounts:    []settings.Mount{{Value: &moreSettings{Depth: 1}}},
		}},
	}
	entries := map[string]map[string]bool{}
	for _, locale := range settingsTextLocales {
		entries[locale] = map[string]bool{"demo.sample.mode.title": true, "demo.sample.mode.description": true}
	}
	got := strings.Join(settingsTextProblems(declaredSettings(t, schemas), entries), "\n")
	for _, want := range []string{
		`demo.sample: item "demo.sample.limit" has no TitleKey`,
		`demo.sample: item "demo.sample.limit" has no DescriptionKey`,
		`demo.sample: item "demo.sample.more.depth" has no TitleKey`,
		`demo.sample: item "demo.sample.more.depth" has no DescriptionKey`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the problems do not carry %q, got:\n%s", want, got)
		}
	}
}

// bareSettings carries the leaves of a namespace whose items declare no text.
type bareSettings struct {
	First  int    `config:"first"`
	Second string `config:"second"`
}

// TestSettingsTextCheckRequiresTextOnEveryItem holds that every item of a declaring module
// declares a title and a description, even when no item of the namespace declares a title.
func TestSettingsTextCheckRequiresTextOnEveryItem(t *testing.T) {
	t.Parallel()
	schemas := []core.Resource[settings.Schema]{{Module: "demo.sample", Value: settings.Schema{
		Namespace: "demo.sample",
		Mounts:    []settings.Mount{{Value: &bareSettings{First: 1, Second: "a"}}},
	}}}
	entries := map[string]map[string]bool{}
	for _, locale := range settingsTextLocales {
		entries[locale] = map[string]bool{}
	}
	got := strings.Join(settingsTextProblems(declaredSettings(t, schemas), entries), "\n")
	for _, want := range []string{
		`demo.sample: item "demo.sample.first" has no TitleKey`,
		`demo.sample: item "demo.sample.first" has no DescriptionKey`,
		`demo.sample: item "demo.sample.second" has no TitleKey`,
		`demo.sample: item "demo.sample.second" has no DescriptionKey`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the problems do not carry %q, got:\n%s", want, got)
		}
	}
}

// ruleSettings carries the leaves of a namespace whose items differ in the rule of their domain.
type ruleSettings struct {
	Bare  string `config:"bare"`
	Half  string `config:"half"`
	Whole string `config:"whole"`
	Count int    `config:"count"`
	Plain string `config:"plain"`
}

// TestSettingsTextCheckNamesATextRuleWithoutItsMessage holds that a text rule needs a RuleKey with an
// entry in both locales, and that a structured rule, a complete text rule and an item without a domain
// are not reported.
func TestSettingsTextCheckNamesATextRuleWithoutItsMessage(t *testing.T) {
	t.Parallel()
	lowercase := func(value string) bool { return value != "" && value == strings.ToLower(value) }
	items := map[string]settings.Item{
		"bare":  {Domain: settings.DomainOf("a lowercase word", lowercase)},
		"half":  {Domain: settings.DomainOf("a lowercase word", lowercase), RuleKey: "demo.sample.half.rule"},
		"whole": {Domain: settings.DomainOf("a lowercase word", lowercase), RuleKey: "demo.sample.whole.rule"},
		"count": {Domain: settings.IntegersBetween(1, 10, func(v int) bool { return v >= 1 && v <= 10 })},
		"plain": {},
	}
	entries := map[string]map[string]bool{}
	for _, locale := range settingsTextLocales {
		entries[locale] = map[string]bool{}
	}
	for name, item := range items {
		item.TitleKey = "demo.sample." + name + ".title"
		item.DescriptionKey = "demo.sample." + name + ".description"
		items[name] = item
		for _, locale := range settingsTextLocales {
			entries[locale][item.TitleKey] = true
			entries[locale][item.DescriptionKey] = true
		}
	}
	entries["zh-CN"]["demo.sample.half.rule"] = true
	entries["zh-CN"]["demo.sample.whole.rule"] = true
	entries["en-US"]["demo.sample.whole.rule"] = true
	schemas := []core.Resource[settings.Schema]{{Module: "demo.sample", Value: settings.Schema{
		Namespace: "demo.sample",
		Mounts:    []settings.Mount{{Value: &ruleSettings{Bare: "a", Half: "a", Whole: "a", Count: 5, Plain: "a"}}},
		Items:     items,
	}}}
	got := strings.Join(settingsTextProblems(declaredSettings(t, schemas), entries), "\n")
	for _, want := range []string{
		`demo.sample: item "demo.sample.bare" has a text rule but no RuleKey`,
		`demo.sample: "demo.sample.half.rule" has no en-US entry`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the problems do not carry %q, got:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"demo.sample.whole", "demo.sample.count", "demo.sample.plain", "zh-CN entry"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the problems mention %q, which the check holds to its rule, got:\n%s", unwanted, got)
		}
	}
}

// declaredSettings lists the items the schemas declare as the settings module's key table expands
// them, a leaf without an Items entry included. The drive stops at New: the listing reads the key
// table, so no table is migrated and nothing is loaded.
func declaredSettings(t *testing.T, schemas []core.Resource[settings.Schema]) []settings.DeclaredItem {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "settings-text.db")
	body := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q}},"event":{"memory":{}}}`, dsn)
	reader := authntest.ConfigReaderAll(t, body, sqlite.Module(), eventmemory.Module(), settings.Module())
	reg := core.New()
	registered := map[string]bool{}
	for _, module := range []core.Module{config.Module(), sqlite.Module(), eventmemory.Module(), settings.Module()} {
		reg.Register(module)
		registered[module.Name] = true
	}
	declaring := map[string][]any{}
	for _, schema := range schemas {
		if !registered[schema.Module] {
			declaring[schema.Module] = append(declaring[schema.Module], schema.Value)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(declaring)) {
		reg.Register(core.Module{Name: name, Resources: declaring[name]})
	}
	reg.Supply(reader, config.ModuleName)
	var items []settings.DeclaredItem
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{sqlite.ModuleName, eventmemory.ModuleName, settings.ModuleName},
		Action: func(_ context.Context, reg *core.Registry) error {
			store, err := core.Resolve[settings.Store](reg)
			if err != nil {
				return err
			}
			items = store.Declared()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("listing the declared settings: %v", err)
	}
	return items
}

func catalogEntries(t *testing.T, catalogs []i18n.Catalog) map[string]map[string]bool {
	t.Helper()
	entries := map[string]map[string]bool{}
	for _, locale := range settingsTextLocales {
		entries[locale] = map[string]bool{}
	}
	for _, catalog := range catalogs {
		files, err := fs.Glob(catalog.FS, catalog.Pattern)
		if err != nil {
			t.Fatalf("matching the catalog pattern %q: %v", catalog.Pattern, err)
		}
		for _, file := range files {
			locale := strings.TrimSuffix(path.Base(file), ".json")
			if !slices.Contains(settingsTextLocales, locale) {
				continue
			}
			raw, err := fs.ReadFile(catalog.FS, file)
			if err != nil {
				t.Fatalf("reading the catalog file %s: %v", file, err)
			}
			var messages map[string]string
			if err := json.Unmarshal(raw, &messages); err != nil {
				t.Fatalf("the catalog file %s is not a JSON object of message text: %v", file, err)
			}
			for key := range messages {
				entries[locale][key] = true
			}
		}
	}
	return entries
}

// settingsTextProblems groups the items by the namespace the platform view reports, the declaring
// module, requires every item to declare a title and a description and every text rule a RuleKey,
// and holds every declared key to an entry in both locales.
func settingsTextProblems(items []settings.DeclaredItem, entries map[string]map[string]bool) []string {
	var problems []string
	need := func(namespace, key string) {
		if key == "" {
			return
		}
		for _, locale := range settingsTextLocales {
			if !entries[locale][key] {
				problems = append(problems, namespace+": \""+key+"\" has no "+locale+" entry")
			}
		}
	}
	for _, item := range items {
		need(item.Module, item.TitleKey)
		need(item.Module, item.DescriptionKey)
		for _, option := range item.Options {
			need(item.Module, option.LabelKey)
		}
		need(item.Module, item.RuleKey)
		if item.Domain.Kind() == settings.RuleText && item.RuleKey == "" {
			problems = append(problems, item.Module+": item \""+item.Key+"\" has a text rule but no RuleKey")
		}
		if item.TitleKey == "" {
			problems = append(problems, item.Module+": item \""+item.Key+"\" has no TitleKey")
		}
		if item.DescriptionKey == "" {
			problems = append(problems, item.Module+": item \""+item.Key+"\" has no DescriptionKey")
		}
	}
	return problems
}
