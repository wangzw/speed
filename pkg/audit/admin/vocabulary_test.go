package admin

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
)

const vocabularyRoute = "/api/v1/system/audit/vocabulary"

type messageStub struct {
	index         map[i18n.Locale]map[i18n.Key]string
	defaultLocale i18n.Locale
}

func (s messageStub) Localize(ctx context.Context, key i18n.Key, _ i18n.Args) string {
	if locale, ok := i18n.FromContext(ctx); ok {
		if text, found := s.index[locale][key]; found {
			return text
		}
	}
	if text, found := s.index[s.defaultLocale][key]; found {
		return text
	}
	return string(key)
}

func (s messageStub) Translate(locale i18n.Locale, key i18n.Key, _ i18n.Args) (string, bool) {
	text, ok := s.index[locale][key]
	return text, ok
}

var _ i18n.Localizer = messageStub{}

func declaring(name string, v audit.Vocabulary) core.Module {
	return core.Module{Name: name, Resources: []any{v}}
}

// assembledRig drives the real descriptor through Init with the extra modules
// and returns a rig that serves the product it built.
func assembledRig(t *testing.T, localizer i18n.Localizer, extra ...core.Module) *rig {
	t.Helper()
	var instance any
	err := managementAssembly{record: &instance, extra: extra, localizer: localizer}.drive(t, core.StageInit, nil)
	if err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	r := newRig(t)
	built := productOfAssembly(t, instance)
	built.reader, built.guard, built.names, built.logger = r.reader, r.guard, r.p.names, r.p.logger
	r.p = built
	r.engine = r.mount()
	return r
}

func vocabularyOf(t *testing.T, r *rig, target string, ctx context.Context) AuditAdminVocabulary {
	t.Helper()
	w := r.send(target, ctx)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var got AuditAdminVocabulary
	decode(t, w, &got)
	return got
}

// A request with no identity is a 401, answered before the guard is asked.
func TestTheVocabularyRouteWithoutIdentityIs401(t *testing.T) {
	r := newRig(t)
	w := r.doAnonymous(vocabularyRoute)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if asked := r.guard.askedFor(); len(asked) != 0 {
		t.Errorf("the guard was asked %v before the caller was read", asked)
	}
}

// A caller the guard refuses audit.read gets the guard's own 403.
func TestTheVocabularyRouteWithoutAuditReadIsTheGuardsRefusal(t *testing.T) {
	r := newRig(t)
	r.guard.allow = false
	if w := r.do(vocabularyRoute); w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

// Any query parameter is a 400 with the capability's bad-request problem type,
// while a bare "?" names no parameter and is answered.
func TestTheVocabularyRouteRefusesAnyQueryParameter(t *testing.T) {
	for _, target := range []string{vocabularyRoute + "?action=x", vocabularyRoute + "?limit=1", vocabularyRoute + "?"} {
		r := newRig(t)
		w := r.do(target)
		want := http.StatusBadRequest
		if target == vocabularyRoute+"?" {
			want = http.StatusOK
		}
		if w.Code != want {
			t.Fatalf("%s: status = %d, want %d", target, w.Code, want)
		}
		if want == http.StatusBadRequest {
			if p := problemOf(t, w); p.Type != typePrefix+badRequestCode {
				t.Errorf("%s: problem type = %q, want %q", target, p.Type, typePrefix+badRequestCode)
			}
		}
	}
}

// The vocabulary route reads no table and writes no diagnostic line.
func TestTheVocabularyRouteReadsNoTableAndLogsNothing(t *testing.T) {
	r := newRig(t)
	if w := r.do(vocabularyRoute); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if called := r.reader.recorded(); len(called) != 0 {
		t.Errorf("the table was read %v, want no read", called)
	}
	if line := r.logs.String(); line != "" {
		t.Errorf("the route wrote the log line %q, want none", line)
	}
}

// The answer carries this module's five general outcomes and another module's
// action, each group sorted by name, titles in the request's language or else
// the default language, empty where no language carries the key, and the
// declared aliases.
func TestTheVocabularyAnswersTheMergedSetSortedAndLocalized(t *testing.T) {
	messages := messageStub{
		defaultLocale: "en-US",
		index: map[i18n.Locale]map[i18n.Key]string{
			"en-US": {
				"audit.admin.outcome.success": "Succeeded",
				"audit.admin.outcome.failed":  "Failed",
				"widget.run.title":            "Run a widget",
			},
			"zh-CN": {
				"audit.admin.outcome.success": "成功",
				"widget.run.title":            "运行部件",
			},
		},
	}
	widget := declaring("widget", audit.Vocabulary{
		Actions: []audit.ActionTerm{
			{Name: "widget.stop", TitleKey: "widget.stop.title"},
			{Name: "widget.run", TitleKey: "widget.run.title", Aliases: []string{"run", "go"}},
		},
		Outcomes: []audit.OutcomeTerm{
			{Name: "detected", Kind: audit.OutcomeKindOther},
			{Name: "failed", Kind: audit.OutcomeKindFailure, Aliases: []string{"broke"}},
		},
	})
	r := assembledRig(t, messages, widget)

	en := vocabularyOf(t, r, vocabularyRoute, authntest.Context(t, context.Background()))
	wantActions := []AuditAdminActionTerm{
		{Name: "widget.run", Title: "Run a widget", Aliases: []string{"go", "run"}},
		{Name: "widget.stop", Title: "", Aliases: []string{}},
	}
	if !slices.EqualFunc(en.Actions, wantActions, func(a, b AuditAdminActionTerm) bool {
		return a.Name == b.Name && a.Title == b.Title && slices.Equal(a.Aliases, b.Aliases)
	}) {
		t.Errorf("actions = %+v, want %+v", en.Actions, wantActions)
	}
	type outcome struct {
		kind    string
		title   string
		aliases []string
	}
	got := map[string]outcome{}
	var names []string
	for _, o := range en.Outcomes {
		got[o.Name] = outcome{o.Kind, o.Title, o.Aliases}
		names = append(names, o.Name)
	}
	if want := []string{"denied", "detected", "failed", "refused", "success", "throttled"}; !slices.Equal(names, want) {
		t.Fatalf("outcome names = %v, want %v", names, want)
	}
	check := func(name string, want outcome) {
		t.Helper()
		g := got[name]
		if g.kind != want.kind || g.title != want.title || !slices.Equal(g.aliases, want.aliases) {
			t.Errorf("outcome %s = %+v, want %+v", name, g, want)
		}
	}
	check("success", outcome{"success", "Succeeded", []string{"ok"}})
	check("failed", outcome{"failure", "Failed", []string{"broke", "failure"}})
	check("denied", outcome{"failure", "", []string{}})
	check("throttled", outcome{"failure", "", []string{}})
	check("refused", outcome{"failure", "", []string{}})
	check("detected", outcome{"other", "", []string{}})

	zhCtx := authntest.Context(t, i18n.WithLocale(context.Background(), "zh-CN"))
	zh := vocabularyOf(t, r, vocabularyRoute, zhCtx)
	if zh.Actions[0].Title != "运行部件" {
		t.Errorf("the zh-CN title is %q, want 运行部件", zh.Actions[0].Title)
	}
	for _, o := range zh.Outcomes {
		if o.Name == "success" && o.Title != "成功" {
			t.Errorf("the zh-CN success title is %q, want 成功", o.Title)
		}
		if o.Name == "failed" && o.Title != "Failed" {
			t.Errorf("a key zh-CN lacks must fall back to the default language: the failed title is %q, want Failed", o.Title)
		}
	}
	if stop := zh.Actions[1]; stop.Name != "widget.stop" || stop.Title != "" {
		t.Errorf("a key no language carries must give an empty title, got %+v", stop)
	}

	raw := r.send(vocabularyRoute, authntest.Context(t, context.Background())).Body.Bytes()
	var shape struct {
		Actions  []map[string]json.RawMessage `json:"actions"`
		Outcomes []map[string]json.RawMessage `json:"outcomes"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if string(shape.Actions[1]["aliases"]) != "[]" {
		t.Errorf("an action with no alias answers %s, want []", shape.Actions[1]["aliases"])
	}
}

// With no localizer delivered every title is the empty string.
func TestTheVocabularyTitlesAreEmptyWithoutALocalizer(t *testing.T) {
	r := assembledRig(t, nil)
	got := vocabularyOf(t, r, vocabularyRoute, authntest.Context(t, context.Background()))
	if len(got.Outcomes) != 5 {
		t.Fatalf("outcomes = %+v, want this module's five", got.Outcomes)
	}
	for _, o := range got.Outcomes {
		if o.Title != "" {
			t.Errorf("outcome %s has title %q, want empty", o.Name, o.Title)
		}
	}
}

// A conflicting declaration ends Init and names the term and both modules.
func TestAConflictingVocabularyFailsInitNamingTheModules(t *testing.T) {
	cases := map[string]struct {
		mods  []core.Module
		names []string
	}{
		"the same outcome with two kinds": {
			mods: []core.Module{
				declaring("mod.a", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "detected", Kind: audit.OutcomeKindOther}}}),
				declaring("mod.b", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "detected", Kind: audit.OutcomeKindFailure}}}),
			},
			names: []string{"detected", "mod.a", "mod.b"},
		},
		"an outcome against this module's own kind": {
			mods: []core.Module{
				declaring("mod.a", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "success", Kind: audit.OutcomeKindFailure}}}),
			},
			names: []string{"success", "mod.a", ModuleName},
		},
		"the same action with two title keys": {
			mods: []core.Module{
				declaring("mod.a", audit.Vocabulary{Actions: []audit.ActionTerm{{Name: "widget.run", TitleKey: "a.title"}}}),
				declaring("mod.b", audit.Vocabulary{Actions: []audit.ActionTerm{{Name: "widget.run", TitleKey: "b.title"}}}),
			},
			names: []string{"widget.run", "mod.a", "mod.b"},
		},
		"an alias that is another action's name": {
			mods: []core.Module{
				declaring("mod.a", audit.Vocabulary{Actions: []audit.ActionTerm{{Name: "widget.run"}}}),
				declaring("mod.b", audit.Vocabulary{Actions: []audit.ActionTerm{{Name: "widget.go", Aliases: []string{"widget.run"}}}}),
			},
			names: []string{"widget.run", "mod.a", "mod.b"},
		},
		"an alias held by two outcomes": {
			mods: []core.Module{
				declaring("mod.a", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "alpha", Kind: audit.OutcomeKindOther, Aliases: []string{"old"}}}}),
				declaring("mod.b", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "beta", Kind: audit.OutcomeKindOther, Aliases: []string{"old"}}}}),
			},
			names: []string{"old", "mod.a", "mod.b"},
		},
		"an alias that is this module's outcome name": {
			mods: []core.Module{
				declaring("mod.a", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "alpha", Kind: audit.OutcomeKindOther, Aliases: []string{"denied"}}}}),
			},
			names: []string{"denied", "mod.a", ModuleName},
		},
		"an action name without a namespace": {
			mods:  []core.Module{declaring("mod.a", audit.Vocabulary{Actions: []audit.ActionTerm{{Name: "create"}}})},
			names: []string{"create", "mod.a"},
		},
		"an action name with a capital": {
			mods:  []core.Module{declaring("mod.a", audit.Vocabulary{Actions: []audit.ActionTerm{{Name: "widget.Run"}}})},
			names: []string{"widget.Run", "mod.a"},
		},
		"an outcome name with a dot": {
			mods:  []core.Module{declaring("mod.a", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "a.b", Kind: audit.OutcomeKindOther}}})},
			names: []string{"a.b", "mod.a"},
		},
		"an outcome kind outside the closed set": {
			mods:  []core.Module{declaring("mod.a", audit.Vocabulary{Outcomes: []audit.OutcomeTerm{{Name: "odd", Kind: "maybe"}}})},
			names: []string{"odd", "mod.a"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := managementAssembly{extra: c.mods}.drive(t, core.StageInit, nil)
			if err == nil {
				t.Fatal("Init succeeded, want a failure")
			}
			for _, want := range c.names {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the failure %q does not name %q", err, want)
				}
			}
		})
	}
}

// Declarations that agree merge: the same name from two modules gives one term
// with the union of the aliases and the title key either one gave.
func TestAgreeingDeclarationsMergeIntoOneTerm(t *testing.T) {
	merged, err := mergeVocabulary([]core.Resource[audit.Vocabulary]{
		{Module: "mod.a", Value: audit.Vocabulary{Actions: []audit.ActionTerm{
			{Name: "widget.run", TitleKey: "widget.run.title", Aliases: []string{"run"}},
		}}},
		{Module: "mod.b", Value: audit.Vocabulary{Actions: []audit.ActionTerm{
			{Name: "widget.run", Aliases: []string{"go", "run", "widget.run"}},
		}}},
	})
	if err != nil {
		t.Fatalf("merging: %v", err)
	}
	if len(merged.actions) != 1 {
		t.Fatalf("actions = %+v, want one", merged.actions)
	}
	a := merged.actions[0]
	if a.TitleKey != "widget.run.title" || !slices.Equal(a.Aliases, []string{"go", "run"}) {
		t.Errorf("merged = %+v, want the key and aliases go, run", a)
	}
}

// The module's own catalog carries every general outcome's title in both
// languages, under the same keys.
func TestTheCatalogCarriesTheGeneralOutcomeTitlesInBothLanguages(t *testing.T) {
	keys := map[string]map[string]string{}
	for _, locale := range []string{"zh-CN", "en-US"} {
		data, err := localesFS.ReadFile("locales/" + locale + ".json")
		if err != nil {
			t.Fatalf("reading %s: %v", locale, err)
		}
		var entries map[string]string
		if err := json.Unmarshal(data, &entries); err != nil {
			t.Fatalf("decoding %s: %v", locale, err)
		}
		keys[locale] = entries
	}
	if len(generalOutcomes) != 5 {
		t.Fatalf("the module declares %d general outcomes, want 5", len(generalOutcomes))
	}
	for _, o := range generalOutcomes {
		for locale, entries := range keys {
			if entries[string(o.TitleKey)] == "" {
				t.Errorf("%s has no text for %s", locale, o.TitleKey)
			}
		}
		if want := "audit.admin.outcome." + o.Name; o.TitleKey != want {
			t.Errorf("outcome %s has key %q, want %q", o.Name, o.TitleKey, want)
		}
	}
	zh, en := slices.Sorted(maps.Keys(keys["zh-CN"])), slices.Sorted(maps.Keys(keys["en-US"]))
	if !slices.Equal(zh, en) {
		t.Errorf("zh-CN carries the keys %v and en-US %v, want the same set", zh, en)
	}
}
