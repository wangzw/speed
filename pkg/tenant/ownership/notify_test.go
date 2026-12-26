package ownership_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/i18n/catalog"
	"github.com/vislake/speed/pkg/internal/configtest"
	"github.com/vislake/speed/pkg/tenant/ownership"
)

func driveLocalizer(t *testing.T) i18n.Localizer {
	t.Helper()
	modules := []core.Module{ownership.Module(), catalog.Module()}
	reader := configtest.Reader(t, `{}`, modules...)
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

// TestTheTransferRequestNoticeMarksItsExpiry checks that the in-app body marks
// the expiry parameter and formats nothing.
func TestTheTransferRequestNoticeMarksItsExpiry(t *testing.T) {
	localizer := driveLocalizer(t)
	expires := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	for _, locale := range []i18n.Locale{"zh-CN", "en-US"} {
		ctx := i18n.WithTimeRender(
			i18n.WithLocale(t.Context(), locale),
			i18n.TimeRenderMarked,
		)
		body := localizer.Localize(ctx, "tenant.owner.transfer_requested.in_app.body", i18n.Args{
			"tenant":       i18n.String("acme"),
			"organization": i18n.String("acme"),
			"owner":        i18n.String("Alice"),
			"expires_at":   i18n.Time(expires),
		})
		if want := "time:expires_at"; !strings.Contains(body, want) {
			t.Errorf("%s body = %q, want the expiry as the marker %q", locale, body, want)
		}
		if strings.Contains(body, "2026-11-20") {
			t.Errorf("%s body = %q, want no formatted instant in the marked render", locale, body)
		}
	}
}

// TestTheTransferRequestNoticeCatalogLayoutCarriesNoOffset checks that the catalog's
// time layout carries no zone token, which the reader's display zone decides.
func TestTheTransferRequestNoticeCatalogLayoutCarriesNoOffset(t *testing.T) {
	const segmentOpen = "{{expires_at, time, "
	for _, locale := range []i18n.Locale{"zh-CN", "en-US"} {
		path := filepath.Join("locales", string(locale)+".json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		text := string(raw)
		start := strings.Index(text, segmentOpen)
		if start == -1 {
			t.Fatalf("%s carries no time segment for expires_at", path)
		}
		rest := text[start+len(segmentOpen):]
		end := strings.Index(rest, "}}")
		if end == -1 {
			t.Fatalf("%s leaves the expires_at time segment unterminated", path)
		}
		layout := rest[:end]
		for _, token := range []string{
			"MST",
			"-070000", "-07:00:00", "-0700", "-07:00", "-07",
			"Z070000", "Z07:00:00", "Z0700", "Z07:00", "Z07",
		} {
			if strings.Contains(layout, token) {
				t.Errorf("%s layout = %q, want no zone token %q", path, layout, token)
			}
		}
	}
}

// TestTheTransferRequestNoticeRendersItsExpiry checks that the request body in
// both languages renders the time parameter through a time segment.
func TestTheTransferRequestNoticeRendersItsExpiry(t *testing.T) {
	localizer := driveLocalizer(t)
	expires := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	for _, locale := range []i18n.Locale{"zh-CN", "en-US"} {
		ctx := i18n.WithLocale(t.Context(), locale)
		body := localizer.Localize(ctx, "tenant.owner.transfer_requested.in_app.body", i18n.Args{
			"tenant":       i18n.String("acme"),
			"organization": i18n.String("acme"),
			"owner":        i18n.String("Alice"),
			"expires_at":   i18n.Time(expires),
		})
		if strings.Contains(body, "{{") {
			t.Errorf("%s body = %q, want the expiry formatted, not the placeholder left as written", locale, body)
		}
		if !strings.Contains(body, "2026-11-20") {
			t.Errorf("%s body = %q, want the expiry rendered as a date", locale, body)
		}
	}
}

// TestTheTransferNoticesRenderTheOrganizationAndThePeople holds the four in-app
// bodies in both languages to the organization's display name and the person,
// and checks an empty person name leaves no stray punctuation.
func TestTheTransferNoticesRenderTheOrganizationAndThePeople(t *testing.T) {
	localizer := driveLocalizer(t)
	expires := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	blank := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	cases := []struct {
		name                               string
		key                                i18n.Key
		locale, organization, person, want string
	}{
		{
			"zh-CN requested", "tenant.owner.transfer_requested.in_app.body", "zh-CN", "G2 工作室", "林同事",
			"G2 工作室的所有者林同事希望把组织所有权转交给你。该请求将于2026-11-20 09:30到期。请在你的转移请求中确认或拒绝。",
		},
		{
			"zh-CN requested without a person", "tenant.owner.transfer_requested.in_app.body", "zh-CN", "G2 工作室", "",
			"G2 工作室的所有者希望把组织所有权转交给你。该请求将于2026-11-20 09:30到期。请在你的转移请求中确认或拒绝。",
		},
		{
			"en-US requested", "tenant.owner.transfer_requested.in_app.body", "en-US", "G2 Studio", "Lin",
			"G2 Studio's owner Lin wants to hand the organization to you. The request expires on 2026-11-20 09:30. Confirm or decline it in your transfer requests.",
		},
		{
			"en-US requested without a person", "tenant.owner.transfer_requested.in_app.body", "en-US", "G2 Studio", "",
			"G2 Studio's owner wants to hand the organization to you. The request expires on 2026-11-20 09:30. Confirm or decline it in your transfer requests.",
		},
		{
			"zh-CN confirmed", "tenant.owner.transfer_confirmed.in_app.body", "zh-CN", "G2 工作室", "周成员",
			"你指定的成员周成员已成为G2 工作室的所有者。",
		},
		{
			"zh-CN confirmed without a person", "tenant.owner.transfer_confirmed.in_app.body", "zh-CN", "G2 工作室", "",
			"你指定的成员已成为G2 工作室的所有者。",
		},
		{
			"en-US confirmed", "tenant.owner.transfer_confirmed.in_app.body", "en-US", "G2 Studio", "Zhou",
			"The member you named Zhou now owns G2 Studio.",
		},
		{
			"en-US confirmed without a person", "tenant.owner.transfer_confirmed.in_app.body", "en-US", "G2 Studio", "",
			"The member you named now owns G2 Studio.",
		},
		{
			"zh-CN declined", "tenant.owner.transfer_declined.in_app.body", "zh-CN", "G2 工作室", "周成员",
			"你指定的成员周成员拒绝了G2 工作室的所有权。你仍是该组织的所有者。",
		},
		{
			"zh-CN declined without a person", "tenant.owner.transfer_declined.in_app.body", "zh-CN", "G2 工作室", "",
			"你指定的成员拒绝了G2 工作室的所有权。你仍是该组织的所有者。",
		},
		{
			"en-US declined", "tenant.owner.transfer_declined.in_app.body", "en-US", "G2 Studio", "Zhou",
			"The member you named Zhou declined the ownership of G2 Studio. You are still its owner.",
		},
		{
			"en-US declined without a person", "tenant.owner.transfer_declined.in_app.body", "en-US", "G2 Studio", "",
			"The member you named declined the ownership of G2 Studio. You are still its owner.",
		},
		{
			"zh-CN expired", "tenant.owner.transfer_expired.in_app.body", "zh-CN", "G2 工作室", "",
			"G2 工作室的所有权转移请求已到期。你仍是该组织的所有者。",
		},
		{
			"en-US expired", "tenant.owner.transfer_expired.in_app.body", "en-US", "G2 Studio", "",
			"The request to transfer the ownership of G2 Studio has expired. You are still its owner.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			args := i18n.Args{
				"tenant":       i18n.String("acme"),
				"organization": i18n.String(c.organization),
				"expires_at":   i18n.Time(expires),
			}
			switch c.key {
			case "tenant.owner.transfer_requested.in_app.body":
				args["owner"] = i18n.String(c.person)
			case "tenant.owner.transfer_confirmed.in_app.body", "tenant.owner.transfer_declined.in_app.body":
				args["responder"] = i18n.String(c.person)
			}
			body := localizer.Localize(i18n.WithLocale(t.Context(), i18n.Locale(c.locale)), c.key, args)
			if strings.Contains(body, "{{") {
				t.Errorf("the body %q leaves a placeholder as written", body)
			}
			if got := blank(body); got != blank(c.want) {
				t.Errorf("the body is %q, want %q", body, c.want)
			}
		})
	}
}
