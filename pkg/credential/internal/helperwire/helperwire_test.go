package helperwire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

const (
	callChannelJSON = `{"kind":"call","path":"/usr/bin/sandbox-call","service":"credential"}`
	validConfJSON   = `{"path":"bin/git","channel":` + callChannelJSON + `,"retry_for":"30s"}`
)

var errBoom = errors.New("boom")

type failingReader struct {
	prefix string
	err    error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.prefix == "" {
		return 0, f.err
	}
	n := copy(p, f.prefix)
	f.prefix = f.prefix[n:]
	return n, nil
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errBoom }

// sizedJSON pads the JSON object base with an unknown field so that the result is exactly size bytes.
func sizedJSON(t *testing.T, base string, size int) []byte {
	t.Helper()
	const overhead = len(`,"pad":""`)
	n := size - len(base) - overhead
	if n < 0 {
		t.Fatalf("size %d is below the %d bytes of %s", size, len(base)+overhead, base)
	}
	out := strings.TrimSuffix(base, "}") + `,"pad":"` + strings.Repeat("x", n) + `"}`
	if len(out) != size {
		t.Fatalf("sizedJSON built %d bytes, want %d", len(out), size)
	}
	return []byte(out)
}

func wireMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("encoded bytes are not a JSON object: %v\n%s", err, b)
	}
	return m
}

func wantMalformed(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrMalformed) {
		t.Errorf("%s: error = %v, want one wrapping ErrMalformed", what, err)
	}
}

// TestConfRoundTrip checks that a Conf written by WriteConf reads back unchanged and that the
// conf file uses the documented keys.
func TestConfRoundTrip(t *testing.T) {
	for name, want := range map[string]Conf{
		"call": {
			Path:     "bin/git",
			Channel:  Channel{Kind: "call", Path: "/usr/bin/sandbox-call", Service: "credential"},
			RetryFor: "30s",
		},
		"unix with socket": {
			Path:     "bin/ssh",
			Channel:  Channel{Kind: "unix", Path: "/run/credential.sock"},
			RetryFor: "0s",
			Socket:   "/run/user/1000/agent.sock",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteConf(&buf, want); err != nil {
				t.Fatalf("WriteConf: %v", err)
			}
			got, err := ReadConf(&buf)
			if err != nil {
				t.Fatalf("ReadConf: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ReadConf = %+v, want %+v", got, want)
			}
		})
	}

	var buf bytes.Buffer
	if err := WriteConf(&buf, Conf{
		Path:     "p",
		Channel:  Channel{Kind: "unix", Path: "/s"},
		RetryFor: "1m",
	}); err != nil {
		t.Fatalf("WriteConf: %v", err)
	}
	m := wireMap(t, buf.Bytes())
	if _, ok := m["socket"]; ok {
		t.Errorf("an empty socket was written: %s", buf.Bytes())
	}
	for _, key := range []string{"path", "channel", "retry_for"} {
		if _, ok := m[key]; !ok {
			t.Errorf("key %q missing from %s", key, buf.Bytes())
		}
	}
	if !bytes.HasSuffix(buf.Bytes(), []byte("\n")) {
		t.Errorf("conf file does not end with a newline: %q", buf.Bytes())
	}

	if err := WriteConf(failingWriter{}, Conf{Path: "p", Channel: Channel{Kind: "unix", Path: "/s"}, RetryFor: "0s"}); !errors.Is(err, errBoom) || errors.Is(err, ErrMalformed) {
		t.Errorf("WriteConf with a failing writer = %v, want the writer's error only", err)
	}
}

// TestConfNoStdin checks that no_stdin survives a write and a read when true, decodes as false
// when the key is absent, and is not written when false.
func TestConfNoStdin(t *testing.T) {
	base := Conf{Path: "bin/aws", Channel: Channel{Kind: "unix", Path: "/run/credential.sock"}, RetryFor: "5s"}

	set := base
	set.NoStdin = true
	var buf bytes.Buffer
	if err := WriteConf(&buf, set); err != nil {
		t.Fatalf("WriteConf: %v", err)
	}
	if got := wireMap(t, buf.Bytes())["no_stdin"]; got != true {
		t.Errorf("no_stdin in %s = %v, want true", buf.Bytes(), got)
	}
	got, err := ReadConf(&buf)
	if err != nil {
		t.Fatalf("ReadConf: %v", err)
	}
	if !got.NoStdin || !reflect.DeepEqual(got, set) {
		t.Errorf("ReadConf = %+v, want %+v", got, set)
	}

	got, err = ReadConf(strings.NewReader(validConfJSON))
	if err != nil {
		t.Fatalf("ReadConf without the key: %v", err)
	}
	if got.NoStdin {
		t.Errorf("a conf without no_stdin decoded NoStdin = true")
	}

	buf.Reset()
	if err := WriteConf(&buf, base); err != nil {
		t.Fatalf("WriteConf: %v", err)
	}
	if _, ok := wireMap(t, buf.Bytes())["no_stdin"]; ok {
		t.Errorf("a false NoStdin was written: %s", buf.Bytes())
	}
}

// TestChannelKinds checks that call and unix channels are accepted and that a call channel
// without a service, an unknown kind and an empty path are rejected.
func TestChannelKinds(t *testing.T) {
	conf := func(channel string) string {
		return `{"path":"p","channel":` + channel + `,"retry_for":"0s"}`
	}
	for name, tc := range map[string]struct {
		channel string
		want    Channel
		ok      bool
	}{
		"call":                   {`{"kind":"call","path":"/c","service":"credential"}`, Channel{Kind: "call", Path: "/c", Service: "credential"}, true},
		"unix":                   {`{"kind":"unix","path":"/s"}`, Channel{Kind: "unix", Path: "/s"}, true},
		"call without service":   {`{"kind":"call","path":"/c"}`, Channel{}, false},
		"call empty service":     {`{"kind":"call","path":"/c","service":""}`, Channel{}, false},
		"unknown kind":           {`{"kind":"tcp","path":"/s"}`, Channel{}, false},
		"kind is case sensitive": {`{"kind":"Unix","path":"/s"}`, Channel{}, false},
		"no kind":                {`{"path":"/s"}`, Channel{}, false},
		"empty path":             {`{"kind":"unix","path":""}`, Channel{}, false},
		"no path":                {`{"kind":"unix"}`, Channel{}, false},
		"channel is a string":    {`"unix"`, Channel{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := ReadConf(strings.NewReader(conf(tc.channel)))
			if tc.ok {
				if err != nil {
					t.Fatalf("ReadConf: %v", err)
				}
				if c.Channel != tc.want {
					t.Errorf("channel = %+v, want %+v", c.Channel, tc.want)
				}
			} else {
				wantMalformed(t, "ReadConf", err)
			}

			got, err := DecodeChannel([]byte(tc.channel))
			if tc.ok {
				if err != nil || got != tc.want {
					t.Errorf("DecodeChannel = %+v, %v, want %+v", got, err, tc.want)
				}
			} else {
				wantMalformed(t, "DecodeChannel", err)
			}
		})
	}
}

// TestChannelEncoding checks that EncodeChannel emits the documented keys and that DecodeChannel
// reads its output back.
func TestChannelEncoding(t *testing.T) {
	for name, tc := range map[string]struct {
		channel Channel
		want    string
	}{
		"call": {Channel{Kind: "call", Path: "/c", Service: "credential"}, `{"kind":"call","path":"/c","service":"credential"}`},
		"unix": {Channel{Kind: "unix", Path: "/s"}, `{"kind":"unix","path":"/s"}`},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := EncodeChannel(tc.channel)
			if err != nil {
				t.Fatalf("EncodeChannel: %v", err)
			}
			if string(b) != tc.want {
				t.Errorf("EncodeChannel = %s, want %s", b, tc.want)
			}
			got, err := DecodeChannel(b)
			if err != nil || got != tc.channel {
				t.Errorf("DecodeChannel = %+v, %v, want %+v", got, err, tc.channel)
			}
		})
	}

	if _, err := DecodeChannel(nil); err == nil {
		t.Error("DecodeChannel of no bytes succeeded")
	} else {
		wantMalformed(t, "DecodeChannel of no bytes", err)
	}
	if _, err := DecodeChannel([]byte(`{"kind":"unix"`)); err == nil {
		t.Error("DecodeChannel of a truncated object succeeded")
	} else {
		wantMalformed(t, "DecodeChannel of a truncated object", err)
	}
	if _, err := DecodeChannel([]byte("null")); err == nil {
		t.Error("DecodeChannel of null succeeded")
	}
}

// TestRequestReplyRoundTrip checks that a Request and a Reply survive an encode and a decode,
// with byte fields as base64 and an exit code of zero still written.
func TestRequestReplyRoundTrip(t *testing.T) {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}

	for name, want := range map[string]Request{
		"full":    {Path: "bin/git", Args: []string{"get", "--flag=é"}, Stdin: all, HostKey: []byte{1, 2, 3}},
		"minimal": {Path: "bin/git"},
	} {
		t.Run("request "+name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := EncodeRequest(&buf, want); err != nil {
				t.Fatalf("EncodeRequest: %v", err)
			}
			m := wireMap(t, buf.Bytes())
			if got, ok := m["stdin"].(string); !ok || got != base64.StdEncoding.EncodeToString(want.Stdin) {
				t.Errorf("stdin on the wire = %#v, want base64 of the bytes", m["stdin"])
			}
			if args, ok := m["args"].([]any); !ok || len(args) != len(want.Args) {
				t.Errorf("args on the wire = %#v, want a list of %d", m["args"], len(want.Args))
			}
			_, hasHostKey := m["host_key"]
			if hasHostKey != (len(want.HostKey) > 0) {
				t.Errorf("host_key present = %v for host key %v", hasHostKey, want.HostKey)
			}
			got, err := DecodeRequest(&buf)
			if err != nil {
				t.Fatalf("DecodeRequest: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("DecodeRequest = %+v, want %+v", got, want)
			}
		})
	}

	for name, want := range map[string]Reply{
		"output":  {Stdout: all, ExitCode: 0},
		"failure": {Stdout: []byte("credentials not found"), ExitCode: 1},
		"empty":   {},
		"retry":   {ExitCode: 69, Retry: true},
		"signal":  {ExitCode: -1},
	} {
		t.Run("reply "+name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := EncodeReply(&buf, want); err != nil {
				t.Fatalf("EncodeReply: %v", err)
			}
			m := wireMap(t, buf.Bytes())
			if code, ok := m["exit_code"].(float64); !ok || int(code) != want.ExitCode {
				t.Errorf("exit_code on the wire = %#v, want %d", m["exit_code"], want.ExitCode)
			}
			if got, ok := m["stdout"].(string); !ok || got != base64.StdEncoding.EncodeToString(want.Stdout) {
				t.Errorf("stdout on the wire = %#v, want base64 of the bytes", m["stdout"])
			}
			if _, ok := m["retry"]; ok != want.Retry {
				t.Errorf("retry present = %v, want %v", ok, want.Retry)
			}
			got, err := DecodeReply(&buf)
			if err != nil {
				t.Fatalf("DecodeReply: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("DecodeReply = %+v, want %+v", got, want)
			}
		})
	}
}

// TestIgnoresUnknownFields checks that Conf, Channel, Request and Reply decode normally when the
// object carries keys this version does not know.
func TestIgnoresUnknownFields(t *testing.T) {
	conf, err := ReadConf(strings.NewReader(
		`{"future":1,"path":"p","channel":{"kind":"unix","path":"/s","tls":{"a":[1]}},"retry_for":"5s","socket":"/a","extra":null}`))
	if err != nil {
		t.Fatalf("ReadConf: %v", err)
	}
	wantConf := Conf{Path: "p", Channel: Channel{Kind: "unix", Path: "/s"}, RetryFor: "5s", Socket: "/a"}
	if conf != wantConf {
		t.Errorf("ReadConf = %+v, want %+v", conf, wantConf)
	}

	ch, err := DecodeChannel([]byte(`{"kind":"call","path":"/c","service":"credential","future":true}`))
	if err != nil || ch != (Channel{Kind: "call", Path: "/c", Service: "credential"}) {
		t.Errorf("DecodeChannel = %+v, %v", ch, err)
	}

	q, err := DecodeRequest(strings.NewReader(`{"path":"p","args":["a"],"stdin":"AQI=","host_key":"Aw==","new":{"x":1}}`))
	wantReq := Request{Path: "p", Args: []string{"a"}, Stdin: []byte{1, 2}, HostKey: []byte{3}}
	if err != nil || !reflect.DeepEqual(q, wantReq) {
		t.Errorf("DecodeRequest = %+v, %v, want %+v", q, err, wantReq)
	}

	p, err := DecodeReply(strings.NewReader(`{"stdout":"AQI=","exit_code":3,"retry":true,"trace":"abc"}`))
	wantReply := Reply{Stdout: []byte{1, 2}, ExitCode: 3, Retry: true}
	if err != nil || !reflect.DeepEqual(p, wantReply) {
		t.Errorf("DecodeReply = %+v, %v, want %+v", p, err, wantReply)
	}
}

// TestRejectsMissingFields checks that every required field is enforced when decoding, that an
// exit code of zero is not mistaken for a missing one, and that malformed documents and bad
// retry_for values are rejected.
func TestRejectsMissingFields(t *testing.T) {
	const channel = `{"kind":"unix","path":"/s"}`
	for name, doc := range map[string]string{
		"empty input":              ``,
		"not an object":            `[]`,
		"null":                     `null`,
		"truncated":                `{"path":"p","channel":` + channel,
		"syntax error":             `{path}`,
		"no path":                  `{"channel":` + channel + `,"retry_for":"0s"}`,
		"empty path":               `{"path":"","channel":` + channel + `,"retry_for":"0s"}`,
		"null path":                `{"path":null,"channel":` + channel + `,"retry_for":"0s"}`,
		"no channel":               `{"path":"p","retry_for":"0s"}`,
		"null channel":             `{"path":"p","channel":null,"retry_for":"0s"}`,
		"channel without kind":     `{"path":"p","channel":{"path":"/s"},"retry_for":"0s"}`,
		"no retry_for":             `{"path":"p","channel":` + channel + `}`,
		"empty retry_for":          `{"path":"p","channel":` + channel + `,"retry_for":""}`,
		"unparsable retry_for":     `{"path":"p","channel":` + channel + `,"retry_for":"soon"}`,
		"retry_for without unit":   `{"path":"p","channel":` + channel + `,"retry_for":"5"}`,
		"negative retry_for":       `{"path":"p","channel":` + channel + `,"retry_for":"-1s"}`,
		"numeric retry_for":        `{"path":"p","channel":` + channel + `,"retry_for":5}`,
		"socket of the wrong type": `{"path":"p","channel":` + channel + `,"retry_for":"0s","socket":1}`,
	} {
		t.Run("conf "+name, func(t *testing.T) {
			_, err := ReadConf(strings.NewReader(doc))
			if err == nil {
				t.Fatalf("ReadConf(%s) succeeded", doc)
			}
			wantMalformed(t, "ReadConf", err)
		})
	}

	for _, retryFor := range []string{"0s", "0", "1h30m", "250ms"} {
		doc := `{"path":"p","channel":` + channel + `,"retry_for":"` + retryFor + `"}`
		c, err := ReadConf(strings.NewReader(doc))
		if err != nil || c.RetryFor != retryFor {
			t.Errorf("ReadConf with retry_for %q = %+v, %v, want it accepted", retryFor, c, err)
		}
	}

	for name, doc := range map[string]string{
		"empty input":         ``,
		"not an object":       `"p"`,
		"no path":             `{"args":[],"stdin":""}`,
		"empty path":          `{"path":""}`,
		"null path":           `{"path":null}`,
		"args not a list":     `{"path":"p","args":"a"}`,
		"stdin not base64":    `{"path":"p","stdin":"***"}`,
		"host_key not base64": `{"path":"p","host_key":"***"}`,
		"truncated":           `{"path":"p"`,
	} {
		t.Run("request "+name, func(t *testing.T) {
			_, err := DecodeRequest(strings.NewReader(doc))
			if err == nil {
				t.Fatalf("DecodeRequest(%s) succeeded", doc)
			}
			wantMalformed(t, "DecodeRequest", err)
		})
	}

	q, err := DecodeRequest(strings.NewReader(`{"path":"p"}`))
	if err != nil {
		t.Fatalf("DecodeRequest without args and stdin: %v", err)
	}
	if q.Path != "p" || len(q.Args) != 0 || len(q.Stdin) != 0 || len(q.HostKey) != 0 {
		t.Errorf("DecodeRequest without args and stdin = %+v, want empty values", q)
	}

	for name, doc := range map[string]string{
		"empty input":          ``,
		"not an object":        `7`,
		"no exit_code":         `{"stdout":"","retry":true}`,
		"null exit_code":       `{"exit_code":null}`,
		"fractional exit_code": `{"exit_code":1.5}`,
		"string exit_code":     `{"exit_code":"0"}`,
		"stdout not base64":    `{"exit_code":0,"stdout":"***"}`,
		"truncated":            `{"exit_code":0`,
	} {
		t.Run("reply "+name, func(t *testing.T) {
			_, replyErr := DecodeReply(strings.NewReader(doc))
			if replyErr == nil {
				t.Fatalf("DecodeReply(%s) succeeded", doc)
			}
			wantMalformed(t, "DecodeReply", replyErr)
		})
	}

	p, err := DecodeReply(strings.NewReader(`{"exit_code":0}`))
	if err != nil {
		t.Fatalf("DecodeReply with exit_code 0: %v", err)
	}
	if p.ExitCode != 0 || len(p.Stdout) != 0 || p.Retry {
		t.Errorf("DecodeReply with exit_code 0 = %+v, want the zero Reply", p)
	}

	if !strings.HasPrefix(ErrMalformed.Error(), "helperwire: ") {
		t.Errorf("ErrMalformed = %q, want the prefix \"helperwire: \"", ErrMalformed)
	}
	if _, err := DecodeReply(strings.NewReader(`{}`)); err == nil || !strings.HasPrefix(err.Error(), "helperwire: ") {
		t.Errorf("error = %v, want the prefix \"helperwire: \"", err)
	}
}

// TestMessageLimits checks that a Request, a Reply and a conf file are accepted at exactly their
// size limit and rejected one byte over, that no more than limit plus one byte is read, and that
// a failing reader is reported as itself rather than as a malformed message.
func TestMessageLimits(t *testing.T) {
	const confLimit = 64 << 10
	for name, tc := range map[string]struct {
		base   string
		limit  int
		decode func(io.Reader) error
	}{
		"request": {`{"path":"p"}`, MaxRequest, func(r io.Reader) error { _, err := DecodeRequest(r); return err }},
		"reply":   {`{"exit_code":0}`, MaxReply, func(r io.Reader) error { _, err := DecodeReply(r); return err }},
		"conf":    {validConfJSON, confLimit, func(r io.Reader) error { _, err := ReadConf(r); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			if err := tc.decode(bytes.NewReader(sizedJSON(t, tc.base, tc.limit))); err != nil {
				t.Errorf("an object of %d bytes: %v", tc.limit, err)
			}
			withTail := append(sizedJSON(t, tc.base, tc.limit), "\ntrailing bytes that are not read"...)
			if err := tc.decode(bytes.NewReader(withTail)); err != nil {
				t.Errorf("an object of %d bytes followed by more bytes: %v", tc.limit, err)
			}
			err := tc.decode(bytes.NewReader(sizedJSON(t, tc.base, tc.limit+1)))
			if err == nil {
				t.Fatalf("an object of %d bytes was accepted", tc.limit+1)
			}
			wantMalformed(t, "an object over the limit", err)

			cr := &countingReader{r: io.MultiReader(bytes.NewReader(sizedJSON(t, tc.base, tc.limit+1)), strings.NewReader(strings.Repeat("y", 3*tc.limit)))}
			if err = tc.decode(cr); err == nil {
				t.Error("a stream far over the limit was accepted")
			}
			if cr.n > tc.limit+1 {
				t.Errorf("read %d bytes, want at most %d", cr.n, tc.limit+1)
			}

			err = tc.decode(&failingReader{prefix: tc.base[:3], err: errBoom})
			if !errors.Is(err, errBoom) || errors.Is(err, ErrMalformed) {
				t.Errorf("a failing reader gave %v, want the reader's error only", err)
			}
		})
	}

	if _, err := DecodeChannel(sizedJSON(t, `{"kind":"unix","path":"/s"}`, confLimit)); err != nil {
		t.Errorf("a channel of %d bytes: %v", confLimit, err)
	}
	_, err := DecodeChannel(sizedJSON(t, `{"kind":"unix","path":"/s"}`, confLimit+1))
	wantMalformed(t, "a channel over the limit", err)
}

// TestEncodeRejects checks that the encoders refuse values the decoders would reject and
// messages over the size limits, write nothing then, and report a failing writer as itself.
func TestEncodeRejects(t *testing.T) {
	okChannel := Channel{Kind: "unix", Path: "/s"}
	for name, c := range map[string]Conf{
		"no path":            {Channel: okChannel, RetryFor: "0s"},
		"no channel":         {Path: "p", RetryFor: "0s"},
		"unknown kind":       {Path: "p", Channel: Channel{Kind: "tcp", Path: "/s"}, RetryFor: "0s"},
		"call no service":    {Path: "p", Channel: Channel{Kind: "call", Path: "/c"}, RetryFor: "0s"},
		"no retry_for":       {Path: "p", Channel: okChannel},
		"bad retry_for":      {Path: "p", Channel: okChannel, RetryFor: "soon"},
		"negative retry_for": {Path: "p", Channel: okChannel, RetryFor: "-5m"},
		"over the limit":     {Path: strings.Repeat("p", 64<<10), Channel: okChannel, RetryFor: "0s"},
	} {
		t.Run("conf "+name, func(t *testing.T) {
			var buf bytes.Buffer
			wantMalformed(t, "WriteConf", WriteConf(&buf, c))
			if buf.Len() != 0 {
				t.Errorf("WriteConf wrote %d bytes before failing", buf.Len())
			}
		})
	}

	for name, c := range map[string]Channel{
		"no kind":         {Path: "/s"},
		"unknown kind":    {Kind: "tcp", Path: "/s"},
		"no path":         {Kind: "unix"},
		"call no service": {Kind: "call", Path: "/c"},
		"over the limit":  {Kind: "unix", Path: strings.Repeat("p", 64<<10)},
	} {
		t.Run("channel "+name, func(t *testing.T) {
			b, err := EncodeChannel(c)
			wantMalformed(t, "EncodeChannel", err)
			if b != nil {
				t.Errorf("EncodeChannel returned %q with its error", b)
			}
		})
	}

	var buf bytes.Buffer
	wantMalformed(t, "EncodeRequest without a path", EncodeRequest(&buf, Request{Args: []string{"a"}}))
	wantMalformed(t, "EncodeRequest over the limit", EncodeRequest(&buf, Request{Path: "p", Stdin: make([]byte, MaxRequest)}))
	wantMalformed(t, "EncodeReply over the limit", EncodeReply(&buf, Reply{Stdout: make([]byte, MaxReply)}))
	if buf.Len() != 0 {
		t.Errorf("rejected messages wrote %d bytes", buf.Len())
	}

	var probe bytes.Buffer
	if err := EncodeRequest(&probe, Request{Path: "a"}); err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	atLimit := Request{Path: strings.Repeat("a", MaxRequest-probe.Len()+1)}
	buf.Reset()
	if err := EncodeRequest(&buf, atLimit); err != nil || buf.Len() != MaxRequest {
		t.Errorf("EncodeRequest of exactly %d bytes = %v, wrote %d", MaxRequest, err, buf.Len())
	}
	atLimit.Path += "a"
	buf.Reset()
	wantMalformed(t, "EncodeRequest one byte over", EncodeRequest(&buf, atLimit))

	if err := EncodeRequest(failingWriter{}, Request{Path: "p"}); !errors.Is(err, errBoom) || errors.Is(err, ErrMalformed) {
		t.Errorf("EncodeRequest with a failing writer = %v, want the writer's error only", err)
	}
	if err := EncodeReply(failingWriter{}, Reply{}); !errors.Is(err, errBoom) || errors.Is(err, ErrMalformed) {
		t.Errorf("EncodeReply with a failing writer = %v, want the writer's error only", err)
	}
}
