package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	sbx "github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

var _ delivery.Carrier = (*product)(nil)

// carrierDeliverySentinels are the delivery sentinels a carrier answer may
// carry; carrierClassify answers at most one of the three carrier ones.
var carrierDeliverySentinels = []error{
	delivery.ErrInvalidPlan,
	delivery.ErrUnsupported,
	delivery.ErrNotFound,
	delivery.ErrNotRunning,
	delivery.ErrBusy,
	delivery.ErrGone,
}

// carrierClassCases are the four sandbox sentinels with the delivery sentinel
// each is classified as.
var carrierClassCases = []struct {
	name string
	in   error
	want error
}{
	{"state conflict", sbx.ErrStateConflict, delivery.ErrNotRunning},
	{"sandbox busy", sbx.ErrSandboxBusy, delivery.ErrBusy},
	{"runtime unavailable", sbx.ErrRuntimeUnavailable, delivery.ErrBusy},
	{"sandbox not found", sbx.ErrSandboxNotFound, delivery.ErrGone},
}

// carrierOtherErrors are errors the carrier must pass on without a delivery
// sentinel.
var carrierOtherErrors = []error{
	sbx.ErrInvalidRequest,
	sbx.ErrSupervisorUnavailable,
	sbx.ErrFileNotFound,
	errors.New("an unclassified failure"),
}

// carrierCheckClass checks that err wraps want and in and no other delivery
// sentinel, and names the sandbox id.
func carrierCheckClass(t *testing.T, err, in, want error, id string) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want an error")
	}
	if !errors.Is(err, want) || !errors.Is(err, in) {
		t.Errorf("error = %v, want it to wrap both %v and %v", err, want, in)
	}
	for _, s := range carrierDeliverySentinels {
		if !errors.Is(s, want) && errors.Is(err, s) {
			t.Errorf("error = %v, wraps %v too", err, s)
		}
	}
	if !strings.Contains(err.Error(), id) {
		t.Errorf("error = %q, want it to name the sandbox %q", err, id)
	}
}

// carrierCheckOther checks that err wraps in and no delivery sentinel.
func carrierCheckOther(t *testing.T, err, in error, id string) {
	t.Helper()
	if !errors.Is(err, in) {
		t.Fatalf("error = %v, want it to wrap %v", err, in)
	}
	for _, s := range carrierDeliverySentinels {
		if errors.Is(err, s) {
			t.Errorf("error = %v for %v wraps %v", err, in, s)
		}
	}
	if !strings.Contains(err.Error(), id) {
		t.Errorf("error = %q, want it to name the sandbox %q", err, id)
	}
}

// carrierCtx is a context in tenant t1, the tenant of carrierRef.
func carrierCtx(t *testing.T) context.Context {
	t.Helper()
	return withTestTenant(t.Context(), "t1")
}

var carrierRef = credential.DirRef{Tenant: "t1", Credential: "c1", Path: "/srv/dirs/t1/c1"}

// TestKind checks the carrier answers the kind of a sandbox environment.
func TestKind(t *testing.T) {
	if got := newTestProduct(t).p.Kind(); got != "sandbox" {
		t.Errorf("Kind() = %q, want sandbox", got)
	}
}

// TestStat checks the four facts Stat answers for a running and a suspended
// sandbox, and that it reads the sandbox once through Get.
func TestStat(t *testing.T) {
	cases := []struct {
		name string
		sb   sbx.Sandbox
		want delivery.CarrierInfo
	}{
		{"running", sbx.Sandbox{State: sbx.StateRunning, Arch: "arm64", Calls: true}, delivery.CarrierInfo{Running: true, Arch: "arm64", Helper: true}},
		{"running without calls", sbx.Sandbox{State: sbx.StateRunning, Arch: "amd64"}, delivery.CarrierInfo{Running: true, Arch: "amd64"}},
		{"suspended", sbx.Sandbox{State: sbx.StateSuspended, Arch: "amd64", Calls: true}, delivery.CarrierInfo{Arch: "amd64", Helper: true}},
		{"architecture not known", sbx.Sandbox{State: sbx.StateRunning, Calls: true}, delivery.CarrierInfo{Running: true, Helper: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rig := newTestProduct(t)
			rig.sandboxes.getFn = func(context.Context, string) (sbx.Sandbox, error) { return c.sb, nil }
			got, err := rig.p.Stat(carrierCtx(t), "sb-1")
			if err != nil {
				t.Fatalf("Stat = %v", err)
			}
			if got != c.want {
				t.Errorf("Stat = %+v, want %+v", got, c.want)
			}
			if calls := rig.sandboxes.getCalls.all(); len(calls) != 1 || calls[0].ID != "sb-1" {
				t.Errorf("Get calls = %+v, want one for sb-1", calls)
			}
			if rig.sandboxes.callCount() != 1 {
				t.Errorf("sandbox calls = %d, want 1", rig.sandboxes.callCount())
			}
		})
	}
}

// TestStatClassifiesErrors checks the four sandbox sentinels Stat classifies.
func TestStatClassifiesErrors(t *testing.T) {
	for _, c := range carrierClassCases {
		t.Run(c.name, func(t *testing.T) {
			rig := newTestProduct(t)
			rig.sandboxes.getFn = func(context.Context, string) (sbx.Sandbox, error) {
				return sbx.Sandbox{}, fmt.Errorf("get: %w", c.in)
			}
			_, err := rig.p.Stat(carrierCtx(t), "sb-1")
			carrierCheckClass(t, err, c.in, c.want, "sb-1")
		})
	}
}

// TestWriteFilePassesModeAndParents checks the path, content, length, mode and
// Parents option WriteFile hands the sandbox, and that a zero mode is not
// replaced by a default.
func TestWriteFilePassesModeAndParents(t *testing.T) {
	for _, mode := range []fs.FileMode{0o600, 0o755, 0} {
		t.Run(mode.String(), func(t *testing.T) {
			rig := newTestProduct(t)
			ctx := carrierCtx(t)
			if err := rig.p.WriteFile(ctx, "sb-1", "/home/u/.config/tool/token", mode, []byte("0123456789")); err != nil {
				t.Fatalf("WriteFile = %v", err)
			}
			calls := rig.sandboxes.writeFileCalls.all()
			if len(calls) != 1 {
				t.Fatalf("WriteFile calls = %d, want 1", len(calls))
			}
			c := calls[0]
			if c.ID != "sb-1" || c.Path != "/home/u/.config/tool/token" || string(c.Content) != "0123456789" || c.Size != 10 {
				t.Errorf("call = %q %q with %d bytes read and size %d, want sb-1, the path, the content and size 10", c.ID, c.Path, len(c.Content), c.Size)
			}
			if c.Opts != (sbx.WriteOptions{Mode: mode, Parents: true}) {
				t.Errorf("options = %+v, want mode %v with Parents", c.Opts, mode)
			}
			if c.Tenant != "t1" {
				t.Errorf("tenant of the call's context = %q, want t1", c.Tenant)
			}
		})
	}
}

// TestWriteFileClassifiesErrors checks the four sandbox sentinels WriteFile
// classifies.
func TestWriteFileClassifiesErrors(t *testing.T) {
	for _, c := range carrierClassCases {
		t.Run(c.name, func(t *testing.T) {
			rig := newTestProduct(t)
			rig.sandboxes.writeFileFn = func(context.Context, string, string, io.Reader, int64, sbx.WriteOptions) error {
				return fmt.Errorf("write: %w", c.in)
			}
			err := rig.p.WriteFile(carrierCtx(t), "sb-1", "/f", 0o600, []byte("x"))
			carrierCheckClass(t, err, c.in, c.want, "sb-1")
		})
	}
}

// TestRemoveFile checks the sandbox and path RemoveFile hands the sandbox and
// that success passes through.
func TestRemoveFile(t *testing.T) {
	rig := newTestProduct(t)
	if err := rig.p.RemoveFile(carrierCtx(t), "sb-1", "/home/u/token"); err != nil {
		t.Fatalf("RemoveFile = %v", err)
	}
	calls := rig.sandboxes.removeFileCalls.all()
	if len(calls) != 1 || calls[0].ID != "sb-1" || calls[0].Path != "/home/u/token" || calls[0].Tenant != "t1" {
		t.Errorf("RemoveFile calls = %+v, want one for sb-1 /home/u/token in t1", calls)
	}
	if rig.sandboxes.callCount() != 1 {
		t.Errorf("sandbox calls = %d, want 1", rig.sandboxes.callCount())
	}
}

// TestRemoveFileClassifiesErrors checks the four sandbox sentinels RemoveFile
// classifies.
func TestRemoveFileClassifiesErrors(t *testing.T) {
	for _, c := range carrierClassCases {
		t.Run(c.name, func(t *testing.T) {
			rig := newTestProduct(t)
			rig.sandboxes.removeFileFn = func(context.Context, string, string) error {
				return fmt.Errorf("remove: %w", c.in)
			}
			err := rig.p.RemoveFile(carrierCtx(t), "sb-1", "/f")
			carrierCheckClass(t, err, c.in, c.want, "sb-1")
		})
	}
}

// TestDeclareDir checks the four fields of the mount DeclareDir answers and
// that it asks the sandbox nothing.
func TestDeclareDir(t *testing.T) {
	rig := newTestProduct(t)
	got, err := rig.p.DeclareDir(carrierCtx(t), carrierRef, "/home/u/.config/tool")
	if err != nil {
		t.Fatalf("DeclareDir = %v", err)
	}
	want := sbx.Mount{Source: testMountSource, SubPath: "t1/c1", Target: "/home/u/.config/tool", ReadOnly: false}
	if got != want {
		t.Errorf("DeclareDir = %#v, want %#v", got, want)
	}
	if rig.sandboxes.callCount() != 0 {
		t.Errorf("sandbox calls = %d, want 0", rig.sandboxes.callCount())
	}
}

// TestDeclareDirWithoutMountSource checks that DeclareDir answers
// delivery.ErrUnsupported and no mount when no mount source is configured.
func TestDeclareDirWithoutMountSource(t *testing.T) {
	rig := newTestProduct(t, withoutMountSource())
	got, err := rig.p.DeclareDir(carrierCtx(t), carrierRef, "/home/u/.config/tool")
	if !errors.Is(err, delivery.ErrUnsupported) {
		t.Errorf("DeclareDir error = %v, want delivery.ErrUnsupported", err)
	}
	if got != nil {
		t.Errorf("DeclareDir = %#v, want no mount", got)
	}
}

// TestDeclareDirRejectsOtherTenant checks that DeclareDir answers an error and
// no mount when the context belongs to another tenant or to none.
func TestDeclareDirRejectsOtherTenant(t *testing.T) {
	for name, ctx := range map[string]context.Context{
		"other tenant": withTestTenant(t.Context(), "t2"),
		"no tenant":    t.Context(),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := newTestProduct(t).p.DeclareDir(ctx, carrierRef, "/home/u/.config/tool")
			if err == nil {
				t.Fatal("DeclareDir = nil, want an error")
			}
			if got != nil {
				t.Errorf("DeclareDir = %#v, want no mount", got)
			}
			for _, s := range carrierDeliverySentinels {
				if errors.Is(err, s) {
					t.Errorf("DeclareDir error wraps %v", s)
				}
			}
		})
	}
}

// TestDeclareDirRejectsBadRef checks that DeclareDir answers an error and no
// mount for a reference whose tenant or credential is not a path element.
func TestDeclareDirRejectsBadRef(t *testing.T) {
	for _, ref := range []credential.DirRef{
		{Tenant: "t1", Credential: ""},
		{Tenant: "t1", Credential: ".."},
		{Tenant: "t1", Credential: "a/b"},
		{Tenant: "a/b", Credential: "c1"},
		{Tenant: "..", Credential: "c1"},
	} {
		ctx := withTestTenant(t.Context(), tenant.ID(ref.Tenant))
		got, err := newTestProduct(t).p.DeclareDir(ctx, ref, "/d")
		if err == nil || got != nil {
			t.Errorf("DeclareDir(%+v) = %#v, %v, want an error and no mount", ref, got, err)
		}
		if err != nil && !strings.Contains(err.Error(), "single path element") {
			t.Errorf("DeclareDir(%+v) = %v, want the bad path element to be what it refuses", ref, err)
		}
	}
}

// TestCheckDir checks that CheckDir accepts the mount DeclareDir declares,
// however the sandbox wrote its target.
func TestCheckDir(t *testing.T) {
	good := sbx.Mount{Source: testMountSource, SubPath: "t1/c1", Target: "/a/b"}
	with := func(f func(*sbx.Mount)) sbx.Mount {
		m := good
		f(&m)
		return m
	}
	cases := []struct {
		name    string
		mounts  []sbx.Mount
		target  string
		wantErr bool
	}{
		{"same mount", []sbx.Mount{good}, "/a/b", false},
		{"among others", []sbx.Mount{{Source: "other", SubPath: "x", Target: "/x"}, good}, "/a/b", false},
		{"target with a double slash", []sbx.Mount{with(func(m *sbx.Mount) { m.Target = "/a//b" })}, "/a/b", false},
		{"target with a dot element", []sbx.Mount{with(func(m *sbx.Mount) { m.Target = "/a/./b" })}, "/a/b", false},
		{"sub path with a dot element", []sbx.Mount{with(func(m *sbx.Mount) { m.SubPath = "t1/./c1" })}, "/a/b", false},
		{"asked target with a double slash", []sbx.Mount{good}, "/a//b", false},
		{"other source", []sbx.Mount{with(func(m *sbx.Mount) { m.Source = "other" })}, "/a/b", true},
		{"other sub path", []sbx.Mount{with(func(m *sbx.Mount) { m.SubPath = "t1/c2" })}, "/a/b", true},
		{"other target", []sbx.Mount{with(func(m *sbx.Mount) { m.Target = "/a/c" })}, "/a/b", true},
		{"asked another target", []sbx.Mount{good}, "/a/c", true},
		{"read only", []sbx.Mount{with(func(m *sbx.Mount) { m.ReadOnly = true })}, "/a/b", true},
		{"no mounts", nil, "/a/b", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rig := newTestProduct(t)
			rig.sandboxes.getFn = func(context.Context, string) (sbx.Sandbox, error) {
				return sbx.Sandbox{State: sbx.StateSuspended, Mounts: c.mounts}, nil
			}
			err := rig.p.CheckDir(carrierCtx(t), "sb-1", carrierRef, c.target)
			if !c.wantErr {
				if err != nil {
					t.Fatalf("CheckDir = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, delivery.ErrUnsupported) {
				t.Fatalf("CheckDir = %v, want delivery.ErrUnsupported", err)
			}
			for _, s := range []error{delivery.ErrNotRunning, delivery.ErrBusy, delivery.ErrGone} {
				if errors.Is(err, s) {
					t.Errorf("CheckDir wraps %v", s)
				}
			}
		})
	}
}

// TestCheckDirWithoutMountSource checks that CheckDir answers
// delivery.ErrUnsupported without asking the sandbox when no mount source is
// configured.
func TestCheckDirWithoutMountSource(t *testing.T) {
	rig := newTestProduct(t, withoutMountSource())
	err := rig.p.CheckDir(carrierCtx(t), "sb-1", carrierRef, "/a/b")
	if !errors.Is(err, delivery.ErrUnsupported) {
		t.Errorf("CheckDir = %v, want delivery.ErrUnsupported", err)
	}
	if rig.sandboxes.callCount() != 0 {
		t.Errorf("sandbox calls = %d, want 0", rig.sandboxes.callCount())
	}
}

// TestCheckDirClassifiesErrors checks the four sandbox sentinels CheckDir
// classifies.
func TestCheckDirClassifiesErrors(t *testing.T) {
	for _, c := range carrierClassCases {
		t.Run(c.name, func(t *testing.T) {
			rig := newTestProduct(t)
			rig.sandboxes.getFn = func(context.Context, string) (sbx.Sandbox, error) {
				return sbx.Sandbox{}, fmt.Errorf("get: %w", c.in)
			}
			err := rig.p.CheckDir(carrierCtx(t), "sb-1", carrierRef, "/a/b")
			carrierCheckClass(t, err, c.in, c.want, "sb-1")
			if errors.Is(err, delivery.ErrUnsupported) {
				t.Errorf("CheckDir error wraps delivery.ErrUnsupported")
			}
		})
	}
}

// TestPlaceDirAndUnplaceDirDoNothing checks that PlaceDir and UnplaceDir
// answer nil, again when repeated, and ask the sandbox nothing.
func TestPlaceDirAndUnplaceDirDoNothing(t *testing.T) {
	rig := newTestProduct(t)
	ctx := carrierCtx(t)
	for range 2 {
		if err := rig.p.PlaceDir(ctx, "sb-1", carrierRef, "/a/b"); err != nil {
			t.Errorf("PlaceDir = %v", err)
		}
		if err := rig.p.UnplaceDir(ctx, "sb-1", "/a/b"); err != nil {
			t.Errorf("UnplaceDir = %v", err)
		}
	}
	if rig.sandboxes.callCount() != 0 {
		t.Errorf("sandbox calls = %d, want 0", rig.sandboxes.callCount())
	}
}

// TestSocketMethods checks that SocketAddress answers the helper's Socket as
// given, that PlaceSocket and RemoveSocket do nothing, and that none of them
// asks the sandbox anything.
func TestSocketMethods(t *testing.T) {
	rig := newTestProduct(t)
	ctx := carrierCtx(t)
	for _, helper := range []delivery.HelperTarget{
		{Path: "/.speed-scratch/helper", Protocol: "ssh-agent", Socket: "/.speed-scratch/agent.sock"},
		{Path: "/.speed-scratch/helper", Protocol: "ssh-agent", Socket: "relative//sock"},
		{Path: "/.speed-scratch/helper"},
	} {
		got, err := rig.p.SocketAddress(ctx, "sb-1", helper)
		if err != nil || got != helper.Socket {
			t.Errorf("SocketAddress(%+v) = %q, %v, want %q", helper, got, err, helper.Socket)
		}
		for range 2 {
			if err := rig.p.PlaceSocket(ctx, "sb-1", helper); err != nil {
				t.Errorf("PlaceSocket = %v", err)
			}
			if err := rig.p.RemoveSocket(ctx, "sb-1", helper); err != nil {
				t.Errorf("RemoveSocket = %v", err)
			}
		}
	}
	if rig.sandboxes.callCount() != 0 {
		t.Errorf("sandbox calls = %d, want 0", rig.sandboxes.callCount())
	}
}

// TestHelperChannel checks that HelperChannel answers the call channel of the
// credential service without asking the sandbox anything.
func TestHelperChannel(t *testing.T) {
	rig := newTestProduct(t)
	b, err := rig.p.HelperChannel(carrierCtx(t), "sb-1")
	if err != nil {
		t.Fatalf("HelperChannel = %v", err)
	}
	ch, err := helperwire.DecodeChannel(b)
	if err != nil {
		t.Fatalf("DecodeChannel(%q) = %v", b, err)
	}
	if ch != (helperwire.Channel{Kind: "call", Path: sbx.CallPath, Service: "credential"}) {
		t.Errorf("channel = %+v, want a call channel of %s for credential", ch, sbx.CallPath)
	}
	if rig.sandboxes.callCount() != 0 {
		t.Errorf("sandbox calls = %d, want 0", rig.sandboxes.callCount())
	}
}

// TestClassifyKeepsOtherErrors checks that an error other than the four
// classified sandbox sentinels comes back wrapped with the sandbox id and
// without any delivery sentinel, ErrGone included, from every method that
// asks the sandbox, and that no error stays no error.
func TestClassifyKeepsOtherErrors(t *testing.T) {
	if carrierClassify("stat", "sb-1", nil) != nil {
		t.Error("carrierClassify(nil) is an error")
	}
	methods := []struct {
		name  string
		setup func(*fakeSandboxes, error)
		call  func(*product) error
	}{
		{
			name: "Stat",
			setup: func(s *fakeSandboxes, err error) {
				s.getFn = func(context.Context, string) (sbx.Sandbox, error) { return sbx.Sandbox{}, err }
			},
			call: func(p *product) error {
				_, err := p.Stat(t.Context(), "sb-1")
				return err
			},
		},
		{
			name: "WriteFile",
			setup: func(s *fakeSandboxes, err error) {
				s.writeFileFn = func(context.Context, string, string, io.Reader, int64, sbx.WriteOptions) error { return err }
			},
			call: func(p *product) error { return p.WriteFile(t.Context(), "sb-1", "/f", 0o600, []byte("x")) },
		},
		{
			name: "RemoveFile",
			setup: func(s *fakeSandboxes, err error) {
				s.removeFileFn = func(context.Context, string, string) error { return err }
			},
			call: func(p *product) error { return p.RemoveFile(t.Context(), "sb-1", "/f") },
		},
		{
			name: "CheckDir",
			setup: func(s *fakeSandboxes, err error) {
				s.getFn = func(context.Context, string) (sbx.Sandbox, error) { return sbx.Sandbox{}, err }
			},
			call: func(p *product) error { return p.CheckDir(t.Context(), "sb-1", carrierRef, "/a") },
		},
	}
	for _, m := range methods {
		for _, in := range carrierOtherErrors {
			t.Run(m.name+"/"+in.Error(), func(t *testing.T) {
				rig := newTestProduct(t)
				m.setup(rig.sandboxes, fmt.Errorf("backend: %w", in))
				carrierCheckOther(t, m.call(rig.p), in, "sb-1")
			})
		}
	}
}
