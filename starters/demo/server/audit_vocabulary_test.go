package main

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
)

var (
	auditActionNamePattern  = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	auditOutcomeNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)
)

var auditVocabularyLocales = []string{"zh-CN", "en-US"}

// auditVocabularyModules are the modules whose declarations this assembly check must see; a
// batch unit that adds a declaring module extends the list.
var auditVocabularyModules = []string{
	"audit.journal",
	"audit.admin",
	"authn.admin",
	"authn.account",
	"authn.profile",
	"authn.serviceaccount",
	"authn.invite",
	"authn.impersonation",
	"authn.session",
	"settings.admin",
	"authn.login",
	"authn.mfa",
	"authn.sso",
	"authn.sso.oidc",
	"authn.sso.saml",
	"authn.token",
	"authn.authorize",
	"authn.workload",
	"settings.tenantadmin",
	"authz.admin",
	"authz.tenantadmin",
	"sms.admin",
	"tenant.admin",
	"tenant.profile",
	"org.personal",
	"org.create",
	"seed",
	"demo.context",
}

// TestTheAssembledAuditVocabularyIsNamedAndTranslated holds every audit vocabulary declared in the
// assembly to the naming rule and, for each title key it declares, to a message in both locales.
func TestTheAssembledAuditVocabularyIsNamedAndTranslated(t *testing.T) {
	t.Parallel()
	vocabularies := core.Resources[audit.Vocabulary](core.ProcessRegistry)

	declared := map[string]bool{}
	for _, v := range vocabularies {
		declared[v.Module] = true
	}
	for _, module := range auditVocabularyModules {
		if !declared[module] {
			t.Errorf("the process registry carries no audit vocabulary declared by %s", module)
		}
	}

	messages := map[string]map[string]bool{}
	for _, locale := range auditVocabularyLocales {
		messages[locale] = catalogKeys(t, locale)
	}

	for _, v := range vocabularies {
		for _, action := range v.Value.Actions {
			if !auditActionNamePattern.MatchString(action.Name) {
				t.Errorf("%s declares the action %q, which is not lower-case letters, digits and hyphens in at least two dot-separated segments",
					v.Module, action.Name)
			}
			checkAuditTitleKey(t, messages, v.Module, "action", action.Name, action.TitleKey)
		}
		for _, outcome := range v.Value.Outcomes {
			if !auditOutcomeNamePattern.MatchString(outcome.Name) {
				t.Errorf("%s declares the outcome %q, which is not lower-case letters, digits and hyphens",
					v.Module, outcome.Name)
			}
			switch outcome.Kind {
			case audit.OutcomeKindSuccess, audit.OutcomeKindFailure, audit.OutcomeKindOther:
			default:
				t.Errorf("%s declares the outcome %q with the kind %q, outside the closed set",
					v.Module, outcome.Name, outcome.Kind)
			}
			checkAuditTitleKey(t, messages, v.Module, "outcome", outcome.Name, outcome.TitleKey)
		}
	}
}

// checkAuditTitleKey reports each locale whose catalogs carry no message for key; an empty key
// declares no title and is skipped.
func checkAuditTitleKey(t *testing.T, messages map[string]map[string]bool, module, kind, name, key string) {
	t.Helper()
	if key == "" {
		return
	}
	for _, locale := range auditVocabularyLocales {
		if !messages[locale][key] {
			t.Errorf("%s declares the %s %q with the title key %q, but no catalog has it in %s",
				module, kind, name, key, locale)
		}
	}
}

// catalogKeys reads the keys of every declared catalog for one locale.
func catalogKeys(t *testing.T, locale string) map[string]bool {
	t.Helper()
	keys := map[string]bool{}
	for _, catalog := range core.Resources[i18n.Catalog](core.ProcessRegistry) {
		files, err := fs.Glob(catalog.Value.FS, catalog.Value.Pattern)
		if err != nil {
			t.Fatalf("the catalog of %s has the pattern %q: %v", catalog.Module, catalog.Value.Pattern, err)
		}
		for _, file := range files {
			if strings.TrimSuffix(path.Base(file), ".json") != locale {
				continue
			}
			raw, err := fs.ReadFile(catalog.Value.FS, file)
			if err != nil {
				t.Fatalf("reading %s of %s: %v", file, catalog.Module, err)
			}
			var entries map[string]string
			if err := json.Unmarshal(raw, &entries); err != nil {
				t.Fatalf("%s of %s is not a JSON object of message text: %v", file, catalog.Module, err)
			}
			for key := range entries {
				keys[key] = true
			}
		}
	}
	if len(keys) == 0 {
		t.Fatalf("no declared catalog carries a message file for %s", locale)
	}
	return keys
}
