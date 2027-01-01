package admin

import (
	"context"
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

const maskedValue = settings.MaskedValue

// The one place a view is built; a sensitive item's value, written and default are masked here.
func viewOf(
	ctx context.Context,
	localizer i18n.Localizer,
	item settings.DeclaredItem,
	written string,
	hasRow bool,
	value string,
) SettingsAdminSetting {
	view := SettingsAdminSetting{
		Key:         item.Key,
		Namespace:   item.Module,
		Type:        item.Type.String(),
		Title:       text(ctx, localizer, item.TitleKey, ""),
		Description: text(ctx, localizer, item.DescriptionKey, item.Description),
		Control:     string(item.Control),
		Options:     optionsOf(ctx, localizer, item.Options),
		Domain:      domainText(ctx, localizer, item),
		Sensitive:   item.Sensitive,
		Default:     item.Default,
		Written:     written,
		HasRow:      hasRow,
		Value:       value,
	}
	if item.Sensitive {
		view.Default = ""
		view.Written = maskedValue
		view.Value = maskedValue
	}
	return view
}

func optionsOf(ctx context.Context, localizer i18n.Localizer, declared []settings.Option) []SettingsAdminOption {
	options := make([]SettingsAdminOption, 0, len(declared))
	for _, option := range declared {
		options = append(options, SettingsAdminOption{
			Value: option.Value,
			Label: text(ctx, localizer, option.LabelKey, option.Value),
		})
	}
	return options
}

// text renders key in the request's language. A missing key, a missing localizer
// and a localizer that answers the key itself, which is how it reports a missing
// entry, all give the fallback.
func text(ctx context.Context, localizer i18n.Localizer, key, fallback string) string {
	if localizer == nil || key == "" {
		return fallback
	}
	if rendered := localizer.Localize(ctx, i18n.Key(key), nil); rendered != key {
		return rendered
	}
	return fallback
}

var durationType = reflect.TypeFor[time.Duration]()

var textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()

// renderValue writes a resolved value in the declared type's own text form, the
// form the settings module stores, so a view's value compares with its written and
// default.
func renderValue(typ reflect.Type, value any) (string, error) {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || rv.Type() != typ {
		return "", fmt.Errorf("%w: the declared type is %s and the value is %T",
			settings.ErrTypeMismatch, typ, value)
	}
	if decodesFromText(typ) {
		held := reflect.New(typ)
		held.Elem().Set(rv)
		marshaler, ok := reflect.TypeAssert[encoding.TextMarshaler](held)
		if !ok {
			return "", fmt.Errorf("the declared type %s has no MarshalText", typ)
		}
		text, err := marshaler.MarshalText()
		if err != nil {
			return "", fmt.Errorf("%w: writing a %s value as text: %w", settings.ErrTypeMismatch, typ, err)
		}
		return string(text), nil
	}
	if typ == durationType {
		return time.Duration(rv.Int()).String(), nil
	}
	switch typ.Kind() {
	case reflect.String:
		return rv.String(), nil
	case reflect.Bool:
		return strconv.FormatBool(rv.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(rv.Float(), 'g', -1, typ.Bits()), nil
	}
	return "", fmt.Errorf("%w: the declared type %s has no text form", settings.ErrTypeMismatch, typ)
}

func decodesFromText(t reflect.Type) bool {
	if t.Implements(textUnmarshalerType) {
		return true
	}
	return t.Kind() != reflect.Pointer && reflect.PointerTo(t).Implements(textUnmarshalerType)
}
