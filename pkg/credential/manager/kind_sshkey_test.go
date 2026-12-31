package manager

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

// The markers the ssh-key cases put into private material, so a case can tell
// that it leaked.
const (
	sshKeyTestComment    = "SSHKEY-PRIVATE-COMMENT-MARKER-7f3a2b"
	sshKeyTestPassphrase = "SSHKEY-PASSPHRASE-MARKER-41c8e0"
	sshKeyTestWrong      = "SSHKEY-WRONG-PASSPHRASE-MARKER-9e62d4"
	sshKeyTestGarbage    = "SSHKEY-GARBAGE-MARKER-c05d19"
)

// sshKeyTestCase is a private key as the fields of an ssh-key credential, with
// the public key it must yield.
type sshKeyTestCase struct {
	name   string
	fields map[string][]byte
	public ssh.PublicKey
}

// sshKeyTestSet is the key material the ssh-key cases share.
type sshKeyTestSet struct {
	// cases are an unprotected ed25519, RSA and ECDSA key in the OpenSSH
	// format, an RSA key in the PKCS #1 PEM format and an ed25519 key
	// protected by sshKeyTestPassphrase.
	cases []sshKeyTestCase
	// protected is the PEM text of the protected key.
	protected []byte
	// other is the public key of a key no case holds.
	other ssh.PublicKey
	// secrets are the byte strings that must never leave the signer: the
	// markers, every line of every PEM body and the raw ed25519 keys.
	secrets [][]byte
}

var sshKeyTestMaterial = sync.OnceValues(sshKeyTestGenerate)

func sshKeyTestGenerate() (*sshKeyTestSet, error) {
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	_, protectedKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	otherPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	set := &sshKeyTestSet{secrets: [][]byte{
		[]byte(sshKeyTestComment), []byte(sshKeyTestPassphrase), []byte(sshKeyTestWrong),
		[]byte(sshKeyTestGarbage), edKey, protectedKey,
	}}
	if set.other, err = ssh.NewPublicKey(otherPublic); err != nil {
		return nil, err
	}
	type entry struct {
		name       string
		key        crypto.Signer
		block      *pem.Block
		passphrase string
	}
	var entries []entry
	for _, k := range []struct {
		name string
		key  crypto.Signer
	}{{"ed25519", edKey}, {"rsa", rsaKey}, {"ecdsa", ecKey}} {
		block, marshalErr := ssh.MarshalPrivateKey(k.key, sshKeyTestComment)
		if marshalErr != nil {
			return nil, marshalErr
		}
		entries = append(entries, entry{name: k.name, key: k.key, block: block})
	}
	pkcs1 := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}
	entries = append(entries, entry{name: "rsa-pkcs1", key: rsaKey, block: pkcs1})
	protectedBlock, err := ssh.MarshalPrivateKeyWithPassphrase(protectedKey, sshKeyTestComment, []byte(sshKeyTestPassphrase))
	if err != nil {
		return nil, err
	}
	entries = append(entries, entry{
		name: "ed25519-protected", key: protectedKey, block: protectedBlock, passphrase: sshKeyTestPassphrase,
	})
	for _, en := range entries {
		if err = set.add(en.name, en.key, en.block, en.passphrase); err != nil {
			return nil, err
		}
	}
	return set, nil
}

// add appends the case of key, encoded as block and protected by passphrase
// when it is not empty, and records the lines of its PEM body as secrets.
func (s *sshKeyTestSet) add(name string, key crypto.Signer, block *pem.Block, passphrase string) error {
	public, err := ssh.NewPublicKey(key.Public())
	if err != nil {
		return err
	}
	text := pem.EncodeToMemory(block)
	fields := map[string][]byte{sshKeyFieldPrivateKey: text}
	if passphrase != "" {
		fields[sshKeyFieldPassphrase] = []byte(passphrase)
		s.protected = text
	}
	s.cases = append(s.cases, sshKeyTestCase{name: name, fields: fields, public: public})
	for line := range strings.Lines(string(text)) {
		if line = strings.TrimSpace(line); len(line) >= 16 && !strings.HasPrefix(line, "-----") {
			s.secrets = append(s.secrets, []byte(line))
		}
	}
	return nil
}

// sshKeyTestKeys returns the shared key material.
func sshKeyTestKeys(t *testing.T) *sshKeyTestSet {
	t.Helper()
	set, err := sshKeyTestMaterial()
	if err != nil {
		t.Fatalf("generating the test keys: %v", err)
	}
	return set
}

// leaks returns the secrets b carries.
func (s *sshKeyTestSet) leaks(b []byte) []string {
	var found []string
	for _, secret := range s.secrets {
		if bytes.Contains(b, secret) {
			found = append(found, fmt.Sprintf("%.24q", secret))
		}
	}
	return found
}

// checkNoLeak fails the case when what carries a secret.
func (s *sshKeyTestSet) checkNoLeak(t *testing.T, what string, b []byte) {
	t.Helper()
	if found := s.leaks(b); len(found) > 0 {
		t.Errorf("%s carries private material %v", what, found)
	}
}

// checkErrorText fails the case when err carries a secret or the text of an
// x/crypto or x509 error.
func (s *sshKeyTestSet) checkErrorText(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	s.checkNoLeak(t, "the error", []byte(err.Error()))
	if strings.Contains(err.Error(), "ssh: ") || strings.Contains(err.Error(), "x509: ") {
		t.Errorf("the error %q carries the text of a library error", err)
	}
}

// sshKeyTestVerify unpacks a signature Sign returned and verifies it over
// data with public. It returns the signature's format.
func sshKeyTestVerify(t *testing.T, public ssh.PublicKey, data, out []byte) string {
	t.Helper()
	var signature ssh.Signature
	if err := ssh.Unmarshal(out, &signature); err != nil {
		t.Fatalf("unpacking the signature: %v", err)
	}
	if err := public.Verify(data, &signature); err != nil {
		t.Errorf("the %s signature does not verify: %v", signature.Format, err)
	}
	return signature.Format
}

// TestSSHKeyCheckAcceptsKeys checks that Check accepts unprotected ed25519,
// RSA and ECDSA keys in the OpenSSH and PEM formats and a protected key with
// its passphrase.
func TestSSHKeyCheckAcceptsKeys(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	for _, c := range set.cases {
		t.Run(c.name, func(t *testing.T) {
			if err := signer.Check(t.Context(), credential.Support{}, credential.Owner{}, c.fields); err != nil {
				t.Errorf("Check: %v", err)
			}
		})
	}
}

// TestSSHKeyCheckRejectsBadKey checks that Check answers ErrInvalidSpec for a
// missing private key and content that is no private key, with no secret or
// library error text in the error.
func TestSSHKeyCheckRejectsBadKey(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	garbageBody := []byte("garbage " + sshKeyTestGarbage)
	for _, c := range []struct {
		name   string
		fields map[string][]byte
	}{
		{"no fields", nil},
		{"empty private_key", map[string][]byte{sshKeyFieldPrivateKey: {}}},
		{"only a passphrase", map[string][]byte{sshKeyFieldPassphrase: []byte(sshKeyTestPassphrase)}},
		{"garbage", map[string][]byte{sshKeyFieldPrivateKey: []byte("not a key " + sshKeyTestGarbage)}},
		{"unsupported block", map[string][]byte{
			sshKeyFieldPrivateKey: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: garbageBody}),
		}},
		{"corrupt OpenSSH key", map[string][]byte{
			sshKeyFieldPrivateKey: pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: garbageBody}),
		}},
		{"corrupt PKCS #1 key", map[string][]byte{
			sshKeyFieldPrivateKey: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: garbageBody}),
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := signer.Check(t.Context(), credential.Support{}, credential.Owner{}, c.fields)
			if !errors.Is(err, credential.ErrInvalidSpec) {
				t.Fatalf("Check = %v, want ErrInvalidSpec", err)
			}
			set.checkErrorText(t, err)
		})
	}
}

// TestSSHKeyPassphrase checks that a protected key is accepted, listed and
// signs with its passphrase, and is refused with ErrInvalidSpec without one
// or with a wrong one.
func TestSSHKeyPassphrase(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	protected := set.cases[len(set.cases)-1]
	ctx := t.Context()

	if err := signer.Check(ctx, credential.Support{}, credential.Owner{}, protected.fields); err != nil {
		t.Fatalf("Check with the passphrase: %v", err)
	}
	keys, err := signer.Keys(ctx, credential.Support{}, protected.fields)
	if err != nil || len(keys) != 1 || !bytes.Equal(keys[0].Blob, protected.public.Marshal()) {
		t.Fatalf("Keys with the passphrase = %+v, %v; want the public key", keys, err)
	}
	data := []byte("data to sign")
	out, err := signer.Sign(ctx, credential.Support{}, protected.fields, credential.SignRequest{Key: keys[0].Blob, Data: data})
	if err != nil {
		t.Fatalf("Sign with the passphrase: %v", err)
	}
	sshKeyTestVerify(t, protected.public, data, out)

	for _, c := range []struct {
		name   string
		fields map[string][]byte
	}{
		{"no passphrase", map[string][]byte{sshKeyFieldPrivateKey: set.protected}},
		{"empty passphrase", map[string][]byte{sshKeyFieldPrivateKey: set.protected, sshKeyFieldPassphrase: {}}},
		{"wrong passphrase", map[string][]byte{
			sshKeyFieldPrivateKey: set.protected, sshKeyFieldPassphrase: []byte(sshKeyTestWrong),
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := signer.Check(ctx, credential.Support{}, credential.Owner{}, c.fields)
			if !errors.Is(err, credential.ErrInvalidSpec) {
				t.Fatalf("Check = %v, want ErrInvalidSpec", err)
			}
			set.checkErrorText(t, err)
			_, err = signer.Keys(ctx, credential.Support{}, c.fields)
			if !errors.Is(err, credential.ErrInvalidSpec) {
				t.Errorf("Keys = %v, want ErrInvalidSpec", err)
			}
			set.checkErrorText(t, err)
			_, err = signer.Sign(ctx, credential.Support{}, c.fields, credential.SignRequest{Key: keys[0].Blob, Data: data})
			if !errors.Is(err, credential.ErrInvalidSpec) {
				t.Errorf("Sign = %v, want ErrInvalidSpec", err)
			}
			set.checkErrorText(t, err)
		})
	}
}

// TestSSHKeyAvailableReadsFieldsOnly checks that Available judges by the
// presence of the private key alone, without decoding it.
func TestSSHKeyAvailableReadsFieldsOnly(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	for _, c := range []struct {
		name   string
		state  map[string][]byte
		reason credential.Reason
		usable bool
	}{
		{"undecodable key", map[string][]byte{sshKeyFieldPrivateKey: []byte("never a key " + sshKeyTestGarbage)}, "", true},
		{"protected key without its passphrase", map[string][]byte{sshKeyFieldPrivateKey: set.protected}, "", true},
		{"no fields", nil, credential.ReasonMissingField, false},
		{"empty private_key", map[string][]byte{sshKeyFieldPrivateKey: {}}, credential.ReasonMissingField, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			reason, usable := signer.Available(t.Context(), credential.Support{}, c.state)
			if reason != c.reason || usable != c.usable {
				t.Errorf("Available = (%q, %v), want (%q, %v)", reason, usable, c.reason, c.usable)
			}
		})
	}
}

// TestSSHKeyKeys checks that Keys returns the one public key of the private
// key, with an empty comment.
func TestSSHKeyKeys(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	for _, c := range set.cases {
		t.Run(c.name, func(t *testing.T) {
			keys, err := signer.Keys(t.Context(), credential.Support{}, c.fields)
			if err != nil {
				t.Fatalf("Keys: %v", err)
			}
			if len(keys) != 1 {
				t.Fatalf("Keys returned %d keys, want one", len(keys))
			}
			if !bytes.Equal(keys[0].Blob, c.public.Marshal()) {
				t.Errorf("Keys returned %s, want %s", signingFingerprint(keys[0].Blob), ssh.FingerprintSHA256(c.public))
			}
			if keys[0].Comment != "" {
				t.Errorf("Keys returned the comment %q, want none", keys[0].Comment)
			}
		})
	}
}

// TestSSHKeySignVerifies checks that every key signs with the algorithm the
// flags select for RSA, ignores the flags otherwise, and leaves the state
// unchanged.
func TestSSHKeySignVerifies(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	data := []byte("data to sign")
	rsaFormats := map[uint32]string{0: ssh.KeyAlgoRSA, 2: ssh.KeyAlgoRSASHA256, 4: ssh.KeyAlgoRSASHA512}
	for _, c := range set.cases {
		for _, flags := range []uint32{0, 2, 4} {
			t.Run(fmt.Sprintf("%s/flags=%d", c.name, flags), func(t *testing.T) {
				state := cloneBytesMap(c.fields)
				out, err := signer.Sign(t.Context(), credential.Support{}, state,
					credential.SignRequest{Key: c.public.Marshal(), Data: data, Flags: flags})
				if err != nil {
					t.Fatalf("Sign: %v", err)
				}
				want := c.public.Type()
				if want == ssh.KeyAlgoRSA {
					want = rsaFormats[flags]
				}
				if got := sshKeyTestVerify(t, c.public, data, out); got != want {
					t.Errorf("the signature's format is %q, want %q", got, want)
				}
				if !maps.EqualFunc(state, c.fields, bytes.Equal) {
					t.Errorf("Sign changed the state")
				}
			})
		}
	}
}

// TestSSHKeyUnknownFlags checks that Sign refuses every flag value but 0, 2
// and 4 with an error that wraps no sentinel, before it decodes the key.
func TestSSHKeyUnknownFlags(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	rsaCase := set.cases[1]
	undecodable := map[string][]byte{sshKeyFieldPrivateKey: []byte("never a key " + sshKeyTestGarbage)}
	for _, flags := range []uint32{1, 3, 6, 8, 16, 0x80000000, 0xffffffff} {
		t.Run(fmt.Sprintf("flags=%#x", flags), func(t *testing.T) {
			for _, state := range []map[string][]byte{rsaCase.fields, undecodable} {
				out, err := signer.Sign(t.Context(), credential.Support{}, state,
					credential.SignRequest{Key: rsaCase.public.Marshal(), Data: []byte("data"), Flags: flags})
				if err == nil || out != nil {
					t.Fatalf("Sign = %x, %v; want an error and no signature", out, err)
				}
				if signingWrapsSentinel(err) {
					t.Errorf("Sign answered %v, which wraps a sentinel", err)
				}
				set.checkErrorText(t, err)
			}
		})
	}
}

// TestSSHKeyUnknownKey checks that Sign answers ErrUnknownKey for a public key
// that is not the credential's and leaves the state unchanged.
func TestSSHKeyUnknownKey(t *testing.T) {
	set := sshKeyTestKeys(t)
	signer := newSSHKeySigner(nil)
	edCase := set.cases[0]
	for _, c := range []struct {
		name string
		key  []byte
	}{
		{"another key", set.other.Marshal()},
		{"no key", nil},
		{"bytes that are no key", []byte("not a public key")},
	} {
		t.Run(c.name, func(t *testing.T) {
			state := cloneBytesMap(edCase.fields)
			out, err := signer.Sign(t.Context(), credential.Support{}, state, credential.SignRequest{Key: c.key, Data: []byte("data")})
			if !errors.Is(err, credential.ErrUnknownKey) || out != nil {
				t.Fatalf("Sign = %x, %v; want ErrUnknownKey and no signature", out, err)
			}
			set.checkErrorText(t, err)
			if !maps.EqualFunc(state, edCase.fields, bytes.Equal) {
				t.Errorf("Sign changed the state")
			}
		})
	}
}

// TestSSHKeyNeverLeaksPrivateKey checks, through the manager's Keys and Sign,
// that the private key and the passphrase reach neither an error, the
// manager's log nor what Keys and Sign return.
func TestSSHKeyNeverLeaksPrivateKey(t *testing.T) {
	set := sshKeyTestKeys(t)
	protected := set.cases[len(set.cases)-1]
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withRealConstructors("newSSHKeySigner"), withKinds(core.Resource[credential.Kind]{
			Module: testKindsModule,
			Value: credential.Kind{
				Name: kindSSHKey, Form: credential.FormSigning,
				Inputs: []string{sshKeyFieldPrivateKey}, OptionalInputs: []string{sshKeyFieldPassphrase},
			},
		}))
		logs := &signingLogBuffer{}
		tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		f := &signingFixture{tm: tm, ctx: tm.enter(t, signingTestTenant), logs: logs}
		seed := func(alias, id string, fields map[string][]byte) {
			encoded, err := encodeObject("fields", fields)
			if err != nil {
				t.Fatalf("encoding fields: %v", err)
			}
			f.seedCredential(t, signingTestTenant, id, kindSSHKey, credential.FormSigning,
				func(row *credentialRow) { row.Fields = encoded })
			f.seedUse(t, signingTestTenant, alias, id, nil)
		}
		seed("git", "k1", protected.fields)
		seed("broken", "k2", map[string][]byte{
			sshKeyFieldPrivateKey: set.protected, sshKeyFieldPassphrase: []byte(sshKeyTestWrong),
		})
		var errs []error
		check := func(what string, b []byte, err error) {
			set.checkNoLeak(t, what, b)
			if err != nil {
				errs = append(errs, err)
				set.checkErrorText(t, err)
			}
		}

		keys, err := tm.m.Keys(f.ctx, signingTestHolder, "git")
		if err != nil || len(keys) != 1 || !bytes.Equal(keys[0].Blob, protected.public.Marshal()) {
			t.Fatalf("Keys = %+v, %v; want the public key", keys, err)
		}
		check("the key Keys returned", slices.Concat(keys[0].Blob, []byte(keys[0].Comment)), nil)

		data := []byte("data to sign")
		out, err := tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: keys[0].Blob, Data: data})
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		sshKeyTestVerify(t, protected.public, data, out)
		check("the signature", out, nil)

		_, err = tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: keys[0].Blob, Data: data, Flags: 3})
		if err == nil {
			t.Errorf("Sign with flags 3 succeeded, want an error")
		}
		check("the result of Sign with flags 3", nil, err)
		_, err = tm.m.Sign(f.ctx, signingTestHolder, "git", credential.SignRequest{Key: set.other.Marshal(), Data: data})
		if !errors.Is(err, credential.ErrUnknownKey) {
			t.Errorf("Sign with another key = %v, want ErrUnknownKey", err)
		}
		check("the result of Sign with another key", nil, err)
		_, err = tm.m.Keys(f.ctx, signingTestHolder, "broken")
		if !errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("Keys of a key the passphrase does not decrypt = %v, want ErrInvalidSpec", err)
		}
		check("the result of Keys of the broken key", nil, err)
		_, err = tm.m.Sign(f.ctx, signingTestHolder, "broken", credential.SignRequest{Key: keys[0].Blob, Data: data})
		if !errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("Sign with a key the passphrase does not decrypt = %v, want ErrInvalidSpec", err)
		}
		check("the result of Sign with the broken key", nil, err)

		if len(errs) != 4 {
			t.Errorf("%d calls failed, want 4", len(errs))
		}
		set.checkNoLeak(t, "the manager's log", []byte(logs.String()))
	})
}
