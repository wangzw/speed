package manager

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/credential"
)

// The registered fields of the ssh-key kind.
const (
	sshKeyFieldPrivateKey = "private_key"
	sshKeyFieldPassphrase = "passphrase"
)

// sshKeySigner is the Signer of the built-in ssh-key kind: the credential
// holds a private key in the OpenSSH or PEM format, optionally protected by a
// passphrase, and the module signs with it. It keeps nothing between calls.
type sshKeySigner struct{}

func newSSHKeySigner(*manager) credential.Signer { return sshKeySigner{} }

// Check answers an error wrapping credential.ErrInvalidSpec when the fields
// carry no private key that decodes, with the passphrase when one is given,
// into a key the kind can sign with.
func (sshKeySigner) Check(_ context.Context, _ credential.Support, _ credential.Owner, fields map[string][]byte) error {
	_, err := sshKeyParse(fields)
	return err
}

// Available reports the credential usable when it carries a private key. It
// does not decode the key, so it pays no key derivation for a protected key.
func (sshKeySigner) Available(_ context.Context, _ credential.Support, state map[string][]byte) (credential.Reason, bool) {
	if len(state[sshKeyFieldPrivateKey]) == 0 {
		return credential.ReasonMissingField, false
	}
	return "", true
}

// Keys decodes the private key and returns its public key with an empty
// comment.
func (sshKeySigner) Keys(_ context.Context, _ credential.Support, state map[string][]byte) ([]credential.PublicKey, error) {
	signer, err := sshKeyParse(state)
	if err != nil {
		return nil, err
	}
	return []credential.PublicKey{{Blob: signer.PublicKey().Marshal()}}, nil
}

// Sign checks the flags, decodes the private key and signs r.Data with it. It
// answers an error wrapping credential.ErrUnknownKey when r.Key is not the
// public key of the credential. An RSA key signs with the algorithm the flags
// select; any other key ignores them.
func (sshKeySigner) Sign(_ context.Context, _ credential.Support, state map[string][]byte, r credential.SignRequest) ([]byte, error) {
	if err := signingCheckFlags(r.Flags); err != nil {
		return nil, err
	}
	signer, err := sshKeyParse(state)
	if err != nil {
		return nil, err
	}
	public := signer.PublicKey()
	if !bytes.Equal(public.Marshal(), r.Key) {
		return nil, fmt.Errorf("%w: the ssh-key credential holds no key %s", credential.ErrUnknownKey, signingFingerprint(r.Key))
	}
	var signature *ssh.Signature
	if public.Type() == ssh.KeyAlgoRSA {
		signature, err = signer.SignWithAlgorithm(rand.Reader, r.Data, sshKeyRSAAlgorithm(r.Flags))
	} else {
		signature, err = signer.Sign(rand.Reader, r.Data)
	}
	if err != nil {
		return nil, fmt.Errorf("credential.manager: the ssh-key %s could not sign", signingFingerprint(r.Key))
	}
	return ssh.Marshal(signature), nil
}

// sshKeyRSAAlgorithm returns the RSA signature algorithm flags select: the
// SHA-1 ssh-rsa for none, as the OpenSSH agent does.
func sshKeyRSAAlgorithm(flags uint32) string {
	switch agent.SignatureFlags(flags) {
	case agent.SignatureFlagRsaSha256:
		return ssh.KeyAlgoRSASHA256
	case agent.SignatureFlagRsaSha512:
		return ssh.KeyAlgoRSASHA512
	}
	return ssh.KeyAlgoRSA
}

// sshKeyParse decodes the private key of fields into a signer. Every failure
// wraps credential.ErrInvalidSpec and names only its category: the text of
// the x/crypto error is left out, so nothing of the key or the passphrase can
// reach it.
func sshKeyParse(fields map[string][]byte) (ssh.AlgorithmSigner, error) {
	pemBytes := fields[sshKeyFieldPrivateKey]
	if len(pemBytes) == 0 {
		return nil, fmt.Errorf("%w: ssh-key: %s is missing", credential.ErrInvalidSpec, sshKeyFieldPrivateKey)
	}
	var key any
	var err error
	passphrase := fields[sshKeyFieldPassphrase]
	if len(passphrase) > 0 {
		key, err = ssh.ParseRawPrivateKeyWithPassphrase(pemBytes, passphrase)
	} else {
		key, err = ssh.ParseRawPrivateKey(pemBytes)
	}
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		return nil, fmt.Errorf("%w: ssh-key: %s is passphrase protected and no %s is given",
			credential.ErrInvalidSpec, sshKeyFieldPrivateKey, sshKeyFieldPassphrase)
	case errors.Is(err, x509.IncorrectPasswordError):
		return nil, fmt.Errorf("%w: ssh-key: the %s does not decrypt %s",
			credential.ErrInvalidSpec, sshKeyFieldPassphrase, sshKeyFieldPrivateKey)
	case err != nil && len(passphrase) > 0:
		return nil, fmt.Errorf("%w: ssh-key: %s does not decode with the %s given",
			credential.ErrInvalidSpec, sshKeyFieldPrivateKey, sshKeyFieldPassphrase)
	case err != nil:
		return nil, fmt.Errorf("%w: ssh-key: %s is not a private key in the OpenSSH or PEM format",
			credential.ErrInvalidSpec, sshKeyFieldPrivateKey)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: ssh-key: %s holds a key of a type the kind cannot sign with",
			credential.ErrInvalidSpec, sshKeyFieldPrivateKey)
	}
	algorithmSigner, ok := signer.(ssh.AlgorithmSigner)
	if !ok {
		return nil, fmt.Errorf("%w: ssh-key: %s holds a key of a type the kind cannot sign with",
			credential.ErrInvalidSpec, sshKeyFieldPrivateKey)
	}
	return algorithmSigner, nil
}
