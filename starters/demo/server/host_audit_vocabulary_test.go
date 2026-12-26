package main

import (
	"encoding/json"
	"io/fs"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
)

var hostVocabularyLocales = []string{"zh-CN", "en-US"}

// TestTheDemoHostModulesDeclareTheirAuditVocabulary checks that the seed and
// demo.context descriptors each declare their one audit action under its title
// key, and that each module's catalog carries every key in both locales.
func TestTheDemoHostModulesDeclareTheirAuditVocabulary(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		module      core.Module
		wantActions []audit.ActionTerm
	}{
		{
			name:   seedModuleName,
			module: seedModule(),
			wantActions: []audit.ActionTerm{
				{Name: seedReconcileAction, TitleKey: "seed.authz.tenant-admin.reconcile.title"},
			},
		},
		{
			name:   demoContextModuleName,
			module: demoContextModule(),
			wantActions: []audit.ActionTerm{
				{Name: demoContextAuditAction, TitleKey: "demo.context.read.title"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var vocabularies []audit.Vocabulary
			var catalogs []i18n.Catalog
			for _, r := range tc.module.Resources {
				switch v := r.(type) {
				case audit.Vocabulary:
					vocabularies = append(vocabularies, v)
				case i18n.Catalog:
					catalogs = append(catalogs, v)
				}
			}
			if len(vocabularies) != 1 {
				t.Fatalf("descriptor carries %d vocabularies, want 1", len(vocabularies))
			}
			if !reflect.DeepEqual(vocabularies[0].Actions, tc.wantActions) {
				t.Errorf("actions = %+v, want %+v", vocabularies[0].Actions, tc.wantActions)
			}
			if len(vocabularies[0].Outcomes) != 0 {
				t.Errorf("outcomes = %+v, want none", vocabularies[0].Outcomes)
			}
			if len(catalogs) != 1 {
				t.Fatalf("descriptor carries %d catalogs, want 1", len(catalogs))
			}
			messages := make(map[string]map[string]string, len(hostVocabularyLocales))
			for _, locale := range hostVocabularyLocales {
				messages[locale] = hostCatalogMessages(t, catalogs[0], locale)
			}
			for _, locale := range hostVocabularyLocales {
				for key, text := range messages[locale] {
					if strings.TrimSpace(text) == "" {
						t.Errorf("%s catalog carries empty text for %q", locale, key)
					}
				}
				for _, action := range tc.wantActions {
					if strings.TrimSpace(messages[locale][action.TitleKey]) == "" {
						t.Errorf("%s catalog lacks %q", locale, action.TitleKey)
					}
				}
			}
			zhKeys := hostMessageKeys(messages["zh-CN"])
			enKeys := hostMessageKeys(messages["en-US"])
			if !reflect.DeepEqual(zhKeys, enKeys) {
				t.Errorf("zh-CN keys = %v, en-US keys = %v, want the same key set", zhKeys, enKeys)
			}
		})
	}
}

// hostCatalogMessages reads one locale's messages from a catalog.
func hostCatalogMessages(t *testing.T, catalog i18n.Catalog, locale string) map[string]string {
	t.Helper()
	files, err := fs.Glob(catalog.FS, catalog.Pattern)
	if err != nil {
		t.Fatalf("the catalog pattern %q: %v", catalog.Pattern, err)
	}
	var raw []byte
	for _, file := range files {
		if strings.TrimSuffix(path.Base(file), ".json") == locale {
			raw, err = fs.ReadFile(catalog.FS, file)
			if err != nil {
				t.Fatalf("reading %s: %v", file, err)
			}
		}
	}
	if raw == nil {
		t.Fatalf("the catalog carries no %s file", locale)
	}
	var messages map[string]string
	if err := json.Unmarshal(raw, &messages); err != nil {
		t.Fatalf("%s is not a JSON object of message text: %v", locale, err)
	}
	return messages
}

// hostMessageKeys returns the sorted keys of one locale's messages.
func hostMessageKeys(messages map[string]string) []string {
	keys := make([]string, 0, len(messages))
	for key := range messages {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
