package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

// serveTestPause is the pause between two attempts to reach the channel in the cases, short so
// that a retry costs no noticeable time.
const serveTestPause = time.Millisecond

// serveTestPath is the helper item's path the cases' conf files carry.
const serveTestPath = "/usr/local/bin/agent-helper"

// serveSocketLimit is the longest Socket a plan may give.
const serveSocketLimit = 100

// serveTestDir returns a new directory with a short name under TMPDIR, so that the sockets in it
// fit the limit of a unix socket path. It is removed when the case ends.
func serveTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sv")
	if err != nil {
		t.Fatalf("os.MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// serveCheckSocketLen fails the case when path is longer than a Socket may be.
func serveCheckSocketLen(t *testing.T, path string) {
	t.Helper()
	if len(path) > serveSocketLimit {
		t.Fatalf("the socket path %q is %d bytes, over the %d a Socket may hold: TMPDIR is %d bytes "+
			"long; point TMPDIR at a shorter directory", path, len(path), serveSocketLimit, len(os.TempDir()))
	}
}

// serveConf returns a conf whose channel is the unix socket "c" in dir and whose Socket is "a" in
// dir.
func serveConf(t *testing.T, dir, retryFor string) helperwire.Conf {
	t.Helper()
	c := helperwire.Conf{
		Path:     serveTestPath,
		Channel:  helperwire.Channel{Kind: "unix", Path: filepath.Join(dir, "c")},
		RetryFor: retryFor,
		Socket:   filepath.Join(dir, "a"),
	}
	serveCheckSocketLen(t, c.Channel.Path)
	serveCheckSocketLen(t, c.Socket)
	return c
}

// serveChannel is a stand-in for the platform behind a unix channel. It records every request.
type serveChannel struct {
	mu       sync.Mutex
	requests []helperwire.Request
}

// serveChannelAt listens on path and answers the request on each connection with answer, which
// is given the request's position among all the requests the channel has received.
func serveChannelAt(t *testing.T, path string, answer func(n int, q helperwire.Request) helperwire.Reply) *serveChannel {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen on the channel: %v", err)
	}
	c := &serveChannel{}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
				q, err := helperwire.DecodeRequest(conn)
				if err != nil {
					t.Errorf("the channel could not decode a request: %v", err)
					return
				}
				c.mu.Lock()
				n := len(c.requests)
				c.requests = append(c.requests, q)
				c.mu.Unlock()
				_ = helperwire.EncodeReply(conn, answer(n, q))
			})
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return c
}

// got returns a copy of the requests the channel has received.
func (c *serveChannel) got() []helperwire.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]helperwire.Request(nil), c.requests...)
}

// serveAnswer returns an answer that replies stdout with exit code 0 to every request.
func serveAnswer(stdout []byte) func(int, helperwire.Request) helperwire.Reply {
	return func(int, helperwire.Request) helperwire.Reply {
		return helperwire.Reply{Stdout: stdout}
	}
}

// serveRun is one serve run in its own goroutine.
type serveRun struct {
	cancel  context.CancelFunc
	done    chan int
	stderr  *bytes.Buffer
	stopped bool
	code    int
}

// serveStart writes conf to a conf file in dir and runs serveWith on it, returning once
// conf.Socket names a new socket that accepts connections. The case's cleanup stops the run and
// checks that it ended with 0 and wrote nothing to standard error.
func serveStart(t *testing.T, dir string, conf helperwire.Conf) *serveRun {
	t.Helper()
	confPath := filepath.Join(dir, "helper.conf")
	var b bytes.Buffer
	if err := helperwire.WriteConf(&b, conf); err != nil {
		t.Fatalf("helperwire.WriteConf: %v", err)
	}
	if err := os.WriteFile(confPath, b.Bytes(), 0o600); err != nil {
		t.Fatalf("write the conf file: %v", err)
	}
	before, beforeErr := os.Lstat(conf.Socket)

	ctx, cancel := context.WithCancel(context.Background())
	r := &serveRun{cancel: cancel, done: make(chan int, 1), stderr: &bytes.Buffer{}}
	go func() {
		r.done <- serveWith(ctx, nil, invocation{
			ConfPath: confPath,
			Stdin:    strings.NewReader(""),
			Stdout:   io.Discard,
			Stderr:   r.stderr,
		}, serveTestPause)
	}()
	t.Cleanup(func() {
		if code, stderr := r.stop(t); code != 0 || stderr != "" {
			t.Errorf("serve ended with %d and standard error %q, want 0 and nothing", code, stderr)
		}
	})

	limit := coretest.Scale(5 * time.Second)
	deadline := time.Now().Add(limit)
	for {
		select {
		case code := <-r.done:
			r.stopped, r.code = true, code
			t.Fatalf("serve ended with %d before listening: %s", code, r.stderr.String())
		default:
		}
		if info, err := os.Lstat(conf.Socket); err == nil && (beforeErr != nil || !os.SameFile(before, info)) {
			if conn, err := net.Dial("unix", conf.Socket); err == nil {
				_ = conn.Close()
				return r
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not listen on %s within %v", conf.Socket, limit)
		}
		time.Sleep(time.Millisecond)
	}
}

// stop cancels the run, waits for it to end and returns its exit code and standard error.
func (r *serveRun) stop(t *testing.T) (int, string) {
	t.Helper()
	if !r.stopped {
		r.cancel()
		select {
		case r.code = <-r.done:
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatalf("serve did not end within %v of its context ending", coretest.Scale(5*time.Second))
		}
		r.stopped = true
	}
	return r.code, r.stderr.String()
}

// serveDial connects to socket with a deadline of coretest.Scale(5s); the connection is closed
// when the case ends.
func serveDial(t *testing.T, socket string) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("connect to serve: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// serveRoundTrip writes msg as one agent message on conn and reads one agent message back.
func serveRoundTrip(conn net.Conn, msg []byte) ([]byte, error) {
	if err := helperwire.WriteAgentMessage(conn, msg); err != nil {
		return nil, err
	}
	return helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage)
}

// serveAsk is serveRoundTrip failing the case on an error.
func serveAsk(t *testing.T, conn net.Conn, msg []byte) []byte {
	t.Helper()
	reply, err := serveRoundTrip(conn, msg)
	if err != nil {
		t.Fatalf("agent round trip: %v", err)
	}
	return reply
}

// serveWantReply fails the case when reply is not want, naming the reply's type and length only.
func serveWantReply(t *testing.T, what string, reply, want []byte) {
	t.Helper()
	if !bytes.Equal(reply, want) {
		t.Errorf("%s: reply of type %d and %d bytes, want type %d and %d bytes", what, serveType(reply), len(reply), serveType(want), len(want))
	}
}

func serveType(msg []byte) int {
	if len(msg) == 0 {
		return -1
	}
	return int(msg[0])
}

func serveString(dst, s []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(s))) //nolint:gosec // G115: the cases' strings are short.
	return append(dst, s...)
}

// serveSignRequest returns an SSH_AGENT_SIGN_REQUEST message without its length prefix.
func serveSignRequest(key, data []byte, flags uint32) []byte {
	msg := serveString(serveString([]byte{helperwire.AgentSignRequest}, key), data)
	return binary.BigEndian.AppendUint32(msg, flags)
}

// serveSessionBindContents returns the contents of a session-bind@openssh.com extension after
// its name.
func serveSessionBindContents(hostKey []byte) []byte {
	b := serveString(nil, hostKey)
	b = serveString(b, []byte("session-id"))
	b = serveString(b, []byte("host-signature"))
	return append(b, 0)
}

// serveSessionBind returns a session-bind@openssh.com extension message without its length
// prefix.
func serveSessionBind(hostKey []byte) []byte {
	msg := serveString([]byte{helperwire.AgentExtension}, []byte("session-bind@openssh.com"))
	return append(msg, serveSessionBindContents(hostKey)...)
}

// serveWantNames fails the case unless dir holds exactly the names given.
func serveWantNames(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s holds %q, want %q", dir, got, want)
	}
}

var serveList = []byte{helperwire.AgentRequestIdentities}

// TestServeReplacesSocket checks that serve creates the missing parent directories, replaces a
// file already at Socket, leaves no temporary name behind, keeps Socket when it ends and replaces
// it again on the next start.
func TestServeReplacesSocket(t *testing.T) {
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	conf.Socket = filepath.Join(dir, "p", "q", "a")
	serveCheckSocketLen(t, conf.Socket)
	serveChannelAt(t, conf.Channel.Path, serveAnswer(helperwire.Success()))

	first := serveStart(t, dir, conf)
	for _, d := range []string{filepath.Join(dir, "p"), filepath.Join(dir, "p", "q")} {
		info, err := os.Stat(d)
		if err != nil {
			t.Fatalf("serve did not create %s: %v", d, err)
		}
		if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v, want a directory open to its owner only", d, info.Mode())
		}
	}
	serveWantNames(t, filepath.Dir(conf.Socket), "a")
	serveWantReply(t, "first run", serveAsk(t, serveDial(t, conf.Socket), serveList), helperwire.Success())
	if code, stderr := first.stop(t); code != 0 || stderr != "" {
		t.Fatalf("the first run ended with %d and %q, want 0 and nothing", code, stderr)
	}
	info, err := os.Lstat(conf.Socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("after the first run Socket is %v, %v; want the socket file still there", info, err)
	}

	serveStart(t, dir, conf)
	serveWantNames(t, filepath.Dir(conf.Socket), "a")
	serveWantReply(t, "second run", serveAsk(t, serveDial(t, conf.Socket), serveList), helperwire.Success())

	other := serveTestDir(t)
	occupied := serveConf(t, other, "0s")
	occupied.Channel = conf.Channel
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: occupied.Socket, Net: "unix"})
	if err != nil {
		t.Fatalf("listen on the socket to be replaced: %v", err)
	}
	old.SetUnlinkOnClose(false)
	t.Cleanup(func() { _ = old.Close() })
	serveStart(t, other, occupied)
	serveWantNames(t, other, "a", "helper.conf")
	serveWantReply(t, "replacing a listening socket", serveAsk(t, serveDial(t, occupied.Socket), serveList), helperwire.Success())
}

// TestServeTempNameWithinLimit checks the form of the temporary name, that a Socket of exactly
// 100 bytes still starts, and that a temporary name already taken is skipped.
func TestServeTempNameWithinLimit(t *testing.T) {
	seen := map[string]bool{}
	for range 32 {
		name := serveTempName()
		rest, ok := strings.CutPrefix(name, ".")
		if !ok || len(rest) != serveTempLen || strings.Trim(rest, serveTempAlphabet) != "" {
			t.Fatalf("serveTempName() = %q, want a dot and %d lower-case letters or digits", name, serveTempLen)
		}
		seen[name] = true
	}
	if len(seen) < 2 {
		t.Errorf("serveTempName gave %d distinct names in 32 calls", len(seen))
	}

	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	pad := serveSocketLimit - len(dir) - len("/") - len("/s")
	if pad < 1 {
		t.Fatalf("TMPDIR is %d bytes long, too long to build a %d-byte Socket; point TMPDIR at a shorter directory", len(os.TempDir()), serveSocketLimit)
	}
	conf.Socket = filepath.Join(dir, strings.Repeat("d", pad), "s")
	if len(conf.Socket) != serveSocketLimit {
		t.Fatalf("built a Socket of %d bytes, want %d", len(conf.Socket), serveSocketLimit)
	}
	serveChannelAt(t, conf.Channel.Path, serveAnswer(helperwire.Success()))
	serveStart(t, dir, conf)
	serveWantReply(t, "a 100-byte Socket", serveAsk(t, serveDial(t, conf.Socket), serveList), helperwire.Success())

	taken := serveTestDir(t)
	if err := os.WriteFile(filepath.Join(taken, ".aaaaaa"), nil, 0o600); err != nil {
		t.Fatalf("write the taken name: %v", err)
	}
	names := []string{".aaaaaa", ".bbbbbb"}
	ln, temp, err := serveListenTemp(taken, func() string {
		name := names[0]
		names = names[1:]
		return name
	})
	if err != nil {
		t.Fatalf("serveListenTemp with the first name taken: %v", err)
	}
	_ = ln.Close()
	if temp != filepath.Join(taken, ".bbbbbb") {
		t.Errorf("serveListenTemp listened on %s, want the second name", temp)
	}
}

// TestServeTracksSessionBind checks that the host key of the last session-bind on a connection
// goes with that connection's later messages and not with another connection's.
func TestServeTracksSessionBind(t *testing.T) {
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	ch := serveChannelAt(t, conf.Channel.Path, serveAnswer(helperwire.Success()))
	serveStart(t, dir, conf)

	first, second := []byte("host-key-one"), []byte("host-key-two")
	a, b := serveDial(t, conf.Socket), serveDial(t, conf.Socket)
	steps := []struct {
		conn net.Conn
		msg  []byte
		want []byte
	}{
		{a, serveSignRequest([]byte("key"), []byte("data-1"), 0), nil},
		{a, serveSessionBind(first), first},
		{a, serveSignRequest([]byte("key"), []byte("data-2"), 0), first},
		{a, serveSessionBind(second), second},
		{a, serveSignRequest([]byte("key"), []byte("data-3"), 0), second},
		{b, serveSignRequest([]byte("key"), []byte("data-4"), 0), nil},
	}
	for i, s := range steps {
		serveWantReply(t, fmt.Sprintf("step %d", i), serveAsk(t, s.conn, s.msg), helperwire.Success())
	}
	got := ch.got()
	if len(got) != len(steps) {
		t.Fatalf("the channel received %d requests, want %d", len(got), len(steps))
	}
	for i, s := range steps {
		if !bytes.Equal(got[i].Stdin, s.msg) {
			t.Errorf("step %d: the channel received a message of %d bytes, want the %d sent", i, len(got[i].Stdin), len(s.msg))
		}
		if !bytes.Equal(got[i].HostKey, s.want) {
			t.Errorf("step %d: HostKey of %d bytes, want %d bytes", i, len(got[i].HostKey), len(s.want))
		}
	}
}

// TestServeForwardsMessagesUnchanged checks that list, sign and other messages reach the channel
// unchanged with the conf's path and that the channel's reply comes back unchanged.
func TestServeForwardsMessagesUnchanged(t *testing.T) {
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	replies := [][]byte{
		helperwire.IdentitiesAnswer([]helperwire.AgentIdentity{{Blob: []byte("blob"), Comment: "comment"}}),
		helperwire.SignResponse([]byte("signature")),
		helperwire.Failure(),
	}
	ch := serveChannelAt(t, conf.Channel.Path, func(n int, _ helperwire.Request) helperwire.Reply {
		return helperwire.Reply{Stdout: replies[n%len(replies)]}
	})
	serveStart(t, dir, conf)

	msgs := [][]byte{serveList, serveSignRequest([]byte("key"), []byte("data"), 4), {17, 1, 2, 3}}
	conn := serveDial(t, conf.Socket)
	for i, msg := range msgs {
		serveWantReply(t, fmt.Sprintf("message %d", i), serveAsk(t, conn, msg), replies[i])
	}
	got := ch.got()
	if len(got) != len(msgs) {
		t.Fatalf("the channel received %d requests, want %d", len(got), len(msgs))
	}
	for i, q := range got {
		if q.Path != serveTestPath || q.Args != nil || q.HostKey != nil || !bytes.Equal(q.Stdin, msgs[i]) {
			t.Errorf("request %d: path %q, %d arguments, %d host key bytes and a message of %d bytes; want %q, none, none and the %d sent",
				i, q.Path, len(q.Args), len(q.HostKey), len(q.Stdin), serveTestPath, len(msgs[i]))
		}
	}
}

// TestServeRetriesThenFailsOneRequest checks that a message is retried while the channel is
// unreachable, succeeds when it recovers within the limit, fails alone when it does not, and is
// not retried with a limit of 0s.
func TestServeRetriesThenFailsOneRequest(t *testing.T) {
	retryFirst := func(k int) func(int, helperwire.Request) helperwire.Reply {
		return func(n int, _ helperwire.Request) helperwire.Reply {
			if n < k {
				return helperwire.Reply{Retry: true}
			}
			return helperwire.Reply{Stdout: helperwire.Success()}
		}
	}

	t.Run("recovers within the limit", func(t *testing.T) {
		dir := serveTestDir(t)
		conf := serveConf(t, dir, coretest.Scale(5*time.Second).String())
		ch := serveChannelAt(t, conf.Channel.Path, retryFirst(2))
		serveStart(t, dir, conf)
		serveWantReply(t, "after two retries", serveAsk(t, serveDial(t, conf.Socket), serveList), helperwire.Success())
		if n := len(ch.got()); n != 3 {
			t.Errorf("the channel received %d requests, want 3", n)
		}
	})

	t.Run("unreachable for the whole limit", func(t *testing.T) {
		dir := serveTestDir(t)
		conf := serveConf(t, dir, coretest.Scale(50*time.Millisecond).String())
		serveStart(t, dir, conf)
		conn := serveDial(t, conf.Socket)
		serveWantReply(t, "with no channel", serveAsk(t, conn, serveList), helperwire.Failure())
		serveChannelAt(t, conf.Channel.Path, serveAnswer(helperwire.Success()))
		serveWantReply(t, "once the channel is up", serveAsk(t, conn, serveList), helperwire.Success())
	})

	t.Run("retry replies for the whole limit", func(t *testing.T) {
		dir := serveTestDir(t)
		conf := serveConf(t, dir, coretest.Scale(50*time.Millisecond).String())
		ch := serveChannelAt(t, conf.Channel.Path, retryFirst(1<<30))
		serveStart(t, dir, conf)
		serveWantReply(t, "always asked to retry", serveAsk(t, serveDial(t, conf.Socket), serveList), helperwire.Failure())
		if n := len(ch.got()); n < 2 {
			t.Errorf("the channel received %d requests, want a retry", n)
		}
	})

	t.Run("zero limit", func(t *testing.T) {
		dir := serveTestDir(t)
		conf := serveConf(t, dir, "0s")
		ch := serveChannelAt(t, conf.Channel.Path, retryFirst(1))
		serveStart(t, dir, conf)
		conn := serveDial(t, conf.Socket)
		serveWantReply(t, "asked to retry once", serveAsk(t, conn, serveList), helperwire.Failure())
		if n := len(ch.got()); n != 1 {
			t.Errorf("the channel received %d requests, want 1", n)
		}
		serveWantReply(t, "the next message", serveAsk(t, conn, serveList), helperwire.Success())
	})
}

// TestServeSurvivesBadRequest checks that an empty message is answered with a failure on a
// connection that stays open, and a message over the limit with a failure and the connection
// closed, with serve still taking new connections; neither reaches the channel.
func TestServeSurvivesBadRequest(t *testing.T) {
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	ch := serveChannelAt(t, conf.Channel.Path, serveAnswer(helperwire.Success()))
	serveStart(t, dir, conf)

	conn := serveDial(t, conf.Socket)
	if _, err := conn.Write([]byte{0, 0, 0, 0}); err != nil {
		t.Fatalf("write an empty message: %v", err)
	}
	reply, err := helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage)
	if err != nil {
		t.Fatalf("read the reply to an empty message: %v", err)
	}
	serveWantReply(t, "an empty message", reply, helperwire.Failure())
	serveWantReply(t, "after an empty message", serveAsk(t, conn, serveList), helperwire.Success())

	if _, err = conn.Write(binary.BigEndian.AppendUint32(nil, helperwire.MaxAgentMessage+1)); err != nil {
		t.Fatalf("write an overlong length: %v", err)
	}
	reply, err = helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage)
	if err != nil {
		t.Fatalf("read the reply to an overlong message: %v", err)
	}
	serveWantReply(t, "an overlong message", reply, helperwire.Failure())
	if _, err = helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage); !errors.Is(err, io.EOF) {
		t.Errorf("after an overlong message the connection gave %v, want it closed", err)
	}

	serveWantReply(t, "a new connection", serveAsk(t, serveDial(t, conf.Socket), serveList), helperwire.Success())
	if n := len(ch.got()); n != 2 {
		t.Errorf("the channel received %d requests, want the 2 well-formed ones", n)
	}
}

// TestServeFailsOnBadReply checks that a reply with a non-zero exit code, an empty message or a
// message over the limit is answered with a failure on a connection that stays usable, and that
// a message of exactly the limit comes back.
func TestServeFailsOnBadReply(t *testing.T) {
	longest := append([]byte{helperwire.AgentIdentitiesAnswer}, make([]byte, helperwire.MaxAgentMessage-1)...)
	cases := []struct {
		name  string
		reply helperwire.Reply
		want  []byte
	}{
		{"non-zero exit code", helperwire.Reply{Stdout: helperwire.Success(), ExitCode: 1}, helperwire.Failure()},
		{"empty message", helperwire.Reply{}, helperwire.Failure()},
		{"message over the limit", helperwire.Reply{Stdout: append(bytes.Clone(longest), 0)}, helperwire.Failure()},
		{"message at the limit", helperwire.Reply{Stdout: longest}, longest},
		{"good reply", helperwire.Reply{Stdout: helperwire.Success()}, helperwire.Success()},
	}
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	serveChannelAt(t, conf.Channel.Path, func(n int, _ helperwire.Request) helperwire.Reply {
		return cases[n%len(cases)].reply
	})
	serveStart(t, dir, conf)
	conn := serveDial(t, conf.Socket)
	for _, tc := range cases {
		serveWantReply(t, tc.name, serveAsk(t, conn, serveList), tc.want)
	}
}

// serveBindKeyring is a keyring that answers session-bind@openssh.com with success, as OpenSSH's
// agent does.
type serveBindKeyring struct {
	agent.ExtendedAgent
}

func (k serveBindKeyring) Extension(extensionType string, contents []byte) ([]byte, error) {
	if extensionType == "session-bind@openssh.com" {
		return nil, nil
	}
	return k.ExtendedAgent.Extension(extensionType, contents)
}

// TestServeInteropWithAgentClient checks that x/crypto's agent client lists and signs through
// serve with a keyring behind the channel, and that its session-bind puts the host key on the
// next sign request.
func TestServeInteropWithAgentClient(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ring, ok := agent.NewKeyring().(agent.ExtendedAgent)
	if !ok {
		t.Fatalf("the keyring is not an ExtendedAgent")
	}
	if err = ring.Add(agent.AddedKey{PrivateKey: priv, Comment: "interop"}); err != nil {
		t.Fatalf("add the key to the keyring: %v", err)
	}
	keyring := serveBindKeyring{ring}

	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	ch := serveChannelAt(t, conf.Channel.Path, func(_ int, q helperwire.Request) helperwire.Reply {
		client, server := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = agent.ServeAgent(keyring, server)
		}()
		defer func() {
			_ = client.Close()
			<-done
			_ = server.Close()
		}()
		_ = client.SetDeadline(time.Now().Add(coretest.Scale(5 * time.Second)))
		reply, rtErr := serveRoundTrip(client, q.Stdin)
		if rtErr != nil {
			t.Errorf("the keyring did not answer: %v", rtErr)
			return helperwire.Reply{ExitCode: 1}
		}
		return helperwire.Reply{Stdout: reply}
	})
	serveStart(t, dir, conf)

	c := agent.NewClient(serveDial(t, conf.Socket))
	pub, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	keys, err := c.List()
	if err != nil {
		t.Fatalf("List through serve: %v", err)
	}
	if len(keys) != 1 || !bytes.Equal(keys[0].Blob, pub.Marshal()) || keys[0].Comment != "interop" {
		t.Fatalf("List through serve gave %d keys, want the keyring's one", len(keys))
	}

	data := make([]byte, 32)
	_, _ = rand.Read(data)
	sig, err := c.SignWithFlags(pub, data, 0)
	if err != nil {
		t.Fatalf("SignWithFlags through serve: %v", err)
	}
	if err = pub.Verify(data, sig); err != nil {
		t.Errorf("the signature through serve does not verify: %v", err)
	}

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	hostPub, err := ssh.NewPublicKey(hostPriv.Public())
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	if _, err = c.Extension("session-bind@openssh.com", serveSessionBindContents(hostPub.Marshal())); err != nil {
		t.Fatalf("session-bind through serve: %v", err)
	}
	sig, err = c.SignWithFlags(pub, data, 0)
	if err != nil {
		t.Fatalf("SignWithFlags after session-bind: %v", err)
	}
	if err = pub.Verify(data, sig); err != nil {
		t.Errorf("the signature after session-bind does not verify: %v", err)
	}

	got := ch.got()
	if len(got) != 4 {
		t.Fatalf("the channel received %d requests, want 4", len(got))
	}
	if got[1].HostKey != nil {
		t.Errorf("the sign request before session-bind carries a host key of %d bytes", len(got[1].HostKey))
	}
	if !bytes.Equal(got[3].HostKey, hostPub.Marshal()) {
		t.Errorf("the sign request after session-bind carries %s, want %s",
			serveFingerprint(got[3].HostKey), ssh.FingerprintSHA256(hostPub))
	}
}

// serveFingerprint returns the SHA256 fingerprint of an SSH public key blob, or its length when
// it does not parse.
func serveFingerprint(blob []byte) string {
	k, err := ssh.ParsePublicKey(blob)
	if err != nil {
		return fmt.Sprintf("an unparsable key of %d bytes", len(blob))
	}
	return ssh.FingerprintSHA256(k)
}

// TestServeRejectsBadStart checks that a conf file that cannot be read, a conf without a Socket
// and an argument each end serve with exitFailure and exactly one line on standard error.
func TestServeRejectsBadStart(t *testing.T) {
	dir := serveTestDir(t)
	good := serveConf(t, dir, "0s")
	write := func(name string, c helperwire.Conf) string {
		var b bytes.Buffer
		if err := helperwire.WriteConf(&b, c); err != nil {
			t.Fatalf("helperwire.WriteConf: %v", err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		return path
	}
	noSocket := good
	noSocket.Socket = ""
	malformed := filepath.Join(dir, "malformed.conf")
	if err := os.WriteFile(malformed, []byte("{"), 0o600); err != nil {
		t.Fatalf("write %s: %v", malformed, err)
	}

	for _, tc := range []struct {
		name     string
		confPath string
		args     []string
	}{
		{"missing conf file", filepath.Join(dir, "missing.conf"), nil},
		{"malformed conf file", malformed, nil},
		{"no socket", write("nosocket.conf", noSocket), nil},
		{"an argument", write("good.conf", good), []string{"-v"}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(5*time.Second))
		var stdout, stderr bytes.Buffer
		code := serveMain(ctx, tc.args, invocation{ConfPath: tc.confPath, Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr})
		cancel()
		if code != exitFailure {
			t.Errorf("%s: exit code %d, want %d", tc.name, code, exitFailure)
		}
		if stdout.Len() != 0 {
			t.Errorf("%s: standard output %q, want nothing", tc.name, stdout.String())
		}
		if strings.Count(stderr.String(), "\n") != 1 || !strings.HasSuffix(stderr.String(), "\n") {
			t.Errorf("%s: standard error %q, want exactly one line", tc.name, stderr.String())
		}
	}
	if _, err := os.Lstat(good.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused start left %s behind: %v", good.Socket, err)
	}
}

// serveGatedConn is a connection whose Read waits for the first Close and whose every Close waits
// for gate to be closed; closed reports whether a Close has returned.
type serveGatedConn struct {
	net.Conn
	reading   chan struct{}
	readOnce  sync.Once
	closing   chan struct{}
	closeOnce sync.Once
	gate      chan struct{}
	closed    atomic.Bool
}

func (c *serveGatedConn) Read([]byte) (int, error) {
	c.readOnce.Do(func() { close(c.reading) })
	<-c.closing
	return 0, net.ErrClosed
}

func (c *serveGatedConn) Close() error {
	c.closeOnce.Do(func() { close(c.closing) })
	<-c.gate
	c.closed.Store(true)
	return nil
}

// serveQueueListener hands out the connections in conns and fails Accept once it is closed.
type serveQueueListener struct {
	net.Listener
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *serveQueueListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *serveQueueListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

// TestServeStopsOnCancel checks that serve ends with 0 once its context ends, closing an idle
// connection and abandoning a message the channel has not answered, keeps Socket, and does not
// return before the goroutine of each connection has ended.
func TestServeStopsOnCancel(t *testing.T) {
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	entered, release := make(chan struct{}), make(chan struct{})
	serveChannelAt(t, conf.Channel.Path, func(int, helperwire.Request) helperwire.Reply {
		close(entered)
		<-release
		return helperwire.Reply{Stdout: helperwire.Success()}
	})
	t.Cleanup(func() { close(release) })
	r := serveStart(t, dir, conf)

	idle := serveDial(t, conf.Socket)
	busy := serveDial(t, conf.Socket)
	answered := make(chan error, 1)
	go func() {
		reply, err := serveRoundTrip(busy, serveList)
		if err == nil && !bytes.Equal(reply, helperwire.Failure()) {
			err = fmt.Errorf("a reply of type %d", serveType(reply))
		}
		answered <- err
	}()
	select {
	case <-entered:
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatalf("the message did not reach the channel within %v", coretest.Scale(5*time.Second))
	}

	if code, stderr := r.stop(t); code != 0 || stderr != "" {
		t.Fatalf("serve ended with %d and %q, want 0 and nothing", code, stderr)
	}
	if _, err := helperwire.ReadAgentMessage(idle, helperwire.MaxAgentMessage); !errors.Is(err, io.EOF) {
		t.Errorf("the idle connection gave %v, want it closed", err)
	}
	if err := <-answered; err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("the abandoned message gave %v, want a failure or the connection closed", err)
	}
	if info, err := os.Lstat(conf.Socket); err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Errorf("after serve ended Socket is %v, %v; want the socket file still there", info, err)
	}

	t.Run("waits for the connection goroutines", func(t *testing.T) {
		conn := &serveGatedConn{reading: make(chan struct{}), closing: make(chan struct{}), gate: make(chan struct{})}
		ln := &serveQueueListener{conns: make(chan net.Conn, 1), done: make(chan struct{})}
		ln.conns <- conn
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		returned := make(chan error, 1)
		go func() { returned <- serveAccept(ctx, ln, serveForwarder{}) }()
		select {
		case <-conn.reading:
		case <-time.After(coretest.Scale(5 * time.Second)):
			close(conn.gate)
			t.Fatalf("the connection was not read within %v", coretest.Scale(5*time.Second))
		}

		cancel()
		select {
		case <-returned:
			close(conn.gate)
			t.Fatalf("serveAccept returned while the connection's goroutine was still closing it")
		case <-time.After(coretest.Scale(50 * time.Millisecond)):
		}
		close(conn.gate)
		select {
		case err := <-returned:
			if err != nil {
				t.Errorf("serveAccept = %v after its context ended, want nil", err)
			}
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatalf("serveAccept did not return within %v of its connection closing", coretest.Scale(5*time.Second))
		}
		if !conn.closed.Load() {
			t.Errorf("serveAccept returned before the connection was closed")
		}
	})
}

// TestServeConcurrentConnections checks that connections are served at the same time and that
// each gets the replies to its own messages.
func TestServeConcurrentConnections(t *testing.T) {
	const conns = 4
	dir := serveTestDir(t)
	conf := serveConf(t, dir, "0s")
	var (
		mu      sync.Mutex
		arrived int
		all     = make(chan struct{})
	)
	serveChannelAt(t, conf.Channel.Path, func(_ int, q helperwire.Request) helperwire.Reply {
		mu.Lock()
		arrived++
		if arrived == conns {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-time.After(coretest.Scale(5 * time.Second)):
			return helperwire.Reply{ExitCode: 1}
		}
		return helperwire.Reply{Stdout: helperwire.SignResponse(q.Stdin)}
	})
	serveStart(t, dir, conf)

	var wg sync.WaitGroup
	for i := range conns {
		conn := serveDial(t, conf.Socket)
		wg.Go(func() {
			for round := range 2 {
				msg := serveSignRequest([]byte("key"), fmt.Appendf(nil, "connection %d round %d", i, round), 0)
				reply, err := serveRoundTrip(conn, msg)
				if err != nil {
					t.Errorf("connection %d round %d: %v", i, round, err)
					return
				}
				if !bytes.Equal(reply, helperwire.SignResponse(msg)) {
					t.Errorf("connection %d round %d: a reply of type %d and %d bytes is not the one to its own message", i, round, serveType(reply), len(reply))
				}
			}
		})
	}
	wg.Wait()
}
