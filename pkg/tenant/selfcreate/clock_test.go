package selfcreate

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/configtest"
	"github.com/vislake/speed/pkg/internal/routecontract"
	"github.com/vislake/speed/pkg/kv"
	"github.com/vislake/speed/pkg/settings"
	"github.com/vislake/speed/pkg/tenant"
)

// TestModuleDeclaresTheOptionalClock pins the optional clock requirement of the module descriptor.
func TestModuleDeclaresTheOptionalClock(t *testing.T) {
	want := core.Requirement{Token: (*clock.Clock)(nil), Optional: true}
	if !slices.Contains(Module().Requires, want) {
		t.Fatalf("the module requires %+v, want the optional clock requirement %+v", Module().Requires, want)
	}
}

type clockFixture struct {
	product     *product
	roster      *fakeRoster
	memberships *fakeMemberships
	kv          *fakeKV
	settings    *fakeSettings
	provisioner *fakeProvisioner
}

func withProductClock(t *testing.T, manual *clocktest.Manual, body func(t *testing.T, f *clockFixture)) {
	t.Helper()
	f := &clockFixture{
		roster:      newFakeRoster(),
		memberships: newFakeMemberships(),
		kv:          newFakeKV(),
		settings: &fakeSettings{values: map[string]int{
			maxOrganizationsPath: 5,
			maxPerHourPath:       3,
		}},
		provisioner: &fakeProvisioner{},
	}
	verification := &fakeVerification{status: authn.SignupStatus{State: authn.SignupVerified}}
	reservation := newFakeReservation()
	auditor := &recordedAudit{}
	modules := []core.Module{
		Module(),
		routecontract.StandIn("stand-in.catalog", f.roster, (*tenant.Catalog)(nil)),
		routecontract.StandIn("stand-in.memberships", f.memberships, (*authn.Memberships)(nil)),
		routecontract.StandIn("stand-in.verification", verification, (*authn.SignupVerification)(nil)),
		routecontract.StandIn("stand-in.reservation", reservation, (*authn.UsernameReservation)(nil)),
		routecontract.StandIn("stand-in.provisioner", f.provisioner, (*tenant.Provisioner)(nil)),
		routecontract.StandIn("stand-in.kv", f.kv, (*kv.KV)(nil)),
		routecontract.StandIn("stand-in.settings", f.settings, (*settings.Store)(nil)),
		routecontract.StandIn("stand-in.audit", auditor, (*audit.Audit)(nil)),
		routecontract.StandIn("stand-in.clock", manual, (*clock.Clock)(nil)),
	}
	reader := configtest.Reader(t, `{"org":{"create":{"enabled":true}}}`, modules...)

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	names := []string{config.ModuleName}
	for _, module := range modules {
		reg.Register(module)
		names = append(names, module.Name)
	}
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: names,
		Action: func(_ context.Context, reg *core.Registry) error {
			product, err := newProduct(reg)
			if err != nil {
				return err
			}
			f.product = product
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the module: %v", err)
	}
	body(t, f)
}

// TestCreateCountsIntoTheHourTheModuleClockNames checks that the hourly counter
// is keyed by the injected clock's hour.
func TestCreateCountsIntoTheHourTheModuleClockNames(t *testing.T) {
	manual := clocktest.New(time.Date(2031, time.November, 5, 10, 15, 0, 0, time.UTC))
	withProductClock(t, manual, func(t *testing.T, f *clockFixture) {
		ctx := context.Background()
		seeded := hourlyKey(unitAccount, manual.Now())
		if err := f.kv.Set(ctx, seeded, []byte("2"), 0); err != nil {
			t.Fatalf("seeding the hourly counter: %v", err)
		}
		got, err := f.product.hourlyCount(ctx, unitAccount)
		if err != nil {
			t.Fatalf("reading the hourly count: %v", err)
		}
		if got != 2 {
			t.Errorf("the hourly count is %d, want the seeded 2 under the manual clock's hour", got)
		}

		other := authn.AccountID("hourly-other")
		if attemptErr := f.product.recordAttempt(ctx, other); attemptErr != nil {
			t.Fatalf("recording an attempt: %v", attemptErr)
		}
		raw, present, err := f.kv.Get(ctx, hourlyKey(other, manual.Now()))
		if err != nil {
			t.Fatalf("reading the recorded attempt: %v", err)
		}
		if !present || string(raw) != "1" {
			t.Errorf("the attempt under the manual clock's hour is %q present=%t, want 1", raw, present)
		}
	})
}

// TestTheCreationLockCarriesTheModuleClockTime checks that the lock value
// records the injected clock's UTC time.
func TestTheCreationLockCarriesTheModuleClockTime(t *testing.T) {
	manual := clocktest.New(time.Date(2031, time.November, 5, 10, 15, 0, 0, time.UTC))
	withProductClock(t, manual, func(t *testing.T, f *clockFixture) {
		f.provisioner.block = make(chan struct{})
		f.kv.lockAttempts = make(chan struct{}, 1)
		ctx := authntest.Context(t, context.Background(), authntest.WithAccount(unitAccount))
		done := make(chan error, 1)
		go func() {
			_, err := f.product.handleCreate(ctx, createInput{
				Name: "acme-inc", DisplayName: "Acme", Description: "a description",
			})
			done <- err
		}()

		select {
		case <-f.kv.lockAttempts:
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("the creation never reached the lock")
		}
		raw, present, err := f.kv.Get(context.Background(), lockKeyOf(unitAccount))
		want := manual.Now().UTC().Format(time.RFC3339Nano)
		if err != nil {
			t.Fatalf("reading the lock value: %v", err)
		}
		if !present || string(raw) != want {
			t.Errorf("the lock value is %q present=%t, want the manual clock's %q", raw, present, want)
		}

		close(f.provisioner.block)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("the creation failed: %v", err)
			}
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("the creation did not finish after the provisioner was released")
		}
	})
}
