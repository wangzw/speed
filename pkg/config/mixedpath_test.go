package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
)

type sqliteSection struct {
	DSN string `config:"dsn"`
}

type databaseOptions struct {
	SQLite sqliteSection `config:"sqlite"`
}

func databaseLoader(t *testing.T, document map[string]any, withDocument bool) (*loader, *strings.Builder) {
	t.Helper()
	stderr := &strings.Builder{}
	reg := core.New()
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(providing("format.yaml", yamlParser(document)))
	prototype := databaseOptions{SQLite: sqliteSection{DSN: "DEFAULT"}}
	reg.Register(declaring("db", Schema{
		Namespace: "db",
		Mounts:    []Mount{{Value: &prototype}},
		Items: map[string]Item{
			"sqlite.dsn": {
				Origins:     OriginPrimary | OriginEnv,
				Sensitive:   true,
				Description: "the sqlite DSN",
			},
		},
	}))
	if withDocument {
		reg.Register(withDefaults("yaml", "ignored"))
	}
	l, err := newLoader(reg, stderr)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	return l, stderr
}

// TestMixedPathPrimarySensitiveScalarReportsThePrimarySource checks that a sensitive
// scalar written as a dotted section with a nested key reports the primary source.
func TestMixedPathPrimarySensitiveScalarReportsThePrimarySource(t *testing.T) {
	l, stderr := databaseLoader(t, nil, false)
	givePrimaryWhole(t, l, map[string]any{
		"db.sqlite": map[string]any{"dsn": "FILE"},
	})
	var opts databaseOptions
	if err := l.Reader().Decode("db", &opts); err != nil {
		t.Fatalf("decoding failed: %v", err)
	}
	if opts.SQLite.DSN != "FILE" {
		t.Errorf("db.sqlite.dsn decoded to %q, want %q", opts.SQLite.DSN, "FILE")
	}
	layer, err := EffectiveLayer(l.Reader(), "db.sqlite.dsn")
	if err != nil {
		t.Fatalf("asking for the layer failed: %v", err)
	}
	if layer != LayerPrimary {
		t.Errorf("db.sqlite.dsn reports layer %v, want LayerPrimary", layer)
	}
	l.ReportSensitive()
	want := `sensitive item "db.sqlite.dsn" takes its value from the primary config source`
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("the report reads %q, which does not say %q", stderr.String(), want)
	}
}

// TestMixedPathHostDefaultsDocumentSuppliesASensitiveScalar checks that a sensitive
// scalar supplied by the host defaults document in the mixed form decodes the
// document's value and reports the document as its source.
func TestMixedPathHostDefaultsDocumentSuppliesASensitiveScalar(t *testing.T) {
	l, stderr := databaseLoader(t, map[string]any{
		"db.sqlite": map[string]any{"dsn": "DOCUMENT"},
	}, true)
	var opts databaseOptions
	if err := l.Reader().Decode("db", &opts); err != nil {
		t.Fatalf("decoding failed: %v", err)
	}
	if opts.SQLite.DSN != "DOCUMENT" {
		t.Errorf("db.sqlite.dsn decoded to %q, want the document's %q", opts.SQLite.DSN, "DOCUMENT")
	}
	layer, err := EffectiveLayer(l.Reader(), "db.sqlite.dsn")
	if err != nil {
		t.Fatalf("asking for the layer failed: %v", err)
	}
	if layer != LayerDefault {
		t.Errorf("db.sqlite.dsn reports layer %v, want LayerDefault: the host defaults "+
			"document is the default layer", layer)
	}
	l.ReportSensitive()
	want := `sensitive item "db.sqlite.dsn" takes its value from the host defaults document`
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("the report reads %q, which does not say %q", stderr.String(), want)
	}
}

type storeSection struct {
	Labels map[string]string `config:"labels"`
}

type storeOptions struct {
	DB storeSection `config:"db"`
}

// TestMixedPathPrimaryContainerDecodesThePrimaryValue checks that a container item
// written as a dotted section with nested keys decodes the primary source's value.
func TestMixedPathPrimaryContainerDecodesThePrimaryValue(t *testing.T) {
	prototype := storeOptions{DB: storeSection{Labels: map[string]string{"tier": "hot"}}}
	l := loadOver(t, declaring("store", Schema{
		Namespace: "store",
		Mounts:    []Mount{{Value: &prototype}},
	}))
	givePrimaryWhole(t, l, map[string]any{
		"store.db": map[string]any{"labels": map[string]any{"Zone": "EU-West"}},
	})
	var opts storeOptions
	if err := l.Reader().Decode("store", &opts); err != nil {
		t.Fatalf("decoding failed: %v", err)
	}
	want := map[string]string{"Zone": "EU-West"}
	if !reflect.DeepEqual(opts.DB.Labels, want) {
		t.Errorf("store.db.labels decoded to %#v, want %#v", opts.DB.Labels, want)
	}
	layer, err := EffectiveLayer(l.Reader(), "store.db.labels")
	if err != nil {
		t.Fatalf("asking for the layer failed: %v", err)
	}
	if layer != LayerPrimary {
		t.Errorf("store.db.labels reports layer %v, want LayerPrimary", layer)
	}
}

// TestMixedPathHostDefaultsDocumentSuppliesAContainer checks that a container item
// supplied by the host defaults document in the mixed form decodes the document's
// value rather than the prototype's.
func TestMixedPathHostDefaultsDocumentSuppliesAContainer(t *testing.T) {
	prototype := storeOptions{DB: storeSection{Labels: map[string]string{"tier": "hot"}}}
	l := loadOver(t,
		providing("format.yaml", yamlParser(map[string]any{
			"store.db": map[string]any{"labels": map[string]any{"Zone": "EU-West"}},
		})),
		declaring("store", Schema{
			Namespace: "store",
			Mounts:    []Mount{{Value: &prototype}},
		}),
		withDefaults("yaml", "ignored"),
	)
	var opts storeOptions
	if err := l.Reader().Decode("store", &opts); err != nil {
		t.Fatalf("decoding failed: %v", err)
	}
	want := map[string]string{"Zone": "EU-West"}
	if !reflect.DeepEqual(opts.DB.Labels, want) {
		t.Errorf("store.db.labels decoded to %#v, want the document's %#v", opts.DB.Labels, want)
	}
}

type deepLeaf struct {
	D string `config:"d"`
}

type deepC struct {
	C deepLeaf `config:"c"`
}

type deepB struct {
	B deepC `config:"b"`
}

type deepA struct {
	A deepB `config:"a"`
}

func deepPathLoader(t *testing.T) (*loader, *strings.Builder) {
	t.Helper()
	stderr := &strings.Builder{}
	reg := core.New()
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	prototype := deepA{A: deepB{B: deepC{C: deepLeaf{D: "DEFAULT"}}}}
	reg.Register(declaring("deep", Schema{
		Mounts: []Mount{{Value: &prototype}},
		Items: map[string]Item{
			"a.b.c.d": {
				Origins:     OriginPrimary | OriginEnv,
				Sensitive:   true,
				Description: "the deep secret",
			},
		},
	}))
	l, err := newLoader(reg, stderr)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	return l, stderr
}

// TestMixedPathSplitsAtEverySegment checks that a three-dot path is found in every
// form the design allows, including splits below the first segment.
func TestMixedPathSplitsAtEverySegment(t *testing.T) {
	cases := []struct {
		name    string
		content map[string]any
	}{
		{name: "one dotted key", content: map[string]any{"a.b.c.d": "FILE"}},
		{name: "fully nested", content: map[string]any{
			"a": map[string]any{"b": map[string]any{"c": map[string]any{"d": "FILE"}}},
		}},
		{name: "dotted section at the root", content: map[string]any{
			"a.b": map[string]any{"c": map[string]any{"d": "FILE"}},
		}},
		{name: "dotted section below the root", content: map[string]any{
			"a": map[string]any{"b.c": map[string]any{"d": "FILE"}},
		}},
		{name: "dotted section covering three segments", content: map[string]any{
			"a.b.c": map[string]any{"d": "FILE"},
		}},
		{name: "two dotted sections", content: map[string]any{
			"a.b": map[string]any{"c.d": "FILE"},
		}},
		{name: "dotted leaf below the root", content: map[string]any{
			"a": map[string]any{"b.c.d": "FILE"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, stderr := deepPathLoader(t)
			givePrimaryWhole(t, l, tc.content)
			var opts deepA
			if err := l.Reader().Decode("", &opts); err != nil {
				t.Fatalf("decoding failed: %v", err)
			}
			if opts.A.B.C.D != "FILE" {
				t.Errorf("a.b.c.d decoded to %q, want %q", opts.A.B.C.D, "FILE")
			}
			layer, err := EffectiveLayer(l.Reader(), "a.b.c.d")
			if err != nil {
				t.Fatalf("asking for the layer failed: %v", err)
			}
			if layer != LayerPrimary {
				t.Errorf("a.b.c.d reports layer %v, want LayerPrimary", layer)
			}
			l.ReportSensitive()
			want := `sensitive item "a.b.c.d" takes its value from the primary config source`
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("the report reads %q, which does not say %q", stderr.String(), want)
			}
		})
	}
}

type mixedSiblingC struct {
	D string `config:"d"`
}

type mixedSiblingB struct {
	X string        `config:"x"`
	C mixedSiblingC `config:"c"`
}

type mixedSiblingA struct {
	X string        `config:"x"`
	B mixedSiblingB `config:"b"`
}

type mixedSiblingRoot struct {
	A mixedSiblingA `config:"a"`
}

func mixedSiblingLoader(t *testing.T, document map[string]any, withDocument, required bool) (*loader, *strings.Builder) {
	t.Helper()
	stderr := &strings.Builder{}
	reg := core.New()
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(providing("format.yaml", yamlParser(document)))
	prototype := mixedSiblingRoot{A: mixedSiblingA{
		X: "PROTOTYPE-X",
		B: mixedSiblingB{X: "PROTOTYPE-BX", C: mixedSiblingC{D: "PROTOTYPE-D"}},
	}}
	reg.Register(declaring("mixed", Schema{
		Mounts: []Mount{{Value: &prototype}},
		Items: map[string]Item{
			"a.x":     {Origins: OriginPrimary | OriginEnv, Sensitive: true, Description: "the first sibling"},
			"a.b.x":   {Origins: OriginPrimary | OriginEnv, Sensitive: true, Description: "the second sibling"},
			"a.b.c.d": {Origins: OriginPrimary | OriginEnv, Required: required, Sensitive: true, Description: "the deep secret"},
		},
	}))
	if withDocument {
		reg.Register(withDefaults("yaml", "ignored"))
	}
	l, err := newLoader(reg, stderr)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	return l, stderr
}

func runMixedSiblingScalar(t *testing.T, content map[string]any, wantTarget, wantSiblingPath, wantSibling string, wantLayer Layer, wantSource string) {
	t.Helper()
	withDocument := wantLayer == LayerDefault
	var document map[string]any
	if withDocument {
		document = content
	}
	l, stderr := mixedSiblingLoader(t, document, withDocument, false)
	if !withDocument {
		givePrimaryWhole(t, l, content)
	}
	var opts mixedSiblingRoot
	if err := l.Reader().Decode("", &opts); err != nil {
		t.Fatalf("decoding failed: %v", err)
	}
	if opts.A.B.C.D != wantTarget {
		t.Errorf("a.b.c.d decoded to %q, want %q", opts.A.B.C.D, wantTarget)
	}
	var gotSibling string
	switch wantSiblingPath {
	case "a.x":
		gotSibling = opts.A.X
	case "a.b.x":
		gotSibling = opts.A.B.X
	default:
		t.Fatalf("unknown sibling path %q", wantSiblingPath)
	}
	if gotSibling != wantSibling {
		t.Errorf("%s decoded to %q, want %q", wantSiblingPath, gotSibling, wantSibling)
	}
	for _, path := range []string{"a.b.c.d", wantSiblingPath} {
		layer, err := EffectiveLayer(l.Reader(), path)
		if err != nil {
			t.Fatalf("asking for the layer of %s failed: %v", path, err)
		}
		if layer != wantLayer {
			t.Errorf("%s reports layer %v, want %v", path, layer, wantLayer)
		}
	}
	l.ReportSensitive()
	for _, path := range []string{"a.b.c.d", wantSiblingPath} {
		want := `sensitive item "` + path + `" takes its value from ` + wantSource
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("the report reads %q, which does not say %q", stderr.String(), want)
		}
	}
}

// TestMixedPathSiblingSpellingPrimaryScalar checks that a sensitive scalar and its
// sibling written as the same section in two spellings decode their primary values
// and report the primary source.
func TestMixedPathSiblingSpellingPrimaryScalar(t *testing.T) {
	cases := []struct {
		name            string
		content         map[string]any
		wantSiblingPath string
		wantSibling     string
	}{
		{
			name: "shorter prefix holds a sibling",
			content: map[string]any{
				"a":   map[string]any{"x": "X"},
				"a.b": map[string]any{"c": map[string]any{"d": "FILE"}},
			},
			wantSiblingPath: "a.x",
			wantSibling:     "X",
		},
		{
			name: "longer prefix holds a sibling",
			content: map[string]any{
				"a":   map[string]any{"b": map[string]any{"c": map[string]any{"d": "FILE"}}},
				"a.b": map[string]any{"x": "X"},
			},
			wantSiblingPath: "a.b.x",
			wantSibling:     "X",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runMixedSiblingScalar(t, tc.content, "FILE", tc.wantSiblingPath, tc.wantSibling,
				LayerPrimary, "the primary config source")
		})
	}
}

// TestMixedPathSiblingSpellingDocumentScalar checks that a sensitive scalar and its
// sibling written as the same section in two spellings decode the host defaults
// document's values and report the document as their source.
func TestMixedPathSiblingSpellingDocumentScalar(t *testing.T) {
	cases := []struct {
		name            string
		content         map[string]any
		wantSiblingPath string
		wantSibling     string
	}{
		{
			name: "shorter prefix holds a sibling",
			content: map[string]any{
				"a":   map[string]any{"x": "X"},
				"a.b": map[string]any{"c": map[string]any{"d": "DOCUMENT"}},
			},
			wantSiblingPath: "a.x",
			wantSibling:     "X",
		},
		{
			name: "longer prefix holds a sibling",
			content: map[string]any{
				"a":   map[string]any{"b": map[string]any{"c": map[string]any{"d": "DOCUMENT"}}},
				"a.b": map[string]any{"x": "X"},
			},
			wantSiblingPath: "a.b.x",
			wantSibling:     "X",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runMixedSiblingScalar(t, tc.content, "DOCUMENT", tc.wantSiblingPath, tc.wantSibling,
				LayerDefault, "the host defaults document")
		})
	}
}

type mixedSiblingDB struct {
	Name   string            `config:"name"`
	Labels map[string]string `config:"labels"`
}

type mixedSiblingStore struct {
	DB mixedSiblingDB `config:"db"`
}

func mixedSiblingStoreLoader(t *testing.T, document map[string]any, withDocument bool) (*loader, *strings.Builder) {
	t.Helper()
	stderr := &strings.Builder{}
	reg := core.New()
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(providing("format.yaml", yamlParser(document)))
	prototype := mixedSiblingStore{DB: mixedSiblingDB{
		Name:   "PROTOTYPE-NAME",
		Labels: map[string]string{"tier": "prototype"},
	}}
	reg.Register(declaring("store", Schema{
		Namespace: "store",
		Mounts:    []Mount{{Value: &prototype}},
		Items: map[string]Item{
			"db.name":   {Origins: OriginPrimary | OriginEnv, Sensitive: true, Description: "the store name"},
			"db.labels": {Origins: OriginPrimary | OriginEnv, Sensitive: true, Description: "the store labels"},
		},
	}))
	if withDocument {
		reg.Register(withDefaults("yaml", "ignored"))
	}
	l, err := newLoader(reg, stderr)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	return l, stderr
}

func runMixedSiblingContainer(t *testing.T, content map[string]any, wantLayer Layer, wantSource string) {
	t.Helper()
	withDocument := wantLayer == LayerDefault
	var document map[string]any
	if withDocument {
		document = content
	}
	l, stderr := mixedSiblingStoreLoader(t, document, withDocument)
	if !withDocument {
		givePrimaryWhole(t, l, content)
	}
	var opts mixedSiblingStore
	if err := l.Reader().Decode("store", &opts); err != nil {
		t.Fatalf("decoding failed: %v", err)
	}
	wantLabels := map[string]string{"Zone": "EU-West"}
	if !reflect.DeepEqual(opts.DB.Labels, wantLabels) {
		t.Errorf("store.db.labels decoded to %#v, want %#v", opts.DB.Labels, wantLabels)
	}
	if opts.DB.Name != "N" {
		t.Errorf("store.db.name decoded to %q, want %q", opts.DB.Name, "N")
	}
	for _, path := range []string{"store.db.labels", "store.db.name"} {
		layer, err := EffectiveLayer(l.Reader(), path)
		if err != nil {
			t.Fatalf("asking for the layer of %s failed: %v", path, err)
		}
		if layer != wantLayer {
			t.Errorf("%s reports layer %v, want %v", path, layer, wantLayer)
		}
	}
	l.ReportSensitive()
	for _, path := range []string{"store.db.labels", "store.db.name"} {
		want := `sensitive item "` + path + `" takes its value from ` + wantSource
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("the report reads %q, which does not say %q", stderr.String(), want)
		}
	}
}

// TestMixedPathSiblingSpellingPrimaryContainer checks that a container and its
// sibling written as the same section in two spellings decode their primary values
// and report the primary source.
func TestMixedPathSiblingSpellingPrimaryContainer(t *testing.T) {
	cases := []struct {
		name    string
		content map[string]any
	}{
		{
			name: "shorter prefix holds a sibling",
			content: map[string]any{
				"store":    map[string]any{"db": map[string]any{"name": "N"}},
				"store.db": map[string]any{"labels": map[string]any{"Zone": "EU-West"}},
			},
		},
		{
			name: "longer prefix holds a sibling",
			content: map[string]any{
				"store":    map[string]any{"db": map[string]any{"labels": map[string]any{"Zone": "EU-West"}}},
				"store.db": map[string]any{"name": "N"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runMixedSiblingContainer(t, tc.content, LayerPrimary, "the primary config source")
		})
	}
}

// TestMixedPathSiblingSpellingDocumentContainer checks that a container and its
// sibling written as the same section in two spellings decode the host defaults
// document's values and report the document as their source.
func TestMixedPathSiblingSpellingDocumentContainer(t *testing.T) {
	cases := []struct {
		name    string
		content map[string]any
	}{
		{
			name: "shorter prefix holds a sibling",
			content: map[string]any{
				"store":    map[string]any{"db": map[string]any{"name": "N"}},
				"store.db": map[string]any{"labels": map[string]any{"Zone": "EU-West"}},
			},
		},
		{
			name: "longer prefix holds a sibling",
			content: map[string]any{
				"store":    map[string]any{"db": map[string]any{"labels": map[string]any{"Zone": "EU-West"}}},
				"store.db": map[string]any{"name": "N"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runMixedSiblingContainer(t, tc.content, LayerDefault, "the host defaults document")
		})
	}
}

// TestMixedPathRequiredSatisfiedByDocument checks that a required item supplied by
// the host defaults document in the mixed form decodes the document's value.
func TestMixedPathRequiredSatisfiedByDocument(t *testing.T) {
	document := map[string]any{
		"a.b": map[string]any{"c": map[string]any{"d": "DOCUMENT"}},
	}
	l, stderr := mixedSiblingLoader(t, document, true, true)
	var opts mixedSiblingRoot
	if err := l.Reader().Decode("", &opts); err != nil {
		t.Fatalf("a required item supplied by the host defaults document in the mixed form "+
			"failed to decode: %v", err)
	}
	if opts.A.B.C.D != "DOCUMENT" {
		t.Errorf("a.b.c.d decoded to %q, want the document's %q", opts.A.B.C.D, "DOCUMENT")
	}
	layer, err := EffectiveLayer(l.Reader(), "a.b.c.d")
	if err != nil {
		t.Fatalf("asking for the layer failed: %v", err)
	}
	if layer != LayerDefault {
		t.Errorf("a.b.c.d reports layer %v, want LayerDefault", layer)
	}
	l.ReportSensitive()
	want := `sensitive item "a.b.c.d" takes its value from the host defaults document`
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("the report reads %q, which does not say %q", stderr.String(), want)
	}
}
