package db

import (
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/internal/configtest"
)

// TestConfigurationDefaultsAndRefusal checks both interval defaults, origins and non-positive refusals.
func TestConfigurationDefaultsAndRefusal(t *testing.T) {
	reader := configtest.Reader(t, "{}", Module())
	got, err := readSettings(reader)
	if err != nil {
		t.Fatalf("reading the default configuration: %v", err)
	}
	if got.pollInterval != time.Second || got.retireEvery != time.Hour {
		t.Errorf("defaults are poll-interval %s and retire-every %s, want 1s and 1h",
			got.pollInterval, got.retireEvery)
	}

	explicit := configtest.Reader(t,
		`{"changelog":{"db":{"poll-interval":"25ms","retire-every":"2m"}}}`, Module())
	got, err = readSettings(explicit)
	if err != nil {
		t.Fatalf("reading an explicit configuration: %v", err)
	}
	if got.pollInterval != 25*time.Millisecond || got.retireEvery != 2*time.Minute {
		t.Errorf("explicit configuration gave poll-interval %s and retire-every %s, want 25ms and 2m",
			got.pollInterval, got.retireEvery)
	}

	schema := schema()
	for _, key := range []string{pollIntervalItem, retireEveryItem} {
		item, ok := schema.Items[key]
		if !ok {
			t.Fatalf("the schema does not declare %s", key)
		}
		if item.Origins != config.OriginPrimary {
			t.Errorf("%s takes origins %v, want OriginPrimary only", key, item.Origins)
		}
	}

	cases := []struct {
		key   string
		value string
		want  string
	}{
		{"poll-interval", "0s", "changelog.db.poll-interval"},
		{"poll-interval", "-1s", "changelog.db.poll-interval"},
		{"retire-every", "0s", "changelog.db.retire-every"},
		{"retire-every", "-2s", "changelog.db.retire-every"},
	}
	for _, tc := range cases {
		spec := sqliteSpec(changelog.Stream{Name: "s"})
		spec.changelog = map[string]any{tc.key: tc.value}
		err := driveAssembly(t, spec)
		if err == nil {
			t.Errorf("%s=%s started, want a configuration refusal", tc.key, tc.value)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s=%s failed with %q, want the error to name %s", tc.key, tc.value, err, tc.want)
		}
		if errors.Is(err, ErrInvalidStream) || errors.Is(err, ErrDuplicateStream) {
			t.Errorf("%s=%s failed with %v, which wraps one of this package's stream sentinels", tc.key,
				tc.value, err)
		}
	}
}

// TestInvalidStreamDeclarationsFailStartup covers every invalid Stream name and negative retention.
func TestInvalidStreamDeclarationsFailStartup(t *testing.T) {
	cases := []struct {
		name      string
		stream    changelog.Stream
		fragments []string
	}{
		{"empty name", changelog.Stream{Name: ""}, []string{"test.streams", `""`, "empty name"}},
		{
			"over 200 bytes",
			changelog.Stream{Name: strings.Repeat("a", 201)},
			[]string{"test.streams", strings.Repeat("a", 201), "201 bytes"},
		},
		{
			"invalid UTF-8",
			changelog.Stream{Name: "bad\xffname"},
			[]string{"test.streams", "not valid UTF-8"},
		},
		{"NUL byte", changelog.Stream{Name: "nul\x00name"}, []string{"test.streams", "NUL"}},
		{
			"negative retention",
			changelog.Stream{Name: "ret.negative", Retention: -time.Second},
			[]string{"test.streams", "ret.negative", "-1s"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := driveAssembly(t, assemblySpec{
				extras: []core.Module{streamModule("test.streams", tc.stream)},
			})
			if err == nil {
				t.Fatalf("the declaration started, want an invalid-stream refusal")
			}
			if !errors.Is(err, ErrInvalidStream) {
				t.Fatalf("the declaration gave %v, want ErrInvalidStream", err)
			}
			for _, fragment := range tc.fragments {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("the error %q does not name %q", err, fragment)
				}
			}
		})
	}
}

// TestDuplicateStreamsFailStartup checks duplicate declarations across modules and within one.
func TestDuplicateStreamsFailStartup(t *testing.T) {
	t.Run("across modules", func(t *testing.T) {
		spec := assemblySpec{extras: []core.Module{
			streamModule("mod.alpha", changelog.Stream{Name: "shared"}),
			streamModule("mod.beta", changelog.Stream{Name: "shared"}),
		}}
		err := driveAssembly(t, spec)
		if err == nil {
			t.Fatal("the duplicate started, want ErrDuplicateStream")
		}
		if !errors.Is(err, ErrDuplicateStream) {
			t.Fatalf("the duplicate gave %v, want ErrDuplicateStream", err)
		}
		if !containsAll(err.Error(), "mod.alpha", "mod.beta", "shared") {
			t.Errorf("the error %q does not name both modules and the stream", err)
		}
	})
	t.Run("within one module", func(t *testing.T) {
		spec := assemblySpec{extras: []core.Module{
			streamModule("mod.alpha", changelog.Stream{Name: "twice"}, changelog.Stream{Name: "twice"}),
		}}
		err := driveAssembly(t, spec)
		if err == nil {
			t.Fatal("the duplicate started, want ErrDuplicateStream")
		}
		if !errors.Is(err, ErrDuplicateStream) {
			t.Fatalf("the duplicate gave %v, want ErrDuplicateStream", err)
		}
		if !containsAll(err.Error(), "mod.alpha", "twice") {
			t.Errorf("the error %q does not name the module and the stream", err)
		}
	})
}

// TestAStoodDownModulesStreamIsUnknown checks a declaration from a stood-down module is not in force.
func TestAStoodDownModulesStreamIsUnknown(t *testing.T) {
	spec := sqliteSpec()
	spec.extras = []core.Module{
		streamModule("test.live", changelog.Stream{Name: "live"}),
		stoodDownModule("test.gone", changelog.Stream{Name: "ghost"}),
	}
	a := startAssembly(t, spec)

	select {
	case <-a.log.Changed("ghost"):
		// A closed channel is the expected answer.
	default:
		t.Fatal("Changed of the stood-down module's stream returned an open channel, want a closed one")
	}
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		_, err := a.log.Append(tx, "ghost", changelog.Record{Kind: "k"})
		return err
	})
	if !errors.Is(err, changelog.ErrUnknownStream) {
		t.Errorf("Append to the stood-down module's stream gave %v, want ErrUnknownStream", err)
	}
	if _, err := a.log.Read(a.database.DB(), "ghost", 0, 10); !errors.Is(err, changelog.ErrUnknownStream) {
		t.Errorf("Read of the stood-down module's stream gave %v, want ErrUnknownStream", err)
	}
	if _, err := a.log.Latest(a.database.DB(), "ghost"); !errors.Is(err, changelog.ErrUnknownStream) {
		t.Errorf("Latest of the stood-down module's stream gave %v, want ErrUnknownStream", err)
	}
	pos := appendOne(t, a.database, a.log, "live", changelog.Record{Kind: "k"})
	if pos != 1 {
		t.Errorf("the live stream's first position is %d, want 1", pos)
	}
}
