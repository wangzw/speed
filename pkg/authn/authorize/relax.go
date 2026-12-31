package authorize

import (
	"context"
	"errors"
	"log/slog"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/settings"
)

// dirRelaxed is the direction a switch is reported in when it moves to the
// value that checks less.
const dirRelaxed = "relax"

// clientMetadataPath is the watched setting: the only switch this module has.
const clientMetadataPath = ConfigNamespace + "." + clientMetadataKey

const (
	relaxedAction  = "authn.settings.relaxed"
	relaxedOutcome = "relaxed"
)

// subscribe watches the setting that admits self-described clients. Watching a
// change needs both the bus and the store the settings live in: with no store
// the setting reads as its declared default and there is no change to watch.
func (p *product) subscribe() {
	if p.bus == nil || p.setting == nil || p.setting.store == nil {
		return
	}
	p.bus.Subscribe(settings.ChangedEventType, ModuleName, p.onSettingsChanged)
}

// onSettingsChanged reports, as a Warn and a best-effort audit record, a move
// of the client-metadata switch to true. It is idempotent and never fails an
// event.
func (p *product) onSettingsChanged(ctx context.Context, evt event.Event) error {
	var change settings.Change
	if err := event.DecodePayload(evt.Payload, &change); err != nil {
		return nil
	}
	if change.Sensitive || evt.TenantID != "" || change.Key != clientMetadataPath {
		return nil
	}
	if change.New == "true" && change.Old != "true" {
		p.reportRelaxation(ctx, change.Key, dirRelaxed)
	}
	return nil
}

// diagnose writes the startup lines: the Warn for the loopback switch and for
// the relaxation switch already at its relaxing value.
func (p *product) diagnose() {
	if p.allowLoopback {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the loopback switch is on, so a client metadata "+
			"document may be fetched from a loopback address; it is for development and testing",
			slog.String("config", ConfigNamespace+"."+allowLoopbackItem))
	}
	if p.setting.clientMetadata() {
		p.warnRelaxation(clientMetadataPath, dirRelaxed)
	}
}

func (p *product) warnRelaxation(key, direction string) {
	p.logger.Warn(diagnosticPrefix+ModuleName+": a setting is at a value that checks less than before",
		slog.String("setting", key), slog.String("direction", direction))
}

func (p *product) reportRelaxation(ctx context.Context, key, direction string) {
	p.warnRelaxation(key, direction)
	if p.audit == nil {
		return
	}
	err := p.audit.Record(ctx, audit.Entry{
		Action:  relaxedAction,
		Object:  key,
		Outcome: relaxedOutcome,
		Detail:  map[string]string{"change": direction},
	})
	if err != nil {
		level := slog.LevelDebug
		if !errors.Is(ctx.Err(), context.Canceled) {
			level = slog.LevelError
			p.meters.auditFailed(ctx)
		}
		p.logger.Log(context.Background(), level, diagnosticPrefix+ModuleName+": the audit record of a relaxed setting could not be written",
			slog.String("setting", key), slog.String("cause", err.Error()))
	}
}
