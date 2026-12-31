package manager

import (
	"context"
	"net/http"

	"github.com/vislake/speed/pkg/credential"
)

type stubOAuthRenewer struct{}

func newOAuthRenewer(*manager) credential.Renewer { return stubOAuthRenewer{} }

func (stubOAuthRenewer) Renew(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
	return credential.Renewed{}, errNotImplemented
}

func (stubOAuthRenewer) Revoke(context.Context, credential.Support, map[string][]byte, map[string][]byte) error {
	return errNotImplemented
}

func (stubOAuthRenewer) Discard(context.Context, credential.Support, map[string][]byte, map[string][]byte) error {
	return errNotImplemented
}

func (stubOAuthRenewer) PerHolder() bool { return false }

// newProviderClients builds no client: every provider's client and the public
// one answer errNotImplemented.
func newProviderClients(config) (map[string]*http.Client, *http.Client) {
	return map[string]*http.Client{}, failingClient(errNotImplemented)
}

func (m *manager) Begin(context.Context, credential.AuthRequest) (credential.AuthSession, error) {
	return credential.AuthSession{}, errNotImplemented
}

func (m *manager) Complete(context.Context, credential.Owner, string, string) (credential.Credential, error) {
	return credential.Credential{}, errNotImplemented
}

func (m *manager) Poll(context.Context, string) (credential.AuthSession, error) {
	return credential.AuthSession{}, errNotImplemented
}

func (m *manager) Session(context.Context, string) (credential.AuthSession, error) {
	return credential.AuthSession{}, errNotImplemented
}

func (m *manager) Cancel(context.Context, string) error { return errNotImplemented }

func (m *manager) Providers(context.Context) ([]string, error) { return nil, errNotImplemented }
