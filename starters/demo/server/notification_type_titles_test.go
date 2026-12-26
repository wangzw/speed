package main

import (
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/notification"
)

var notificationTypeTitleLocales = []string{"zh-CN", "en-US"}

// notificationTypeTitleModules are the modules whose notification types this assembly check must see.
var notificationTypeTitleModules = []string{
	"tenant.ownership",
	"demo.notification",
}

// TestTheAssembledNotificationTypesAreTitled checks that every notification type declared in the
// assembly names both a title key and a group title key, and that a message exists for each key in
// both locales.
func TestTheAssembledNotificationTypesAreTitled(t *testing.T) {
	t.Parallel()
	types := core.Resources[notification.TypeSpec](core.ProcessRegistry)

	declared := map[string]bool{}
	for _, resource := range types {
		declared[resource.Module] = true
	}
	for _, module := range notificationTypeTitleModules {
		if !declared[module] {
			t.Errorf("the process registry carries no notification type declared by %s", module)
		}
	}

	messages := map[string]map[string]bool{}
	for _, locale := range notificationTypeTitleLocales {
		messages[locale] = catalogKeys(t, locale)
	}

	for _, resource := range types {
		spec := resource.Value
		for _, title := range []struct {
			field string
			key   string
		}{
			{"TitleKey", spec.TitleKey},
			{"GroupTitleKey", spec.GroupTitleKey},
		} {
			if title.key == "" {
				t.Errorf("%s declares the type %q with an empty %s", resource.Module, spec.Key, title.field)
				continue
			}
			for _, locale := range notificationTypeTitleLocales {
				if !messages[locale][title.key] {
					t.Errorf("%s declares the type %q with %s %q, but no catalog has it in %s",
						resource.Module, spec.Key, title.field, title.key, locale)
				}
			}
		}
	}
}
