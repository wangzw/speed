package admin

import (
	"context"
	"encoding/json"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz/guard"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/i18n/catalog"
	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
)

func declaredNotificationTypes() []notification.TypeSpec {
	var specs []notification.TypeSpec
	for _, r := range Module().Resources {
		if spec, ok := r.(notification.TypeSpec); ok {
			specs = append(specs, spec)
		}
	}
	slices.SortFunc(specs, func(a, b notification.TypeSpec) int { return strings.Compare(a.Key, b.Key) })
	return specs
}

// notificationMessageKeys are the message keys the two notification types
// need: each type's names and in-app text, the group title and the
// invalidation reasons.
func notificationMessageKeys() []string {
	var keys []string
	for _, spec := range declaredNotificationTypes() {
		keys = append(keys, spec.TitleKey, spec.Key+".in_app.title", spec.Key+".in_app.body", spec.GroupTitleKey)
	}
	for _, reason := range invalidationReasons {
		keys = append(keys, invalidationReasonKey(reason))
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func catalogEntries(t *testing.T) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	for _, locale := range []string{"zh-CN", "en-US"} {
		raw, err := fs.ReadFile(messageCatalog.FS, "locales/"+locale+".json")
		if err != nil {
			t.Fatalf("reading the %s catalog: %v", locale, err)
		}
		var entries map[string]string
		if err := json.Unmarshal(raw, &entries); err != nil {
			t.Fatalf("the %s catalog is not a JSON object of message text: %v", locale, err)
		}
		out[locale] = entries
	}
	return out
}

// TestNotificationTypes checks that the descriptor declares exactly the two
// owner notice types, with the group, channel, unsubscribe stance and
// parameter whitelist the design gives them.
func TestNotificationTypes(t *testing.T) {
	if NotificationInvalidated != "credential.admin.credential.invalidated" ||
		NotificationExpiring != "credential.admin.credential.expiring" {
		t.Fatalf("the type constants are %q and %q", NotificationInvalidated, NotificationExpiring)
	}
	want := []notification.TypeSpec{
		{
			Key:                    "credential.admin.credential.expiring",
			Group:                  "credential",
			TitleKey:               "credential.admin.credential.expiring.title",
			GroupTitleKey:          "credential.admin.group.credential",
			DefaultChannels:        []notification.Channel{notification.ChannelInApp},
			Unsubscribable:         true,
			RecipientVisibleParams: []string{"name", "deadline"},
		},
		{
			Key:                    "credential.admin.credential.invalidated",
			Group:                  "credential",
			TitleKey:               "credential.admin.credential.invalidated.title",
			GroupTitleKey:          "credential.admin.group.credential",
			DefaultChannels:        []notification.Channel{notification.ChannelInApp},
			Unsubscribable:         true,
			RecipientVisibleParams: []string{"name", "reason"},
		},
	}
	got := declaredNotificationTypes()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the descriptor declares\n%+v\nwant\n%+v", got, want)
	}
	for _, spec := range got {
		if err := notification.ValidateTypeSpec(spec); err != nil {
			t.Errorf("the type %q is not self-consistent: %v", spec.Key, err)
		}
	}
}

var bodyPlaceholder = regexp.MustCompile(`\{\{\s*([a-z_]+)`)

// TestNotificationCopyBilingual checks that every key a notification type
// needs carries text in both languages, that the two catalogs carry the same
// keys, and that each body names only the parameters its type lets through.
func TestNotificationCopyBilingual(t *testing.T) {
	entries := catalogEntries(t)
	keys := notificationMessageKeys()
	if len(keys) != 10 {
		t.Fatalf("the module needs %d notification keys %v, want 10", len(keys), keys)
	}
	for locale, texts := range entries {
		for _, key := range keys {
			if strings.TrimSpace(texts[key]) == "" {
				t.Errorf("%s carries no text for %q", locale, key)
			}
		}
	}
	for key := range entries["zh-CN"] {
		if _, ok := entries["en-US"][key]; !ok {
			t.Errorf("en-US lacks %q, which zh-CN carries", key)
		}
	}
	for key := range entries["en-US"] {
		if _, ok := entries["zh-CN"][key]; !ok {
			t.Errorf("zh-CN lacks %q, which en-US carries", key)
		}
	}

	for _, spec := range declaredNotificationTypes() {
		for locale, texts := range entries {
			body := texts[spec.Key+".in_app.body"]
			used := map[string]bool{}
			for _, m := range bodyPlaceholder.FindAllStringSubmatch(body, -1) {
				used[m[1]] = true
				if !slices.Contains(spec.RecipientVisibleParams, m[1]) {
					t.Errorf("%s body of %q uses {{%s}}, which the type does not let through", locale, spec.Key, m[1])
				}
			}
			for _, param := range spec.RecipientVisibleParams {
				if !used[param] {
					t.Errorf("%s body of %q never uses the parameter %q", locale, spec.Key, param)
				}
			}
		}
	}
}

func driveLocalizer(t *testing.T) i18n.Localizer {
	t.Helper()
	modules := []core.Module{Module(), catalog.Module()}
	reader := authntest.ConfigReaderAll(t, endpointsBody, modules...)
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	for _, module := range modules {
		reg.Register(module)
	}
	var localizer i18n.Localizer
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{config.ModuleName, catalog.ModuleName},
		Action: func(_ context.Context, reg *core.Registry) error {
			var err error
			localizer, err = core.Resolve[i18n.Localizer](reg)
			return err
		},
	})
	if err != nil {
		t.Fatalf("driving the i18n engine over this module's catalog: %v", err)
	}
	return localizer
}

// TestNotificationBodiesRender checks that the real i18n engine renders both
// bodies in both languages with their parameters filled and nothing left
// unfilled.
func TestNotificationBodiesRender(t *testing.T) {
	localizer := driveLocalizer(t)
	deadline := time.Date(2026, 12, 31, 9, 30, 0, 0, time.UTC)
	for _, locale := range []i18n.Locale{"zh-CN", "en-US"} {
		ctx := i18n.WithLocale(t.Context(), locale)

		reasonTexts := map[string]string{}
		for _, reason := range invalidationReasons {
			key := invalidationReasonKey(reason)
			text, ok := localizer.Translate(locale, i18n.Key(key), nil)
			if !ok || strings.TrimSpace(text) == "" {
				t.Fatalf("%s: the reason %q renders %q found=%t", locale, key, text, ok)
			}
			reasonTexts[reason] = text
		}
		if len(map[string]bool{
			reasonTexts["rejected"]: true, reasonTexts["logged-out"]: true, reasonTexts["expired"]: true,
		}) != 3 {
			t.Errorf("%s: the three reason phrases are not distinct: %v", locale, reasonTexts)
		}

		for reason, phrase := range reasonTexts {
			body := localizer.Localize(ctx, i18n.Key(NotificationInvalidated+".in_app.body"), i18n.Args{
				notifyParamName:   i18n.String("deploy key"),
				notifyParamReason: i18n.String(phrase),
			})
			assertRendered(t, locale, "invalidated/"+reason, body, "deploy key", phrase)
		}

		body := localizer.Localize(ctx, i18n.Key(NotificationExpiring+".in_app.body"), i18n.Args{
			notifyParamName:     i18n.String("deploy key"),
			notifyParamDeadline: i18n.Time(deadline),
		})
		assertRendered(t, locale, "expiring", body, "deploy key", "2026-12-31 09:30")

		for _, spec := range declaredNotificationTypes() {
			for _, key := range []string{spec.TitleKey, spec.Key + ".in_app.title", spec.GroupTitleKey} {
				if got := localizer.Localize(ctx, i18n.Key(key), nil); got == key || strings.Contains(got, "{{") {
					t.Errorf("%s: %q renders %q", locale, key, got)
				}
			}
		}
	}
}

func assertRendered(t *testing.T, locale i18n.Locale, what, body string, want ...string) {
	t.Helper()
	if strings.Contains(body, "{{") || strings.Contains(body, "}}") {
		t.Errorf("%s %s: the body keeps a placeholder: %q", locale, what, body)
	}
	if strings.Contains(body, "credential.admin.") {
		t.Errorf("%s %s: the body is the key itself: %q", locale, what, body)
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s %s: the body %q does not contain %q", locale, what, body, w)
		}
	}
}

type optionalDepBus struct{}

func (optionalDepBus) Publish(context.Context, event.Event) error { return nil }
func (optionalDepBus) Subscribe(string, string, event.Handler)    {}

type optionalDepDispatcher struct{}

func (optionalDepDispatcher) Dispatch(context.Context, notification.Dispatch) (jobs.JobID, error) {
	return "", nil
}

type (
	optionalDepCatalog   struct{ tenant.Catalog }
	optionalDepResolver  struct{ i18n.Resolver }
	optionalDepLocalizer struct{ i18n.Localizer }
)

type optionalDep struct {
	name     string
	token    core.Token
	instance any
}

func optionalNotificationDeps() []optionalDep {
	return []optionalDep{
		{"event bus", (*event.Bus)(nil), optionalDepBus{}},
		{"notification dispatcher", (*notification.Dispatcher)(nil), optionalDepDispatcher{}},
		{"tenant catalog", (*tenant.Catalog)(nil), optionalDepCatalog{}},
		{"i18n resolver", (*i18n.Resolver)(nil), optionalDepResolver{}},
		{"i18n localizer", (*i18n.Localizer)(nil), optionalDepLocalizer{}},
	}
}

// driveWithOptionalDeps initializes the module over the required stand-ins
// and every optional notification dependency except those whose name is in
// absent.
func driveWithOptionalDeps(t *testing.T, absent ...string) (*stubRouter, error) {
	t.Helper()
	module := Module()
	reader := authntest.ConfigReader(t, module, endpointsBody)
	router := newStubRouter("api")

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(module)
	names := []string{ModuleName, config.ModuleName}
	add := func(name string, instance any, token core.Token) {
		reg.Register(standIn(name, instance, token))
		names = append(names, name)
	}
	add("stand-in.credentials", &stubCredentials{}, (*credential.Credentials)(nil))
	add("stand-in.authorizer", &stubAuthorizer{}, (*credential.Authorizer)(nil))
	add("stand-in.guard", &stubGuard{allow: true}, (*guard.Guard)(nil))
	add("stand-in.verification", &stubVerification{}, (*authn.SignupVerification)(nil))
	add("stand-in.scope", &stubScope{covered: map[string]bool{"api": true}}, (*authn.ScopeGuard)(nil))
	add("stand-in.memberships", &stubMemberships{}, (*authn.Memberships)(nil))
	add("stand-in.tenancy", &stubTenancy{resolving: map[string]bool{"api": true}}, (*tenant.EndpointTenancy)(nil))
	add("stand-in.audit", &recordingAudit{}, (*audit.Audit)(nil))
	add("stand-in.logger", loggerStub{logger: (&logBuffer{}).logger()}, (*log.Logger)(nil))
	add("stand-in.router", router, (*speedhttp.Router)(nil))
	add("stand-in.route-guard", stubRouteGuard{}, (*speedhttp.TenantAdminRouteGuard)(nil))
	for _, dep := range optionalNotificationDeps() {
		if !slices.Contains(absent, dep.name) {
			add("stand-in."+strings.ReplaceAll(dep.name, " ", "-"), dep.instance, dep.token)
		}
	}

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action:       func(context.Context, *core.Registry) error { return nil },
	})
	return router, err
}

// TestOptionalNotificationDependencies checks that the five notification
// dependencies are optional and that Init succeeds and mounts the routes with
// any one of them missing, with all of them missing and with all present.
func TestOptionalNotificationDependencies(t *testing.T) {
	optional := map[core.Token]bool{}
	for _, r := range Module().Requires {
		optional[r.Token] = r.Optional
	}
	deps := optionalNotificationDeps()
	var all []string
	for _, dep := range deps {
		all = append(all, dep.name)
		if declared, found := optional[dep.token]; !found || !declared {
			t.Errorf("the descriptor does not require the %s as an optional capability (found=%t optional=%t)",
				dep.name, found, declared)
		}
	}

	cases := map[string][]string{"every dependency present": nil, "every dependency absent": all}
	for _, dep := range deps {
		cases["without the "+dep.name] = []string{dep.name}
	}
	for name, absent := range cases {
		t.Run(name, func(t *testing.T) {
			router, err := driveWithOptionalDeps(t, absent...)
			if err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			if got := len(router.routesOnAny()); got != 30 {
				t.Fatalf("Init mounted %d routes, want 30", got)
			}
		})
	}
}
