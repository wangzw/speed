package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	sbx "github.com/vislake/speed/pkg/sandbox"
)

// Kind returns the carrier kind.
func (*product) Kind() string { return Kind }

// Stat reports the sandbox's state, architecture and whether it takes helper
// calls; it answers for a sandbox that is not running too.
func (p *product) Stat(ctx context.Context, id string) (delivery.CarrierInfo, error) {
	sb, err := p.sandboxes.Get(ctx, id)
	if err != nil {
		return delivery.CarrierInfo{}, carrierClassify("stat", id, err)
	}
	return delivery.CarrierInfo{
		Running: sb.State == sbx.StateRunning,
		Arch:    sb.Arch,
		Helper:  sb.Calls,
	}, nil
}

// WriteFile writes content at filePath, creating the missing parents. The mode
// goes to the sandbox as given.
func (p *product) WriteFile(ctx context.Context, id, filePath string, mode fs.FileMode, content []byte) error {
	err := p.sandboxes.WriteFile(ctx, id, filePath, bytes.NewReader(content), int64(len(content)),
		sbx.WriteOptions{Mode: mode, Parents: true})
	return carrierClassify("write file in", id, err)
}

// RemoveFile removes the file at filePath; one that is not there counts as
// removed.
func (p *product) RemoveFile(ctx context.Context, id, filePath string) error {
	return carrierClassify("remove file in", id, p.sandboxes.RemoveFile(ctx, id, filePath))
}

// DeclareDir answers the sbx.Mount that makes the directory of ref appear at
// target when the sandbox is created.
func (p *product) DeclareDir(ctx context.Context, ref credential.DirRef, target string) (any, error) {
	if p.mountSource == "" {
		return nil, fmt.Errorf("credential.sandbox: no mount source is configured: %w", delivery.ErrUnsupported)
	}
	if err := p.sameTenant(ctx, ref.Tenant); err != nil {
		return nil, err
	}
	sub, err := subPathOf(ref)
	if err != nil {
		return nil, err
	}
	return sbx.Mount{Source: p.mountSource, SubPath: sub, Target: target}, nil
}

// CheckDir answers nil when the sandbox already has the read-write mount that
// DeclareDir declares, and delivery.ErrUnsupported otherwise.
func (p *product) CheckDir(ctx context.Context, id string, ref credential.DirRef, target string) error {
	if p.mountSource == "" {
		return fmt.Errorf("credential.sandbox: no mount source is configured: %w", delivery.ErrUnsupported)
	}
	sub, err := subPathOf(ref)
	if err != nil {
		return err
	}
	sb, err := p.sandboxes.Get(ctx, id)
	if err != nil {
		return carrierClassify("check directory of", id, err)
	}
	for _, m := range sb.Mounts {
		if m.Source == p.mountSource && !m.ReadOnly &&
			path.Clean(m.SubPath) == path.Clean(sub) && path.Clean(m.Target) == path.Clean(target) {
			return nil
		}
	}
	return fmt.Errorf("credential.sandbox: sandbox %q has no read-write mount of %q at %q: %w", id, sub, target, delivery.ErrUnsupported)
}

// PlaceDir does nothing: the mount is made when the sandbox is created.
func (*product) PlaceDir(context.Context, string, credential.DirRef, string) error { return nil }

// UnplaceDir does nothing: the mount is made when the sandbox is created.
func (*product) UnplaceDir(context.Context, string, string) error { return nil }

// SocketAddress answers the helper's socket path as it is.
func (*product) SocketAddress(_ context.Context, _ string, helper delivery.HelperTarget) (string, error) {
	return helper.Socket, nil
}

// PlaceSocket does nothing: the helper's calls reach the signing entry through
// the sandbox's call path.
func (*product) PlaceSocket(context.Context, string, delivery.HelperTarget) error { return nil }

// RemoveSocket does nothing: no socket is made in the sandbox.
func (*product) RemoveSocket(context.Context, string, delivery.HelperTarget) error { return nil }

// HelperChannel answers the channel of the sandbox's call path.
func (*product) HelperChannel(context.Context, string) ([]byte, error) {
	return helperwire.EncodeChannel(helperwire.Channel{Kind: "call", Path: sbx.CallPath, Service: serviceName})
}
