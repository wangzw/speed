package admin

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

// TestRenderValueWritesTheDeclaredTypesOwnTextForm checks that a resolved value is written in the declared type's own text form.
func TestRenderValueWritesTheDeclaredTypesOwnTextForm(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name  string
		typ   reflect.Type
		value any
		want  string
	}{
		{"string", reflect.TypeFor[string](), "auto", "auto"},
		{"bool", reflect.TypeFor[bool](), true, "true"},
		{"int", reflect.TypeFor[int](), 42, "42"},
		{"uint", reflect.TypeFor[uint](), uint(7), "7"},
		{"float", reflect.TypeFor[float64](), 1.5, "1.5"},
		{"float keeps its value", reflect.TypeFor[float64](), 0.1, "0.1"},
		{"duration", reflect.TypeFor[time.Duration](), 5 * time.Minute, "5m0s"},
		{"a type that carries its own text form", reflect.TypeFor[time.Time](), at, at.Format(time.RFC3339Nano)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := renderValue(tc.typ, tc.value)
			if err != nil {
				t.Fatalf("rendering: %v", err)
			}
			if got != tc.want {
				t.Errorf("rendered %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRenderValueRefusesAValueOfTheWrongType checks that a wrong value is a failure, not an empty string.
func TestRenderValueRefusesAValueOfTheWrongType(t *testing.T) {
	if _, err := renderValue(reflect.TypeFor[time.Duration](), "5m"); err == nil {
		t.Error("rendering a string as a duration returned nil, want a failure")
	}
	if _, err := renderValue(reflect.TypeFor[int](), "nope"); err == nil {
		t.Error("rendering a string as an int returned nil, want a failure")
	}
}

// TestViewOfBuildsAnOrdinaryItem checks that an ordinary view carries the metadata and the two texts.
func TestViewOfBuildsAnOrdinaryItem(t *testing.T) {
	item := settings.DeclaredItem{
		Key:     "app.mode",
		Module:  "app",
		Type:    reflect.TypeFor[string](),
		Default: "auto",
		Item: settings.Item{
			Description: "how the application runs",
			Domain:      settings.DomainOf("one of auto or manual", func(v string) bool { return v == "auto" || v == "manual" }),
		},
	}
	v := viewOf(context.Background(), nil, item, "manual", true, "manual")
	if v.Key != "app.mode" || v.Namespace != "app" || v.Type != "string" {
		t.Errorf("the view is %+v", v)
	}
	if v.Description != "how the application runs" || v.Domain != "one of auto or manual" {
		t.Errorf("the metadata is %+v", v)
	}
	if v.Sensitive || v.Default != "auto" || v.Written != "manual" || !v.HasRow || v.Value != "manual" {
		t.Errorf("the values are %+v", v)
	}
}

// TestViewOfReportsAnEmptyTextRowAsPresent checks that has_row reports an empty-text row as present.
func TestViewOfReportsAnEmptyTextRowAsPresent(t *testing.T) {
	item := settings.DeclaredItem{
		Key:     "authn.sms.allowed-prefixes",
		Module:  "authn.sms",
		Type:    reflect.TypeFor[string](),
		Default: "[]",
	}
	v := viewOf(context.Background(), nil, item, "", true, "")
	if !v.HasRow {
		t.Error("the view says the layer holds no row, want the empty-text row it was built from")
	}
	if v.Written != "" || v.Value != "" {
		t.Errorf("written/value are %q/%q, want the empty text", v.Written, v.Value)
	}
}

// TestViewOfReportsAMissingRow checks that a missing row is reported absent.
func TestViewOfReportsAMissingRow(t *testing.T) {
	item := settings.DeclaredItem{
		Key:     "authn.sms.allowed-prefixes",
		Module:  "authn.sms",
		Type:    reflect.TypeFor[string](),
		Default: "[]",
	}
	v := viewOf(context.Background(), nil, item, "", false, "[]")
	if v.HasRow {
		t.Error("the view says the layer holds a row, want none")
	}
	if v.Written != "" || v.Value != "[]" {
		t.Errorf("written/value are %q/%q, want empty/[]", v.Written, v.Value)
	}
}

// TestViewOfMasksASensitiveItem checks that a sensitive view's default is empty and both texts are the mask.
func TestViewOfMasksASensitiveItem(t *testing.T) {
	item := settings.DeclaredItem{
		Key:     "authn.sms.secret",
		Module:  "authn.sms",
		Type:    reflect.TypeFor[string](),
		Default: "",
		Item:    settings.Item{Sensitive: true},
	}
	v := viewOf(context.Background(), nil, item, "hunter2", true, "hunter2")
	if !v.Sensitive {
		t.Error("the view is not marked sensitive")
	}
	if v.Default != "" {
		t.Errorf("the default is %q, want empty", v.Default)
	}
	if v.Written != maskedValue || v.Value != maskedValue {
		t.Errorf("written/value are %q/%q, want the mask", v.Written, v.Value)
	}
	if !v.HasRow {
		t.Error("the mask covers the text but has_row must still report the row")
	}
}

// TestDecodesFromText checks that a text-carrying type is classified as one and the scalar kinds are not.
func TestDecodesFromText(t *testing.T) {
	if !decodesFromText(reflect.TypeFor[time.Time]()) {
		t.Error("time.Time is not classified as carrying its own text form")
	}
	if decodesFromText(reflect.TypeFor[string]()) {
		t.Error("a string is classified as carrying its own text form")
	}
	if decodesFromText(reflect.TypeFor[time.Duration]()) {
		t.Error("a duration is classified as carrying its own text form")
	}
}

type localizerStub map[string]string

func (l localizerStub) Localize(_ context.Context, key i18n.Key, _ i18n.Args) string {
	if text, ok := l[string(key)]; ok {
		return text
	}
	return string(key)
}

func (l localizerStub) Translate(_ i18n.Locale, key i18n.Key, _ i18n.Args) (string, bool) {
	text, ok := l[string(key)]
	return text, ok
}

func selectItem() settings.DeclaredItem {
	return settings.DeclaredItem{
		Key:     "authn.account.signup",
		Module:  "authn.account",
		Type:    reflect.TypeFor[string](),
		Default: "closed",
		Item: settings.Item{
			Description:    "whether sign-up is open",
			TitleKey:       "authn.account.signup.title",
			DescriptionKey: "authn.account.signup.description",
			Control:        settings.ControlSelect,
			Options: []settings.Option{
				{Value: "closed", LabelKey: "authn.account.signup.option.closed"},
				{Value: "open"},
			},
		},
	}
}

// TestViewOfRendersTheTextsInTheRequestsLanguage checks that title, description and option labels come from the localizer and the control is copied from the declaration.
func TestViewOfRendersTheTextsInTheRequestsLanguage(t *testing.T) {
	loc := localizerStub{
		"authn.account.signup.title":         "开放注册",
		"authn.account.signup.description":   "是否允许访客自行注册。",
		"authn.account.signup.option.closed": "关闭",
	}
	v := viewOf(context.Background(), loc, selectItem(), "", false, "closed")
	if v.Title != "开放注册" || v.Description != "是否允许访客自行注册。" {
		t.Errorf("title/description are %q/%q, want the localized texts", v.Title, v.Description)
	}
	if v.Control != "select" {
		t.Errorf("control is %q, want select", v.Control)
	}
	want := []SettingsAdminOption{{Value: "closed", Label: "关闭"}, {Value: "open", Label: "open"}}
	if !reflect.DeepEqual(v.Options, want) {
		t.Errorf("options are %+v, want %+v", v.Options, want)
	}
}

// TestViewOfFallsBackWithoutTheTexts checks the fallbacks: empty title, the English description and the value as label.
func TestViewOfFallsBackWithoutTheTexts(t *testing.T) {
	for name, loc := range map[string]i18n.Localizer{"no localizer": nil, "no entries": localizerStub{}} {
		t.Run(name, func(t *testing.T) {
			v := viewOf(context.Background(), loc, selectItem(), "", false, "closed")
			if v.Title != "" {
				t.Errorf("title is %q, want empty", v.Title)
			}
			if v.Description != "whether sign-up is open" {
				t.Errorf("description is %q, want the declared English text", v.Description)
			}
			want := []SettingsAdminOption{{Value: "closed", Label: "closed"}, {Value: "open", Label: "open"}}
			if !reflect.DeepEqual(v.Options, want) {
				t.Errorf("options are %+v, want %+v", v.Options, want)
			}
		})
	}
}

// TestViewOfGivesANonSelectItemAnEmptyOptionsArray checks that options is an empty array, not absent.
func TestViewOfGivesANonSelectItemAnEmptyOptionsArray(t *testing.T) {
	item := settings.DeclaredItem{Key: "app.on", Module: "app", Type: reflect.TypeFor[bool](), Item: settings.Item{Control: settings.ControlSwitch}}
	v := viewOf(context.Background(), nil, item, "", false, "false")
	if v.Options == nil || len(v.Options) != 0 {
		t.Errorf("options are %#v, want an empty non-nil slice", v.Options)
	}
	if v.Control != "switch" {
		t.Errorf("control is %q, want switch", v.Control)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"options":[]`) {
		t.Errorf("the JSON is %s, want options as an empty array", raw)
	}
}

// TestViewOfKeepsThePresentationFieldsForASensitiveItem checks that masking covers the values only.
func TestViewOfKeepsThePresentationFieldsForASensitiveItem(t *testing.T) {
	item := selectItem()
	item.Sensitive = true
	loc := localizerStub{"authn.account.signup.title": "开放注册", "authn.account.signup.option.closed": "关闭"}
	v := viewOf(context.Background(), loc, item, "open", true, "open")
	if v.Written != maskedValue || v.Value != maskedValue || v.Default != "" {
		t.Errorf("the values are %q/%q/%q, want the mask and an empty default", v.Written, v.Value, v.Default)
	}
	if v.Title != "开放注册" || v.Control != "select" || len(v.Options) != 2 || v.Options[0].Label != "关闭" {
		t.Errorf("the presentation fields are %+v", v)
	}
}
