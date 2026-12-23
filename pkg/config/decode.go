package config

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
)

type reader struct {
	l      *loader
	judged map[string]bool
}

var _ Reader = (*reader)(nil)

func (r *reader) Decode(path string, target any) error {
	v := reflect.ValueOf(target)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		panic(fmt.Sprintf("config: Decode was given %T for %s, and it writes into a non-nil "+
			"pointer to a struct. Pass the address of the carrier struct declared for this path",
			target, pathLabel(path)))
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		panic(fmt.Sprintf("config: Decode was given %T for %s, which points at %s, and it "+
			"writes into a struct. Pass the address of the carrier struct declared for this path",
			target, pathLabel(path), v.Kind()))
	}
	return errors.Join(walkStruct(r, v, path, []reflect.Type{v.Type()})...)
}

// leafResolver supplies the value of one leaf. The walk over a carrier struct is
// the same whatever a leaf takes its value from, so every source shares it and
// differs only in the resolver.
type leafResolver interface {
	leaf(path string, fv reflect.Value) error
}

// walkStruct walks v field by field and hands each leaf to resolver. Every leaf
// is visited; the failures come back in field order, one per failing leaf.
func walkStruct(resolver leafResolver, v reflect.Value, prefix string, chain []reflect.Type) []error {
	var failures []error
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		name, tagged, skip := fieldName(f)
		if skip {
			continue
		}
		fv := v.Field(i)
		inner, inline, hollow := inlineEmbedded(f, fv, tagged)
		if hollow {
			continue
		}
		if inline {
			failures = append(failures, descendStruct(resolver, inner, prefix, chain, f)...)
			continue
		}
		key := joinPath(prefix, name)
		switch f.Type.Kind() {
		case reflect.Func, reflect.Chan, reflect.Interface:
			continue
		case reflect.Pointer:
			if f.Type.Elem().Kind() == reflect.Struct && !decodesFromText(f.Type) {
				if fv.IsNil() {
					continue
				}
				failures = append(failures, descendStruct(resolver, fv.Elem(), key, chain, f)...)
				continue
			}
		case reflect.Struct:
			if !decodesFromText(f.Type) {
				failures = append(failures, descendStruct(resolver, fv, key, chain, f)...)
				continue
			}
		}
		if err := resolver.leaf(key, fv); err != nil {
			failures = append(failures, err)
		}
	}
	return failures
}

func descendStruct(resolver leafResolver, v reflect.Value, key string, chain []reflect.Type, f reflect.StructField) []error {
	st := v.Type()
	if slices.Contains(chain, st) {
		panic(fmt.Sprintf("config: decoding %s reaches %s again through field %s, so walking "+
			"the target does not terminate. A configuration carrier has no back edges: drop "+
			"the field, or mirror the part of it that is meant to be configurable",
			pathLabel(key), typeName(st), f.Name))
	}
	return walkStruct(resolver, v, key, append(chain, st))
}

func (r *reader) leaf(path string, fv reflect.Value) error {
	item, declared := r.l.m.byPath[path]
	if declared && item.item.Required && r.judged[item.module] &&
		!r.l.given(item) && !r.l.documentGiven(item) {
		return r.leafKeyError(item, declared, path, fv, 0, nil, fmt.Errorf("%w: %q is required and none of the "+
			"primary config source, the environment, the command line and the host defaults document gave it a value. "+
			"The field value in the carrier struct does not count: a value nobody gave and "+
			"a value that happens to be the zero one would otherwise be the same thing",
			ErrMissingRequired, path))
	}
	if declared && !r.l.given(item) && meansUnset(reflect.ValueOf(item.def)) {
		return nil
	}
	// A container leaf comes from the source's unfolded tree, and the environment's JSON replaces the whole container first.
	if declared && item.kind == kindContainer {
		if text, set := r.l.envValue(item); set {
			if !fv.CanSet() {
				return nil
			}
			if err := envContainer(item, text, fv); err != nil {
				return r.leafKeyError(item, declared, path, fv, LayerEnvironment, text, err)
			}
			return r.judgeConstraints(item, declared, path, fv)
		}
		for _, tree := range [...]map[string]any{r.l.primary, r.l.defaults} {
			given, found := primaryValue(tree, path)
			if !found || given == nil {
				continue
			}
			if !fv.CanSet() {
				return nil
			}
			if err := convert(item, path, given, fv); err != nil {
				return r.leafKeyError(item, declared, path, fv, 0, given, err)
			}
			return r.judgeConstraints(item, declared, path, fv)
		}
	}
	raw := r.l.raw(item, path)
	if raw == nil || !fv.CanSet() {
		return nil
	}
	if err := convert(item, path, raw, fv); err != nil {
		return r.leafKeyError(item, declared, path, fv, 0, raw, err)
	}
	return r.judgeConstraints(item, declared, path, fv)
}

// judgeConstraints judges the value written into fv against the item's declared
// constraints, for the modules this run judges at run level.
func (r *reader) judgeConstraints(item *manifestItem, declared bool, path string, fv reflect.Value) error {
	if !declared || len(item.item.Constraints) == 0 || !r.judged[item.module] {
		return nil
	}
	prov := r.l.provenanceOf(item)
	return checkConstraints(item, path, fv, prov.layer, prov.origin)
}

// checkConstraints checks fv against item's declared constraints in declaration
// order and reports the first it fails.
func checkConstraints(item *manifestItem, path string, fv reflect.Value, layer Layer, origin string) error {
	if len(item.item.Constraints) == 0 {
		return nil
	}
	v, ok := derefValue(fv)
	if !ok {
		return nil
	}
	t := v.Type()
	for _, c := range item.item.Constraints {
		if c.holds(v) {
			continue
		}
		requirement := c.requirement(t)
		ke := &KeyError{
			Path:     path,
			Layer:    layer,
			Expected: requirement,
			Redacted: item.item.Sensitive,
		}
		if ke.Redacted {
			ke.Err = fmt.Errorf("%w: %q takes a value from %s, and it must be %s. The value is "+
				"not repeated here, since the item is sensitive",
				ErrConstraintViolated, path, origin, requirement)
			return ke
		}
		ke.Value = constraintValueText(item, v)
		ke.Err = fmt.Errorf("%w: %q is %s (from %s), and it must be %s",
			ErrConstraintViolated, path, ke.Value, origin, requirement)
		return ke
	}
	return nil
}

// constraintValueText renders the converted leaf value the way the help output
// renders a default.
func constraintValueText(item *manifestItem, v reflect.Value) string {
	if item.kind == kindStringList {
		return quoteForCommandLine(formatStringList(v))
	}
	return quoteForCommandLine(formatScalarDefault(v))
}

func layerOrigin(item *manifestItem, layer Layer) string {
	switch layer {
	case LayerPrimary:
		return "the primary config source"
	case LayerEnvironment:
		if item.envName != "" {
			return "the environment variable " + item.envName
		}
		return "the environment"
	case LayerCommandLine:
		return "the command line"
	default:
		return "its declared default"
	}
}

// leafKeyError wraps a leaf failure, taking the layer from provenanceOf when
// layer is 0 and redacting Value when the declared item is Sensitive.
func (r *reader) leafKeyError(item *manifestItem, declared bool, path string, fv reflect.Value, layer Layer, raw any, err error) error {
	ke := &KeyError{Path: path, Err: err}
	if declared {
		ke.Redacted = item.item.Sensitive
		if layer == 0 {
			layer = r.l.provenanceOf(item).layer
		}
	}
	switch {
	case errors.Is(err, ErrMissingRequired):
		ke.Expected = typeName(fv.Type())
	case errors.Is(err, ErrTypeMismatch):
		ke.Expected = typeName(fv.Type())
		ke.Layer = layer
		if !ke.Redacted {
			ke.Value = scalarText(raw)
		}
	}
	return ke
}

// scalarText formats a scalar value as text; container and nil values have no
// text form.
func scalarText(raw any) string {
	if raw == nil {
		return ""
	}
	switch reflect.ValueOf(raw).Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return fmt.Sprint(raw)
	default:
		return ""
	}
}

func (l *loader) raw(item *manifestItem, path string) any {
	if item != nil {
		given := l.bound[item.path]
		if value, set := l.envValue(item); set && (given == nil || !given.Changed) {
			return value
		}
	}
	return l.v.Get(path)
}

// convert writes one leaf's value, keeping a sensitive item's value out of the failure.
func convert(item *manifestItem, path string, raw any, fv reflect.Value) error {
	err := decodeInto(path, raw, fv)
	if err == nil || item == nil || !item.item.Sensitive {
		return err
	}
	return fmt.Errorf("%w: %q takes %s, and the value given does not convert to it. The value "+
		"is not repeated here, since the item is sensitive", ErrTypeMismatch, path, typeName(fv.Type()))
}

func primaryValue(tree map[string]any, path string) (any, bool) {
	if tree == nil {
		return nil, false
	}
	if value, present := tree[path]; present {
		return clonedTree(value), true
	}
	for at := 0; at < len(path); at++ {
		if path[at] != '.' {
			continue
		}
		section, isSection := tree[path[:at]].(map[string]any)
		if !isSection {
			continue
		}
		if value, found := primaryValue(section, path[at+1:]); found {
			return value, true
		}
	}
	return nil, false
}
