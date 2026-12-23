package mail

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

const namingLogModuleName = "mail.naming-log"

type namingLogProduct struct {
	buf   bytes.Buffer
	names []string
}

func (p *namingLogProduct) Named(name string) *slog.Logger {
	p.names = append(p.names, name)
	return slog.New(slog.NewTextHandler(&p.buf, nil)).With(log.ModuleAttrKey, name)
}

func (p *namingLogProduct) Redaction() log.Redaction { return noopLogRedaction{} }

type noopLogRedaction struct{}

func (noopLogRedaction) AddKeys(...string) {}

func (noopLogRedaction) AddPattern(string, log.Matcher) {}

func namingLogModule(product *namingLogProduct) core.Module {
	return core.Module{
		Name:     namingLogModuleName,
		Provides: []core.Provision{{Token: (*log.Logger)(nil), Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return product, nil },
	}
}

func recordingCarrierSpec(logger **slog.Logger) Spec[stubConfig] {
	spec := validSpec()
	spec.Open = func(ctx context.Context, _ *stubConfig) (Sender, error) {
		*logger = log.FromContext(ctx)
		return stubSender{}, nil
	}
	return spec
}

// TestOpenRecordsTheNamedCarrierLogger checks that Open sees the logger named after
// the carrier's module when a logging product is supplied.
func TestOpenRecordsTheNamedCarrierLogger(t *testing.T) {
	product := &namingLogProduct{}
	reg := registryWithReader(t, completeBody())
	reg.Register(namingLogModule(product))
	var recorded *slog.Logger
	reg.Register(NewModule(recordingCarrierSpec(&recorded)))

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{stubName, config.ModuleName, namingLogModuleName},
	})
	if err != nil {
		t.Fatalf("driving the carrier: %v", err)
	}
	if recorded == nil {
		t.Fatal("Open recorded no logger")
	}
	recorded.Info("a record")
	out := product.buf.String()
	if !strings.Contains(out, log.ModuleAttrKey+"="+stubName) {
		t.Errorf("the record through the recorded logger is %q, want it to carry %s=%s",
			out, log.ModuleAttrKey, stubName)
	}
	if len(product.names) != 1 || product.names[0] != stubName {
		t.Errorf("the product's Named was called with %v, want [%s]", product.names, stubName)
	}
}

// TestOpenRecordsTheDefaultLoggerWithoutLogging checks that Open sees the default
// logger when no logging product is supplied.
func TestOpenRecordsTheDefaultLoggerWithoutLogging(t *testing.T) {
	reg := registryWithReader(t, completeBody())
	var recorded *slog.Logger
	reg.Register(NewModule(recordingCarrierSpec(&recorded)))

	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{stubName, config.ModuleName},
	})
	if err != nil {
		t.Fatalf("driving the carrier: %v", err)
	}
	if recorded != log.Default() {
		t.Errorf("Open recorded %p, want the default logger %p", recorded, log.Default())
	}
}
