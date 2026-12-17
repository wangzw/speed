package http

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net"
	nethttp "net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	h2FrameHeaders             = 0x1
	h2FrameSettings            = 0x4
	h2FrameWindowUpdate        = 0x8
	h2FlagEndStream            = 0x1
	h2FlagEndHeaders           = 0x4
	h2SettingInitialWindowSize = 0x4
	stalledWriteBytes          = 64 << 20
)

type writeOutcome struct {
	err     error
	elapsed time.Duration
}

type stalledWrite struct {
	entered chan struct{}
	done    chan struct{}
	inWrite atomic.Bool
	result  chan<- writeOutcome
}

func newStalledWrite(result chan<- writeOutcome) *stalledWrite {
	return &stalledWrite{
		entered: make(chan struct{}),
		done:    make(chan struct{}),
		result:  result,
	}
}

func (s *stalledWrite) ServeHTTP(w nethttp.ResponseWriter, _ *nethttp.Request) {
	defer close(s.done)
	buffer := make([]byte, stalledWriteBytes)
	started := time.Now()
	s.inWrite.Store(true)
	close(s.entered)
	_, err := w.Write(buffer)
	s.inWrite.Store(false)
	if s.result != nil {
		s.result <- writeOutcome{err: err, elapsed: time.Since(started)}
	}
}

func waitForBlockedWrite(t *testing.T, s *stalledWrite) {
	t.Helper()
	waitFor(t, s.entered, "the handler to enter its stalled write")
	select {
	case <-s.done:
		t.Fatal("the handler's write returned before it blocked")
	default:
	}
	if !s.inWrite.Load() {
		t.Fatal("the handler left its write before it blocked")
	}
}

func writeH2Frame(w io.Writer, frameType, flags byte, stream uint32, payload []byte) error {
	var header [9]byte
	n := len(payload)
	header[0] = byte(n >> 16)
	header[1] = byte(n >> 8)
	header[2] = byte(n)
	header[3] = frameType
	header[4] = flags
	binary.BigEndian.PutUint32(header[5:], stream&0x7fffffff)
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := w.Write(payload)
	return err
}

func appendH2String(dst []byte, s string) []byte {
	dst = append(dst, byte(len(s)))
	return append(dst, s...)
}

func dialH2StalledClient(t *testing.T, addr string, roots *x509.CertPool) net.Conn {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		RootCAs:    roots,
		NextProtos: []string{"h2"},
		MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		t.Fatalf("dialing the listener over TLS: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if got := conn.ConnectionState().NegotiatedProtocol; got != "h2" {
		t.Fatalf("the connection negotiated %q, want h2", got)
	}
	if _, err := conn.Write([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")); err != nil {
		t.Fatalf("writing the HTTP/2 preface: %v", err)
	}
	settings := make([]byte, 6)
	binary.BigEndian.PutUint16(settings[0:2], h2SettingInitialWindowSize)
	binary.BigEndian.PutUint32(settings[2:6], 1<<30)
	if err := writeH2Frame(conn, h2FrameSettings, 0, 0, settings); err != nil {
		t.Fatalf("writing the SETTINGS frame: %v", err)
	}
	var increment [4]byte
	binary.BigEndian.PutUint32(increment[:], 1<<30)
	if err := writeH2Frame(conn, h2FrameWindowUpdate, 0, 0, increment[:]); err != nil {
		t.Fatalf("writing the connection WINDOW_UPDATE frame: %v", err)
	}
	headers := []byte{0x82, 0x87, 0x84} // :method GET, :scheme https, :path /
	headers = append(headers, 0x00)     // literal header field without indexing, new name
	headers = appendH2String(headers, ":authority")
	headers = appendH2String(headers, addr)
	if err := writeH2Frame(conn, h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1, headers); err != nil {
		t.Fatalf("writing the HEADERS frame: %v", err)
	}
	return conn
}

func dialStalledHTTP1Client(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dialing the listener: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+addr+"\r\n\r\n"); err != nil {
		t.Fatalf("writing the HTTP/1.1 request: %v", err)
	}
	return conn
}

// TestAnHTTP2StalledWriteEndsAtTheWriteTimeout checks that an HTTP/2 write
// blocked because the peer stopped reading fails within the listener's
// write-timeout plus the TLS close wait.
func TestAnHTTP2StalledWriteEndsAtTheWriteTimeout(t *testing.T) {
	certFile, keyFile, roots := writeSelfSignedCertificate(t, t.TempDir())
	s := testListener("public")
	s.tlsCertFile, s.tlsKeyFile = certFile, keyFile
	s.writeTimeout = coretest.Declared(200 * time.Millisecond)
	logger, _ := newRecordingLogger()

	result := make(chan writeOutcome, 1)
	writer := newStalledWrite(result)
	_, addr := startTestEndpoint(t, s, writer, logger)
	dialH2StalledClient(t, addr, roots)

	waitForBlockedWrite(t, writer)
	limit := coretest.DeclaredAgainst(t, s.writeTimeout+5*time.Second,
		coretest.Scale(s.writeTimeout+7*time.Second), time.Hour)
	select {
	case outcome := <-result:
		if outcome.err == nil {
			t.Fatal("the stalled HTTP/2 write returned nil")
		}
		if outcome.elapsed > limit {
			t.Errorf("the stalled HTTP/2 write took %v to fail, want at most %v", outcome.elapsed, limit)
		}
	case <-time.After(limit):
		t.Fatalf("the HTTP/2 handler was still blocked after %v", limit)
	}
}

// TestAnHTTP2StalledWriteIsGoneBeforeTheDrainTimeout checks that a drain ends
// an HTTP/2 handler blocked on a write before the drain timeout, reporting
// nil, when the write-byte timeout and its close wait fit before it.
func TestAnHTTP2StalledWriteIsGoneBeforeTheDrainTimeout(t *testing.T) {
	certFile, keyFile, roots := writeSelfSignedCertificate(t, t.TempDir())
	s := testListener("public")
	s.tlsCertFile, s.tlsKeyFile = certFile, keyFile
	s.writeTimeout = coretest.Declared(200 * time.Millisecond)
	s.drainTimeout = coretest.Scale(10 * time.Second)
	logger, _ := newRecordingLogger()

	writer := newStalledWrite(nil)
	l, addr := startTestEndpoint(t, s, writer, logger)
	dialH2StalledClient(t, addr, roots)

	waitForBlockedWrite(t, writer)
	if err := l.stop(t.Context()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := l.close(t.Context()); err != nil {
		t.Fatalf("the drain reported %v, want nil", err)
	}
	select {
	case <-writer.done:
	default:
		t.Fatal("the drain returned while the blocked handler had not returned")
	}
}

// TestAnHTTP1StalledWriteStillEndsAtTheWriteTimeout checks that an HTTP/1.1
// write blocked because the peer stopped reading still fails at the
// listener's write-timeout and drains cleanly.
func TestAnHTTP1StalledWriteStillEndsAtTheWriteTimeout(t *testing.T) {
	s := testListener("public")
	s.writeTimeout = coretest.Declared(200 * time.Millisecond)
	logger, _ := newRecordingLogger()

	result := make(chan writeOutcome, 1)
	writer := newStalledWrite(result)
	l, addr := startTestEndpoint(t, s, writer, logger)
	dialStalledHTTP1Client(t, addr)

	waitForBlockedWrite(t, writer)
	limit := coretest.DeclaredAgainst(t, s.writeTimeout, 5*time.Second, time.Hour)
	select {
	case outcome := <-result:
		if outcome.err == nil {
			t.Fatal("the stalled HTTP/1.1 write returned nil")
		}
		if outcome.elapsed > limit {
			t.Errorf("the stalled HTTP/1.1 write took %v to fail, want at most %v", outcome.elapsed, limit)
		}
	case <-time.After(limit):
		t.Fatalf("the HTTP/1.1 handler was still blocked after %v", limit)
	}
	if err := l.stop(t.Context()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := l.close(t.Context()); err != nil {
		t.Fatalf("the drain of a stalled HTTP/1.1 connection reported %v", err)
	}
}
