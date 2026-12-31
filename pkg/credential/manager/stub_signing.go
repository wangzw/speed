package manager

import (
	"context"

	"github.com/vislake/speed/pkg/credential"
)

// stubSigner is the placeholder of both built-in signing kinds. It reports
// itself unavailable, so a credential of either kind is never offered.
type stubSigner struct{}

func newSSHKeySigner(*manager) credential.Signer { return stubSigner{} }

func newSSHAgentSigner(*manager) credential.Signer { return stubSigner{} }

func (stubSigner) Check(context.Context, credential.Support, credential.Owner, map[string][]byte) error {
	return errNotImplemented
}

func (stubSigner) Available(context.Context, credential.Support, map[string][]byte) (credential.Reason, bool) {
	return "", false
}

func (stubSigner) Keys(context.Context, credential.Support, map[string][]byte) ([]credential.PublicKey, error) {
	return nil, errNotImplemented
}

func (stubSigner) Sign(context.Context, credential.Support, map[string][]byte, credential.SignRequest) ([]byte, error) {
	return nil, errNotImplemented
}

func (m *manager) Keys(context.Context, credential.Holder, string) ([]credential.PublicKey, error) {
	return nil, errNotImplemented
}

func (m *manager) Sign(context.Context, credential.Holder, string, credential.SignRequest) ([]byte, error) {
	return nil, errNotImplemented
}
