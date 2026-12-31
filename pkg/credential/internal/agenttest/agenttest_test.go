package agenttest_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/internal/agenttest"
)

// agenttestSocketDir creates a short-named directory under TMPDIR for a socket
// and removes it when the test ends. The length check is New's own: it fails
// the test with the length of TMPDIR when the socket path would not fit.
func agenttestSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// agenttestDial connects an agent client to the socket and closes the
// connection when the test ends.
func agenttestDial(t *testing.T, socket string) agent.ExtendedAgent {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "unix", socket)
	if err != nil {
		t.Fatalf("dial the agent socket: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
		t.Fatalf("set the connection deadline: %v", err)
	}
	return agent.NewClient(conn)
}

// agenttestCaptureLog collects what the standard library logger writes until
// the test ends, then restores the logger and passes the text to the test log.
// Call it before agenttest.New so the agent has stopped by the time it is undone.
func agenttestCaptureLog(t *testing.T) func() string {
	t.Helper()
	var (
		mu  sync.Mutex
		buf bytes.Buffer
	)
	previous := log.Writer()
	log.SetOutput(agenttestWriterFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buf.Write(p)
	}))
	text := func() string {
		mu.Lock()
		defer mu.Unlock()
		return buf.String()
	}
	t.Cleanup(func() {
		log.SetOutput(previous)
		if s := text(); s != "" {
			t.Logf("captured agent log:\n%s", s)
		}
	})
	return text
}

type agenttestWriterFunc func(p []byte) (int, error)

func (f agenttestWriterFunc) Write(p []byte) (int, error) { return f(p) }

// agenttestFatalRecorder stands in for the test of a call that is expected to
// fail it: Fatalf records the message and ends the goroutine it runs on.
type agenttestFatalRecorder struct {
	testing.TB
	msg    string
	failed bool
}

func (r *agenttestFatalRecorder) Fatalf(format string, args ...any) {
	r.failed = true
	r.msg = strings.TrimSpace(fmt.Sprintf(format, args...))
	runtime.Goexit()
}

// agenttestRunFatal runs f against a recorder on its own goroutine and returns
// the recorder once f has returned or failed.
func agenttestRunFatal(t *testing.T, f func(tb testing.TB)) *agenttestFatalRecorder {
	t.Helper()
	rec := &agenttestFatalRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(rec)
	}()
	<-done
	return rec
}

func agenttestParse(t *testing.T, blob []byte) ssh.PublicKey {
	t.Helper()
	pub, err := ssh.ParsePublicKey(blob)
	if err != nil {
		t.Fatalf("parse a public key blob: %v", err)
	}
	return pub
}

func agenttestRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate an RSA key: %v", err)
	}
	return key
}

func agenttestEd25519Key(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate an ed25519 key: %v", err)
	}
	return key
}

func agenttestECDSAKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate an ECDSA key: %v", err)
	}
	return key
}

// TestServesKeyring checks that a client of the socket lists the loaded
// ed25519, RSA and ECDSA keys and gets signatures it can verify, for RSA under
// each of the flags 0, 2 and 4.
func TestServesKeyring(t *testing.T) {
	a := agenttest.New(t, agenttestSocketDir(t))
	edBlob := a.Add(t, agenttestEd25519Key(t))
	rsaBlob := a.Add(t, agenttestRSAKey(t))
	ecBlob := a.Add(t, agenttestECDSAKey(t))
	client := agenttestDial(t, a.Socket)

	listed, err := client.List()
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}
	formats := map[string]string{}
	for _, k := range listed {
		formats[string(k.Blob)] = k.Format
	}
	want := map[string]string{
		string(edBlob):  ssh.KeyAlgoED25519,
		string(rsaBlob): ssh.KeyAlgoRSA,
		string(ecBlob):  ssh.KeyAlgoECDSA256,
	}
	if len(listed) != len(want) {
		t.Fatalf("listed %d keys, want %d", len(listed), len(want))
	}
	for blob, format := range want {
		if formats[blob] != format {
			t.Errorf("key format of a loaded key = %q, want %q", formats[blob], format)
		}
	}

	data := []byte("data to sign")
	signs := []struct {
		name       string
		blob       []byte
		flags      agent.SignatureFlags
		wantFormat string
	}{
		{"ed25519", edBlob, 0, ssh.KeyAlgoED25519},
		{"ecdsa", ecBlob, 0, ssh.KeyAlgoECDSA256},
		{"rsa flags 0", rsaBlob, 0, ssh.KeyAlgoRSA},
		{"rsa flags 2", rsaBlob, agent.SignatureFlagRsaSha256, ssh.KeyAlgoRSASHA256},
		{"rsa flags 4", rsaBlob, agent.SignatureFlagRsaSha512, ssh.KeyAlgoRSASHA512},
	}
	for _, c := range signs {
		t.Run(c.name, func(t *testing.T) {
			pub := agenttestParse(t, c.blob)
			sig, err := client.SignWithFlags(pub, data, c.flags)
			if err != nil {
				t.Fatalf("sign: %v", err)
			}
			if sig.Format != c.wantFormat {
				t.Errorf("signature format = %q, want %q", sig.Format, c.wantFormat)
			}
			if err := pub.Verify(data, sig); err != nil {
				t.Errorf("verify the signature: %v", err)
			}
		})
	}
}

// TestRecordsSignRequests checks that Requests holds the public key and flags
// of every signing request in arrival order, failed ones included, holds none
// for key listing, and stays consistent under concurrent clients.
func TestRecordsSignRequests(t *testing.T) {
	captured := agenttestCaptureLog(t)
	a := agenttest.New(t, agenttestSocketDir(t))
	rsaBlob := a.Add(t, agenttestRSAKey(t))
	edBlob := a.Add(t, agenttestEd25519Key(t))
	rsaPub, edPub := agenttestParse(t, rsaBlob), agenttestParse(t, edBlob)
	client := agenttestDial(t, a.Socket)

	if _, err := client.List(); err != nil {
		t.Fatalf("list keys: %v", err)
	}
	if got := a.Requests(); len(got) != 0 {
		t.Fatalf("Requests after listing keys = %d entries, want none", len(got))
	}

	data := []byte("data to sign")
	if _, err := client.SignWithFlags(rsaPub, data, agent.SignatureFlagRsaSha256); err != nil {
		t.Fatalf("sign with flags 2: %v", err)
	}
	if _, err := client.SignWithFlags(edPub, data, 0); err != nil {
		t.Fatalf("sign with flags 0: %v", err)
	}
	if _, err := client.SignWithFlags(rsaPub, data, agent.SignatureFlagRsaSha512); err != nil {
		t.Fatalf("sign with flags 4: %v", err)
	}
	if _, err := client.Sign(edPub, data); err != nil {
		t.Fatalf("sign without flags: %v", err)
	}
	if _, err := client.SignWithFlags(rsaPub, data, 1); err == nil {
		t.Fatal("sign with the unsupported flags 1 succeeded")
	}
	if captured() == "" {
		t.Error("the keyring's log line for the failed signing did not reach the captured log")
	}

	want := []agenttest.SignCall{
		{Key: rsaBlob, Flags: 2},
		{Key: edBlob, Flags: 0},
		{Key: rsaBlob, Flags: 4},
		{Key: edBlob, Flags: 0},
		{Key: rsaBlob, Flags: 1},
	}
	assertCalls(t, a.Requests(), want)

	got := a.Requests()
	got[0].Flags = 99
	got[0].Key[0] ^= 0xff
	assertCalls(t, a.Requests(), want)

	const clients, perClient = 4, 5
	var wg sync.WaitGroup
	for range clients {
		c := agenttestDial(t, a.Socket)
		wg.Go(func() {
			for range perClient {
				if _, err := c.SignWithFlags(edPub, data, 0); err != nil {
					t.Errorf("concurrent sign: %v", err)
					return
				}
				_ = a.Requests()
			}
		})
	}
	wg.Wait()
	all := a.Requests()
	if len(all) != len(want)+clients*perClient {
		t.Fatalf("Requests after concurrent signing = %d entries, want %d", len(all), len(want)+clients*perClient)
	}
	assertCalls(t, all[:len(want)], want)
	for i, c := range all[len(want):] {
		if !bytes.Equal(c.Key, edBlob) || c.Flags != 0 {
			t.Errorf("concurrent request %d = {%x, %d}, want the ed25519 key with flags 0", i, c.Key, c.Flags)
		}
	}
}

func assertCalls(t *testing.T, got, want []agenttest.SignCall) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("Requests = %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i].Key, want[i].Key) || got[i].Flags != want[i].Flags {
			t.Errorf("Requests[%d] = {%x, %d}, want {%x, %d}", i, got[i].Key, got[i].Flags, want[i].Key, want[i].Flags)
		}
	}
}

// TestRemovesSocketOnCleanup checks that when the test that started an agent
// ends, its open connections are closed and its socket file is gone.
func TestRemovesSocketOnCleanup(t *testing.T) {
	dir := agenttestSocketDir(t)
	var (
		socket string
		conn   net.Conn
	)
	t.Run("agent", func(t *testing.T) {
		a := agenttest.New(t, dir)
		socket = a.Socket
		if _, err := os.Stat(socket); err != nil {
			t.Fatalf("the socket file does not exist while the agent runs: %v", err)
		}
		var err error
		conn, err = (&net.Dialer{}).DialContext(context.Background(), "unix", socket)
		if err != nil {
			t.Fatalf("dial the agent socket: %v", err)
		}
		if err := conn.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
			t.Fatalf("set the read deadline: %v", err)
		}
	})

	if _, err := os.Stat(socket); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat of the socket after cleanup: err = %v, want a not-exist error", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read the socket directory: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("the socket directory still has %d entries after cleanup", len(entries))
	}
	// A connection the agent had not yet accepted is reset by the kernel when
	// the listener closes, so ECONNRESET means closed just as EOF does.
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("read on a connection left open at cleanup: err = %v, want EOF or ECONNRESET", err)
	}
	if c, err := (&net.Dialer{}).DialContext(context.Background(), "unix", socket); err == nil {
		_ = c.Close()
		t.Error("the socket still accepts connections after cleanup")
	}
}

// TestRejectsOverlongSocketPath checks that New fails the test, naming the
// length of TMPDIR and the fix, when the socket path would exceed the limit.
func TestRejectsOverlongSocketPath(t *testing.T) {
	long := filepath.Join(agenttestSocketDir(t), strings.Repeat("d", 100))
	rec := agenttestRunFatal(t, func(tb testing.TB) { agenttest.New(tb, long) })
	if !rec.failed {
		t.Fatal("New accepted a socket path over the limit")
	}
	for _, want := range []string{
		"decision 25",
		"os.MkdirTemp",
		"TMPDIR is now " + strconv.Itoa(len(os.TempDir())) + " bytes",
	} {
		if !strings.Contains(rec.msg, want) {
			t.Errorf("failure message %q does not contain %q", rec.msg, want)
		}
	}
	if _, err := os.Stat(long); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("New touched the overlong path: stat err = %v", err)
	}
}

// TestAddRejectsUnsupportedKey checks that Add fails the test for a private
// key type other than ed25519, RSA and ECDSA.
func TestAddRejectsUnsupportedKey(t *testing.T) {
	a := agenttest.New(t, agenttestSocketDir(t))
	rec := agenttestRunFatal(t, func(tb testing.TB) { a.Add(tb, "not a key") })
	if !rec.failed || !strings.Contains(rec.msg, "unsupported private key type string") {
		t.Errorf("Add of a string: failed = %v, message %q", rec.failed, rec.msg)
	}
}
