package helperwire

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/core/coretest"
)

type recordingWriter struct {
	buf    bytes.Buffer
	writes int
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.buf.Write(p)
}

func str(b []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...)
}

func signRequestBytes(key, data []byte, flags uint32) []byte {
	msg := append([]byte{13}, str(key)...)
	msg = append(msg, str(data)...)
	return binary.BigEndian.AppendUint32(msg, flags)
}

func sessionBindBytes(ext string, hostKey, sessionID, sig []byte, forwarding byte) []byte {
	msg := append([]byte{27}, str([]byte(ext))...)
	msg = append(msg, str(hostKey)...)
	msg = append(msg, str(sessionID)...)
	msg = append(msg, str(sig)...)
	return append(msg, forwarding)
}

// TestAgentFraming checks that messages written with WriteAgentMessage read back unchanged in
// order, including one of exactly the limit, with the length prefix in a single write.
func TestAgentFraming(t *testing.T) {
	const limit = 1024
	msgs := [][]byte{{AgentFailure}, signRequestBytes([]byte("key"), []byte("data"), 2), bytes.Repeat([]byte{0xAB}, limit)}

	var w recordingWriter
	for _, m := range msgs {
		before := w.writes
		if err := WriteAgentMessage(&w, m); err != nil {
			t.Fatalf("WriteAgentMessage: %v", err)
		}
		if w.writes != before+1 {
			t.Errorf("WriteAgentMessage made %d writes, want 1", w.writes-before)
		}
	}
	if got := w.buf.Bytes()[:5]; !bytes.Equal(got, []byte{0, 0, 0, 1, AgentFailure}) {
		t.Errorf("first frame = %v, want the big-endian length 1 and the type", got)
	}

	r := bytes.NewReader(w.buf.Bytes())
	for i, want := range msgs {
		got, err := ReadAgentMessage(r, limit)
		if err != nil {
			t.Fatalf("ReadAgentMessage #%d: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("message #%d = %v, want %v", i, got, want)
		}
	}
	if _, err := ReadAgentMessage(r, limit); !errors.Is(err, io.EOF) {
		t.Errorf("ReadAgentMessage at the end = %v, want io.EOF", err)
	}

	if MaxAgentMessage != 256*1024 {
		t.Errorf("MaxAgentMessage = %d, want %d", MaxAgentMessage, 256*1024)
	}
}

// TestAgentFramingRejects checks the errors of the framing functions: a zero or oversized length
// without reading the body, the two kinds of early end, reader and writer failures, and an empty
// message on write.
func TestAgentFramingRejects(t *testing.T) {
	frame := func(n uint32, body string) []byte {
		return append(binary.BigEndian.AppendUint32(nil, n), body...)
	}

	for name, tc := range map[string]struct {
		in    []byte
		limit int
	}{
		"zero length":        {frame(0, "abcdef"), 100},
		"one over the limit": {frame(101, string(make([]byte, 200))), 100},
		"maximal length":     {frame(0xFFFFFFFF, "abc"), MaxAgentMessage},
		"zero limit":         {frame(1, "a"), 0},
		"negative limit":     {frame(1, "a"), -1},
	} {
		t.Run(name, func(t *testing.T) {
			cr := &countingReader{r: bytes.NewReader(tc.in)}
			_, err := ReadAgentMessage(cr, tc.limit)
			wantMalformed(t, "ReadAgentMessage", err)
			if cr.n != 4 {
				t.Errorf("read %d bytes, want only the 4 of the length prefix", cr.n)
			}
		})
	}

	if got, err := ReadAgentMessage(bytes.NewReader(frame(100, string(make([]byte, 100)))), 100); err != nil || len(got) != 100 {
		t.Errorf("a message of exactly the limit = %d bytes, %v", len(got), err)
	}

	for name, in := range map[string][]byte{
		"one byte of the length":    {0},
		"three bytes of the length": {0, 0, 0},
		"no body":                   frame(5, ""),
		"partial body":              frame(5, "abc"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ReadAgentMessage(bytes.NewReader(in), 100)
			if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrMalformed) {
				t.Errorf("ReadAgentMessage = %v, want io.ErrUnexpectedEOF", err)
			}
		})
	}

	if _, err := ReadAgentMessage(bytes.NewReader(nil), 100); !errors.Is(err, io.EOF) {
		t.Errorf("ReadAgentMessage of nothing = %v, want io.EOF", err)
	}

	for name, r := range map[string]io.Reader{
		"in the length": &failingReader{prefix: "\x00", err: errBoom},
		"in the body":   &failingReader{prefix: "\x00\x00\x00\x05ab", err: errBoom},
	} {
		if _, err := ReadAgentMessage(r, 100); !errors.Is(err, errBoom) || errors.Is(err, ErrMalformed) {
			t.Errorf("a reader failing %s gave %v, want its error only", name, err)
		}
	}

	var w recordingWriter
	wantMalformed(t, "WriteAgentMessage of nil", WriteAgentMessage(&w, nil))
	wantMalformed(t, "WriteAgentMessage of an empty message", WriteAgentMessage(&w, []byte{}))
	if w.writes != 0 {
		t.Errorf("an empty message caused %d writes", w.writes)
	}
	if err := WriteAgentMessage(failingWriter{}, []byte{AgentSuccess}); !errors.Is(err, errBoom) || errors.Is(err, ErrMalformed) {
		t.Errorf("WriteAgentMessage with a failing writer = %v, want its error only", err)
	}
}

// TestParseSignRequest checks that a sign request parses into its key, data and flags and that
// another type, any truncation and extra bytes are rejected.
func TestParseSignRequest(t *testing.T) {
	valid := signRequestBytes([]byte("key-blob"), []byte("data to sign"), 6)
	got, err := ParseSignRequest(valid)
	if err != nil {
		t.Fatalf("ParseSignRequest: %v", err)
	}
	want := AgentSignReq{Key: []byte("key-blob"), Data: []byte("data to sign"), Flags: 6}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseSignRequest = %+v, want %+v", got, want)
	}
	valid[len(valid)-1] ^= 0xFF
	valid[10] ^= 0xFF
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the result aliases the message: %+v", got)
	}

	empty, err := ParseSignRequest(signRequestBytes(nil, nil, 0))
	if err != nil || len(empty.Key) != 0 || len(empty.Data) != 0 || empty.Flags != 0 {
		t.Errorf("ParseSignRequest of empty fields = %+v, %v", empty, err)
	}

	valid = signRequestBytes([]byte("key-blob"), []byte("data to sign"), 6)
	for i := range valid {
		if _, err = ParseSignRequest(valid[:i]); err == nil {
			t.Errorf("a message cut to %d of %d bytes was accepted", i, len(valid))
		} else {
			wantMalformed(t, "a truncated sign request", err)
		}
	}
	_, err = ParseSignRequest(append(bytes.Clone(valid), 0))
	wantMalformed(t, "a sign request with an extra byte", err)

	for _, typ := range []byte{0, AgentFailure, AgentRequestIdentities, AgentSignResponse, AgentExtension, 255} {
		other := bytes.Clone(valid)
		other[0] = typ
		_, err = ParseSignRequest(other)
		wantMalformed(t, "a message of another type", err)
	}

	overlong := append([]byte{AgentSignRequest}, binary.BigEndian.AppendUint32(nil, 0xFFFFFFFF)...)
	_, err = ParseSignRequest(append(overlong, "abc"...))
	wantMalformed(t, "a key longer than the message", err)
}

// TestParseSessionBind checks that a complete session-bind extension yields its host key and
// that every other extension, truncation, extra bytes and other type are reported as not ok.
func TestParseSessionBind(t *testing.T) {
	const ext = "session-bind@openssh.com"
	hostKey := []byte("host-public-key")
	valid := sessionBindBytes(ext, hostKey, []byte("session id"), []byte("signature"), 0)

	got, ok := ParseSessionBind(valid)
	if !ok || !bytes.Equal(got, hostKey) {
		t.Fatalf("ParseSessionBind = %q, %v, want %q, true", got, ok, hostKey)
	}
	if _, ok := ParseSessionBind(sessionBindBytes(ext, hostKey, []byte("s"), []byte("g"), 1)); !ok {
		t.Error("a session-bind with forwarding set was rejected")
	}
	aliased := bytes.Clone(valid)
	got, _ = ParseSessionBind(aliased)
	for i := range aliased {
		aliased[i] = 0
	}
	if !bytes.Equal(got, hostKey) {
		t.Errorf("the host key aliases the message: %q", got)
	}

	for name, msg := range map[string][]byte{
		"empty":                 {},
		"nil":                   nil,
		"other extension":       sessionBindBytes("other@openssh.com", hostKey, []byte("s"), []byte("g"), 0),
		"name with a suffix":    sessionBindBytes(ext+"x", hostKey, []byte("s"), []byte("g"), 0),
		"name cut short":        sessionBindBytes("session-bind@openssh.co", hostKey, []byte("s"), []byte("g"), 0),
		"name in other case":    sessionBindBytes("Session-Bind@openssh.com", hostKey, []byte("s"), []byte("g"), 0),
		"extra byte":            append(bytes.Clone(valid), 0),
		"sign request":          signRequestBytes(hostKey, []byte("data"), 0),
		"request identities":    {AgentRequestIdentities},
		"other type, same body": append([]byte{AgentSignRequest}, valid[1:]...),
	} {
		if got, ok := ParseSessionBind(msg); ok || got != nil {
			t.Errorf("%s: ParseSessionBind = %q, %v, want nil, false", name, got, ok)
		}
	}

	for i := range valid {
		if got, ok := ParseSessionBind(valid[:i]); ok || got != nil {
			t.Errorf("a message cut to %d of %d bytes: ParseSessionBind = %q, %v", i, len(valid), got, ok)
		}
	}
}

// TestAgentReplies checks the type constants and the exact bytes of the four reply builders.
func TestAgentReplies(t *testing.T) {
	for name, tc := range map[string]struct{ got, want int }{
		"AgentFailure":           {AgentFailure, 5},
		"AgentSuccess":           {AgentSuccess, 6},
		"AgentRequestIdentities": {AgentRequestIdentities, 11},
		"AgentIdentitiesAnswer":  {AgentIdentitiesAnswer, 12},
		"AgentSignRequest":       {AgentSignRequest, 13},
		"AgentSignResponse":      {AgentSignResponse, 14},
		"AgentExtension":         {AgentExtension, 27},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", name, tc.got, tc.want)
		}
	}

	for name, tc := range map[string]struct{ got, want []byte }{
		"Failure":            {Failure(), []byte{5}},
		"Success":            {Success(), []byte{6}},
		"SignResponse":       {SignResponse([]byte{1, 2, 3}), []byte{14, 0, 0, 0, 3, 1, 2, 3}},
		"SignResponse empty": {SignResponse(nil), []byte{14, 0, 0, 0, 0}},
		"IdentitiesAnswer 0": {IdentitiesAnswer(nil), []byte{12, 0, 0, 0, 0}},
		"IdentitiesAnswer 2": {
			IdentitiesAnswer([]AgentIdentity{{Blob: []byte{9, 8}, Comment: "ab"}, {Blob: []byte{7}}}),
			[]byte{12, 0, 0, 0, 2, 0, 0, 0, 2, 9, 8, 0, 0, 0, 2, 'a', 'b', 0, 0, 0, 1, 7, 0, 0, 0, 0},
		},
	} {
		if !bytes.Equal(tc.got, tc.want) {
			t.Errorf("%s = %v, want %v", name, tc.got, tc.want)
		}
	}
}

type agentFixture struct {
	signer ssh.Signer
	pub    ssh.PublicKey
	priv   ed25519.PrivateKey
}

func newAgentFixture(t *testing.T) agentFixture {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("NewSignerFromKey: %v", err)
	}
	return agentFixture{signer: signer, pub: signer.PublicKey(), priv: priv}
}

// agentPipe returns the two ends of a net.Pipe that are closed when the test ends and whose reads
// and writes fail at a deadline, so a peer that stops answering fails the test instead of hanging it.
func agentPipe(t *testing.T) (client, server net.Conn) {
	t.Helper()
	client, server = net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for _, conn := range []net.Conn{client, server} {
		if err := conn.SetDeadline(deadline); err != nil {
			t.Fatalf("SetDeadline: %v", err)
		}
	}
	return client, server
}

// serveAgent answers each message read from conn with handle until the connection closes and
// reports the first failure other than the close on the returned channel.
func serveAgent(conn net.Conn, handle func(msg []byte) []byte) <-chan error {
	done := make(chan error, 1)
	go func() {
		for {
			msg, err := ReadAgentMessage(conn, MaxAgentMessage)
			if err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
					err = nil
				}
				done <- err
				return
			}
			if err := WriteAgentMessage(conn, handle(msg)); err != nil {
				done <- err
				return
			}
		}
	}()
	return done
}

// TestAgentInteropWithClient checks that the x/crypto agent client understands a server built
// only from this package's functions and that its requests parse back to the values it sent.
func TestAgentInteropWithClient(t *testing.T) {
	first, second := newAgentFixture(t), newAgentFixture(t)
	data := []byte("data the client asks to sign")
	const flags = agent.SignatureFlagRsaSha256 | agent.SignatureFlagRsaSha512

	sig, err := first.signer.Sign(rand.Reader, data)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	var signReq AgentSignReq
	var signErr error
	var boundHostKey []byte
	var bound bool
	clientConn, serverConn := agentPipe(t)
	served := serveAgent(serverConn, func(msg []byte) []byte {
		switch msg[0] {
		case AgentRequestIdentities:
			return IdentitiesAnswer([]AgentIdentity{
				{Blob: first.pub.Marshal(), Comment: "first key"},
				{Blob: second.pub.Marshal()},
			})
		case AgentSignRequest:
			if signReq, signErr = ParseSignRequest(msg); signErr != nil {
				return Failure()
			}
			return SignResponse(ssh.Marshal(sig))
		case AgentExtension:
			if boundHostKey, bound = ParseSessionBind(msg); !bound {
				return Failure()
			}
			return Success()
		}
		return Failure()
	})
	client := agent.NewClient(clientConn)

	keys, err := client.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(keys) != 2 ||
		!bytes.Equal(keys[0].Blob, first.pub.Marshal()) || keys[0].Comment != "first key" ||
		!bytes.Equal(keys[1].Blob, second.pub.Marshal()) || keys[1].Comment != "" {
		t.Errorf("List = %+v, want the two keys of IdentitiesAnswer", keys)
	}

	got, err := client.SignWithFlags(first.pub, data, flags)
	if err != nil {
		t.Fatalf("SignWithFlags: %v", err)
	}
	if signErr != nil {
		t.Fatalf("ParseSignRequest: %v", signErr)
	}
	wantReq := AgentSignReq{Key: first.pub.Marshal(), Data: data, Flags: uint32(flags)}
	if !reflect.DeepEqual(signReq, wantReq) {
		t.Errorf("ParseSignRequest = %+v, want %+v", signReq, wantReq)
	}
	if got.Format != sig.Format || !bytes.Equal(got.Blob, sig.Blob) {
		t.Errorf("SignWithFlags = %+v, want the signature given to SignResponse", got)
	}
	if err = first.pub.Verify(data, got); err != nil {
		t.Errorf("the signature the client returned does not verify: %v", err)
	}

	host := newAgentFixture(t)
	hostSig, err := host.signer.Sign(rand.Reader, []byte("session identifier"))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	contents := ssh.Marshal(struct {
		HostKey      []byte
		SessionID    []byte
		Signature    []byte
		IsForwarding bool
	}{host.pub.Marshal(), []byte("session identifier"), ssh.Marshal(hostSig), true})
	reply, err := client.Extension("session-bind@openssh.com", contents)
	if err != nil {
		t.Fatalf("Extension: %v", err)
	}
	if !bound || !bytes.Equal(boundHostKey, host.pub.Marshal()) {
		t.Errorf("ParseSessionBind = %x, %v, want the host key the client sent", boundHostKey, bound)
	}
	if !bytes.Equal(reply, Success()) {
		t.Errorf("Extension reply = %v, want Success()", reply)
	}

	if _, err := client.SignWithFlags(second.pub, nil, 0); err != nil {
		t.Errorf("SignWithFlags with empty data: %v", err)
	}

	clientConn.Close()
	if err := <-served; err != nil {
		t.Errorf("server: %v", err)
	}
}

// TestAgentInteropWithKeyring checks that a keyring served by x/crypto's ServeAgent answers a
// request for its identities with the same bytes IdentitiesAnswer builds.
func TestAgentInteropWithKeyring(t *testing.T) {
	fixture := newAgentFixture(t)
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: fixture.priv, Comment: "ed25519 key"}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	clientConn, serverConn := agentPipe(t)
	served := make(chan error, 1)
	go func() { served <- agent.ServeAgent(keyring, serverConn) }()

	if err := WriteAgentMessage(clientConn, []byte{AgentRequestIdentities}); err != nil {
		t.Fatalf("WriteAgentMessage: %v", err)
	}
	got, err := ReadAgentMessage(clientConn, MaxAgentMessage)
	if err != nil {
		t.Fatalf("ReadAgentMessage: %v", err)
	}
	want := IdentitiesAnswer([]AgentIdentity{{Blob: fixture.pub.Marshal(), Comment: "ed25519 key"}})
	if !bytes.Equal(got, want) {
		t.Errorf("keyring answer = %x, want %x", got, want)
	}

	clientConn.Close()
	if err := <-served; err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("ServeAgent: %v", err)
	}
}
