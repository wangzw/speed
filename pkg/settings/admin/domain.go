package admin

import (
	"context"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/settings"
)

const domainKeyPrefix = "settings.admin.domain."

// durationUnits stop at hours, the largest unit a duration input takes.
var durationUnits = [...]struct {
	size time.Duration
	key  string
}{
	{time.Hour, "hour"},
	{time.Minute, "minute"},
	{time.Second, "second"},
	{time.Millisecond, "millisecond"},
	{time.Microsecond, "microsecond"},
	{time.Nanosecond, "nanosecond"},
}

var byteUnits = [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}

// domainText renders the item's domain in the request's language. A structured
// rule is the whole English Rule when there is no localizer, an entry it needs is
// missing or a bound does not fit a template.
func domainText(ctx context.Context, localizer i18n.Localizer, item settings.DeclaredItem) string {
	switch item.Domain.Kind() {
	case settings.RuleNone:
		return ""
	case settings.RuleText:
		return text(ctx, localizer, item.RuleKey, item.Domain.Rule())
	}
	if localizer == nil {
		return item.Domain.Rule()
	}
	r := domainRenderer{ctx: ctx, localizer: localizer}
	if rendered := r.structured(item.Domain); !r.failed {
		return rendered
	}
	return item.Domain.Rule()
}

type domainRenderer struct {
	ctx       context.Context
	localizer i18n.Localizer
	failed    bool
}

func (r *domainRenderer) structured(d settings.Domain) string {
	lo, hi := d.Bounds()
	kind := string(d.Kind())
	switch d.Kind() {
	case settings.RuleIntegersBetween:
		return r.localize(kind, i18n.Args{"lo": r.integer(lo), "hi": r.integer(hi)})
	case settings.RuleIntegersAtLeast:
		return r.localize(kind, i18n.Args{"lo": r.integer(lo)})
	case settings.RuleDurationsBetween:
		return r.localize(kind, i18n.Args{"lo": i18n.String(r.duration(lo)), "hi": i18n.String(r.duration(hi))})
	case settings.RuleDurationsAtLeast:
		return r.localize(kind, i18n.Args{"lo": i18n.String(r.duration(lo))})
	case settings.RuleBytesAtLeast:
		return r.localize(kind, i18n.Args{"lo": i18n.String(r.size(lo))})
	case settings.RuleOneOf:
		return r.oneOf(d.Values())
	}
	r.failed = true
	return ""
}

// localize reports a missing entry the way text does: the localizer answers the key itself.
func (r *domainRenderer) localize(key string, args i18n.Args) string {
	full := domainKeyPrefix + key
	rendered := r.localizer.Localize(r.ctx, i18n.Key(full), args)
	if rendered == full {
		r.failed = true
	}
	return rendered
}

func (r *domainRenderer) integer(bound any) i18n.Value {
	v := reflect.ValueOf(bound)
	switch {
	case v.CanInt():
		return i18n.Int(int(v.Int()))
	case v.CanUint():
		if n := v.Uint(); n <= math.MaxInt64 {
			return i18n.Int(int(n))
		}
	}
	r.failed = true
	return i18n.Value{}
}

func (r *domainRenderer) duration(bound any) string {
	d, ok := bound.(time.Duration)
	if !ok || d == math.MinInt64 {
		r.failed = true
		return ""
	}
	if d == 0 {
		return r.localize("duration.second", i18n.Args{"n": i18n.Int(0)})
	}
	magnitude := max(d, -d)
	unit := durationUnits[len(durationUnits)-1]
	for _, u := range durationUnits {
		if magnitude%u.size == 0 {
			unit = u
			break
		}
	}
	return r.localize("duration."+unit.key, i18n.Args{"n": i18n.Int(int(d / unit.size))})
}

func (r *domainRenderer) size(bound any) string {
	exact := r.integer(bound)
	v := reflect.ValueOf(bound)
	var size uint64
	if v.CanUint() {
		size = v.Uint()
	} else if n := v.Int(); n > 0 {
		size = uint64(n)
	}
	unit := 0
	for size >= 1024 && size%1024 == 0 {
		size /= 1024
		unit++
	}
	if unit == 0 {
		return r.localize("size.bytes", i18n.Args{"bytes": exact})
	}
	return r.localize("size.binary", i18n.Args{
		"n": r.integer(size), "unit": i18n.String(byteUnits[unit-1]), "bytes": exact,
	})
}

func (r *domainRenderer) oneOf(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = r.localize("one-of.value", i18n.Args{"value": i18n.String(value)})
	}
	n := len(quoted)
	if n < 2 {
		return strings.Join(quoted, "")
	}
	rest := strings.Join(quoted[:n-1], r.localize("one-of.separator", nil))
	return r.localize("one-of.last", i18n.Args{"rest": i18n.String(rest), "last": i18n.String(quoted[n-1])})
}
