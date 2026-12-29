package wire

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

var msgTestFinished = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func msgTestStatus() *Status {
	return &Status{Reason: "exited", ExitCode: 3, FinishedAt: msgTestFinished, StdoutLength: 10, StderrLength: 2, OOMKilled: true}
}

// msgTestCase pairs a valid message with a constructor of an empty one of its type.
type msgTestCase struct {
	name string
	msg  Message
	zero func() Message
}

func msgTestCases() []msgTestCase {
	return []msgTestCase{
		{"RunRequest", RunRequest{
			Generation: 4, Argv: []string{"/bin/sh", "-c", "echo"}, Dir: "/work", Env: map[string]string{"A": "b"},
			Timeout: time.Minute, CancelGrace: time.Second, RecordLimit: 1 << 20, NoOutput: true, Stdin: true,
			TTY: &TTYSize{Rows: 24, Cols: 80},
		}, func() Message { return new(RunRequest) }},
		{"RunRequestMinimal", RunRequest{Argv: []string{"true"}, CancelGrace: time.Second, RecordLimit: 1}, func() Message { return new(RunRequest) }},
		{"RunResponse", RunResponse{Code: CodeStaleGeneration}, func() Message { return new(RunResponse) }},
		{"StatusRequest", StatusRequest{Commands: []StatusQuery{{ID: "a"}, {ID: "b", PastGrace: true}}}, func() Message { return new(StatusRequest) }},
		{"StatusResponse", StatusResponse{Commands: []CommandStatus{
			{ID: "a", Running: true},
			{ID: "b", Status: msgTestStatus()},
		}}, func() Message { return new(StatusResponse) }},
		{"InputRequest", InputRequest{Close: true}, func() Message { return new(InputRequest) }},
		{"InputResponse", InputResponse{Code: CodeOK, Written: 99}, func() Message { return new(InputResponse) }},
		{"ResizeRequest", ResizeRequest{TTY: TTYSize{Rows: 1, Cols: 2}}, func() Message { return new(ResizeRequest) }},
		{"SimpleResponse", SimpleResponse{Code: CodeNoTTY}, func() Message { return new(SimpleResponse) }},
		{"CancelRequest", CancelRequest{}, func() Message { return new(CancelRequest) }},
		{"DiscardRequest", DiscardRequest{}, func() Message { return new(DiscardRequest) }},
		{"OutputRequest", OutputRequest{Stream: StderrDir, Offset: 7, Follow: true}, func() Message { return new(OutputRequest) }},
		{"ReadFileRequest", ReadFileRequest{Path: "/etc/hosts", Limit: 100}, func() Message { return new(ReadFileRequest) }},
		{"ReadFileResponse", ReadFileResponse{Code: CodeOK, Size: 12}, func() Message { return new(ReadFileResponse) }},
		{"WriteFileRequest", WriteFileRequest{Path: "/tmp/x", Size: 5, Limit: 10}, func() Message { return new(WriteFileRequest) }},
		{"WriteFileResponse", WriteFileResponse{Code: CodeMountTarget}, func() Message { return new(WriteFileResponse) }},
	}
}

// runWith returns a valid RunRequest changed by mod.
func runWith(mod func(*RunRequest)) RunRequest {
	r := RunRequest{Argv: []string{"a"}, CancelGrace: time.Second, RecordLimit: 1}
	mod(&r)
	return r
}

// TestMessagesRoundTrip checks that every message type survives encoding and decoding unchanged.
func TestMessagesRoundTrip(t *testing.T) {
	for _, tc := range msgTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			p, err := EncodeMessage(tc.msg)
			if err != nil {
				t.Fatalf("EncodeMessage: %v", err)
			}
			got := tc.zero()
			if err := DecodeMessage(p, got); err != nil {
				t.Fatalf("DecodeMessage(%s): %v", p, err)
			}
			if !reflect.DeepEqual(reflect.ValueOf(got).Elem().Interface(), tc.msg) {
				t.Fatalf("round trip = %#v, want %#v", got, tc.msg)
			}
		})
	}
}

// TestMessagesRejectUnknownFields checks that decoding any message type, including the status
// nested in a status response, refuses unknown fields and trailing content.
func TestMessagesRejectUnknownFields(t *testing.T) {
	for _, tc := range msgTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			p, err := EncodeMessage(tc.msg)
			if err != nil {
				t.Fatal(err)
			}
			withExtra := append(append([]byte{}, p[:len(p)-1]...), []byte(`,"surprise":1}`)...)
			if err := DecodeMessage(withExtra, tc.zero()); err == nil {
				t.Fatalf("unknown field accepted: %s", withExtra)
			}
			if err := DecodeMessage(append(append([]byte{}, p...), []byte(` {}`)...), tc.zero()); err == nil {
				t.Fatal("trailing content accepted")
			}
		})
	}
	t.Run("CommandStatus", func(t *testing.T) {
		p := `{"commands":[{"id":"a","running":true,"surprise":1}]}`
		if err := DecodeMessage([]byte(p), new(StatusResponse)); err == nil {
			t.Fatal("unknown field inside a command status accepted")
		}
	})
	t.Run("Status", func(t *testing.T) {
		p := `{"commands":[{"id":"a","running":false,"status":{"reason":"exited","exit_code":0,` +
			`"finished_at":"2026-12-29T10:00:00Z","stdout_length":0,"stderr_length":0,"oom_killed":false,"x":1}}]}`
		if err := DecodeMessage([]byte(p), new(StatusResponse)); err == nil {
			t.Fatal("unknown field inside a status accepted")
		}
	})
}

// TestMessagesRejectMissingFields checks that decoding a message refuses a payload that lacks a
// required field, or a command status that does not hold exactly one of running and a complete
// status.
func TestMessagesRejectMissingFields(t *testing.T) {
	for name, tc := range map[string]struct {
		payload string
		msg     Message
	}{
		"run without argv":              {`{"generation":1,"cancel_grace":1,"record_limit":1}`, new(RunRequest)},
		"run with empty argv":           {`{"argv":[],"cancel_grace":1,"record_limit":1}`, new(RunRequest)},
		"run with empty program":        {`{"argv":[""],"cancel_grace":1,"record_limit":1}`, new(RunRequest)},
		"run without cancel_grace":      {`{"argv":["a"],"record_limit":1}`, new(RunRequest)},
		"run without record_limit":      {`{"argv":["a"],"cancel_grace":1000000000}`, new(RunRequest)},
		"run response without code":     {`{}`, new(RunResponse)},
		"status without commands":       {`{}`, new(StatusRequest)},
		"status query without id":       {`{"commands":[{"past_grace":true}]}`, new(StatusRequest)},
		"status response without id":    {`{"commands":[{"running":true}]}`, new(StatusResponse)},
		"command with neither":          {`{"commands":[{"id":"a","running":false}]}`, new(StatusResponse)},
		"command with both":             {`{"commands":[{"id":"a","running":true,"status":{"reason":"lost","exit_code":0,"finished_at":"2026-12-29T10:00:00Z","stdout_length":0,"stderr_length":0,"oom_killed":false}}]}`, new(StatusResponse)},
		"command with incomplete state": {`{"commands":[{"id":"a","running":false,"status":{"reason":"lost"}}]}`, new(StatusResponse)},
		"input response without code":   {`{"written":1}`, new(InputResponse)},
		"resize without tty":            {`{}`, new(ResizeRequest)},
		"simple response without code":  {`{}`, new(SimpleResponse)},
		"output without stream":         {`{"offset":0}`, new(OutputRequest)},
		"read-file without path":        {`{"limit":1}`, new(ReadFileRequest)},
		"read-file without limit":       {`{"path":"/a"}`, new(ReadFileRequest)},
		"write-file without limit":      {`{"path":"/a","size":1}`, new(WriteFileRequest)},
		"read-file response no code":    {`{"size":1}`, new(ReadFileResponse)},
		"write-file without path":       {`{"size":1,"limit":1}`, new(WriteFileRequest)},
		"write-file response no code":   {`{}`, new(WriteFileResponse)},
	} {
		t.Run(name, func(t *testing.T) {
			if err := DecodeMessage([]byte(tc.payload), tc.msg); err == nil {
				t.Fatalf("accepted %s", tc.payload)
			}
		})
	}
}

// TestMessagesRejectOutOfRange checks that encoding refuses messages with out-of-range or malformed
// values, and that decoding refuses negative, zero or oversized numbers.
func TestMessagesRejectOutOfRange(t *testing.T) {
	tooLong := strings.Repeat("x", maxCommandIDLen+1)
	var queries []StatusQuery
	for range MaxStatusCommands + 1 {
		queries = append(queries, StatusQuery{ID: "a"})
	}
	for name, m := range map[string]Message{
		"negative generation":       runWith(func(r *RunRequest) { r.Generation = -1 }),
		"negative timeout":          runWith(func(r *RunRequest) { r.Timeout = -1 }),
		"negative cancel grace":     runWith(func(r *RunRequest) { r.CancelGrace = -1 }),
		"zero cancel grace":         runWith(func(r *RunRequest) { r.CancelGrace = 0 }),
		"negative record limit":     runWith(func(r *RunRequest) { r.RecordLimit = -1 }),
		"zero record limit":         runWith(func(r *RunRequest) { r.RecordLimit = 0 }),
		"zero rows":                 runWith(func(r *RunRequest) { r.TTY = &TTYSize{Cols: 80} }),
		"zero cols":                 runWith(func(r *RunRequest) { r.TTY = &TTYSize{Rows: 24} }),
		"NUL in argv":               runWith(func(r *RunRequest) { r.Argv = []string{"a\x00"} }),
		"NUL in dir":                runWith(func(r *RunRequest) { r.Dir = "/\x00" }),
		"empty env name":            runWith(func(r *RunRequest) { r.Env = map[string]string{"": "v"} }),
		"env name with equals":      runWith(func(r *RunRequest) { r.Env = map[string]string{"A=B": "v"} }),
		"NUL in env value":          runWith(func(r *RunRequest) { r.Env = map[string]string{"A": "\x00"} }),
		"query id with slash":       StatusRequest{Commands: []StatusQuery{{ID: "a/b"}}},
		"query id dot dot":          StatusRequest{Commands: []StatusQuery{{ID: ".."}}},
		"query id too long":         StatusRequest{Commands: []StatusQuery{{ID: tooLong}}},
		"too many queries":          StatusRequest{Commands: queries},
		"status id too long":        StatusResponse{Commands: []CommandStatus{{ID: tooLong, Running: true}}},
		"negative written":          InputResponse{Code: CodeOK, Written: -1},
		"resize zero rows":          ResizeRequest{TTY: TTYSize{Cols: 1}},
		"resize zero cols":          ResizeRequest{TTY: TTYSize{Rows: 1}},
		"output stream elsewhere":   OutputRequest{Stream: "stdin"},
		"output negative offset":    OutputRequest{Stream: StdoutDir, Offset: -1},
		"read-file negative limit":  ReadFileRequest{Path: "/a", Limit: -1},
		"read-file zero limit":      ReadFileRequest{Path: "/a"},
		"read-file NUL path":        ReadFileRequest{Path: "/a\x00", Limit: 1},
		"read-file negative size":   ReadFileResponse{Code: CodeOK, Size: -1},
		"write-file negative size":  WriteFileRequest{Path: "/a", Size: -1, Limit: 1},
		"write-file negative limit": WriteFileRequest{Path: "/a", Limit: -1},
		"write-file zero limit":     WriteFileRequest{Path: "/a"},
		"write-file NUL path":       WriteFileRequest{Path: "/a\x00", Limit: 1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeMessage(m); err == nil {
				t.Fatal("EncodeMessage accepted it")
			}
		})
	}
	for name, tc := range map[string]struct {
		payload string
		msg     Message
	}{
		"negative generation": {`{"generation":-1,"argv":["a"],"cancel_grace":1,"record_limit":1}`, new(RunRequest)},
		"negative offset":     {`{"stream":"stdout","offset":-1}`, new(OutputRequest)},
		"zero size terminal":  {`{"tty":{"rows":0,"cols":0}}`, new(ResizeRequest)},
		"rows above uint16":   {`{"tty":{"rows":70000,"cols":1}}`, new(ResizeRequest)},
		"negative written":    {`{"code":"ok","written":-5}`, new(InputResponse)},
		"negative file size":  {`{"code":"ok","size":-5}`, new(ReadFileResponse)},
		"negative limit":      {`{"path":"/a","size":1,"limit":-1}`, new(WriteFileRequest)},
	} {
		t.Run("decode "+name, func(t *testing.T) {
			if err := DecodeMessage([]byte(tc.payload), tc.msg); err == nil {
				t.Fatalf("accepted %s", tc.payload)
			}
		})
	}
}

// TestCodeSetIsClosed checks that the response codes are exactly the twelve listed, each valid, and
// that any other or non-string code is refused on validation, decoding and encoding.
func TestCodeSetIsClosed(t *testing.T) {
	all := []Code{
		CodeOK, CodeNotFound, CodeNotRegular, CodeIsDirectory, CodePermission, CodeTooLarge,
		CodeMountTarget, CodeStaleGeneration, CodeNoInput, CodeNoTTY, CodeFinished, CodeInvalid,
	}
	if len(all) != 12 {
		t.Fatalf("%d codes, want 12", len(all))
	}
	seen := map[Code]bool{}
	for _, c := range all {
		if seen[c] {
			t.Errorf("code %q listed twice", c)
		}
		seen[c] = true
		if err := c.Validate(); err != nil {
			t.Errorf("code %q: %v", c, err)
		}
		if err := DecodeMessage([]byte(`{"code":"`+string(c)+`"}`), new(SimpleResponse)); err != nil {
			t.Errorf("decoding code %q: %v", c, err)
		}
	}
	for _, c := range []Code{"", "destroyed", "OK", "ok ", "unknown"} {
		if err := c.Validate(); err == nil {
			t.Errorf("code %q accepted", c)
		}
		if err := DecodeMessage([]byte(`{"code":"`+string(c)+`"}`), new(SimpleResponse)); err == nil {
			t.Errorf("decoding code %q accepted", c)
		}
		if _, err := EncodeMessage(SimpleResponse{Code: c}); err == nil {
			t.Errorf("encoding code %q accepted", c)
		}
	}
	if err := DecodeMessage([]byte(`{"code":7}`), new(SimpleResponse)); err == nil {
		t.Error("a numeric code accepted")
	}
}

// TestStatusResponseFitsHeaderLimit checks that a status response holding the most commands, each
// with the longest ID, cause and largest values, still fits in a header frame, so a status query
// can never overflow it.
func TestStatusResponseFitsHeaderLimit(t *testing.T) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
	for i := 0; i < len(charset); i++ {
		id := charset[i : i+1]
		p, err := json.Marshal(id)
		if err != nil || len(p) != len(id)+2 {
			t.Fatalf("a legal ID byte %q encodes to %s, want it unescaped", id, p)
		}
	}
	id := strings.Repeat(charset, maxCommandIDLen/len(charset)+1)[:maxCommandIDLen]
	if p, err := json.Marshal(id); err != nil || len(p) != maxCommandIDLen+2 {
		t.Fatalf("the longest legal ID encodes to %d bytes, want %d", len(p), maxCommandIDLen+2)
	}
	finished := time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)
	for name, c := range map[string]CommandStatus{
		"lost with the longest cause": {ID: id, LostCause: LostCauseSupervisorGone, Status: &Status{
			Reason: "lost", ExitCode: 255, FinishedAt: finished, StdoutLength: 1<<63 - 1, StderrLength: 1<<63 - 1,
		}},
		"cancelled": {ID: id, Status: &Status{
			Reason: "cancelled", ExitCode: 255, FinishedAt: finished,
			StdoutLength: 1<<63 - 1, StderrLength: 1<<63 - 1,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			resp := StatusResponse{}
			for range MaxStatusCommands {
				resp.Commands = append(resp.Commands, c)
			}
			one, err := EncodeMessage(StatusResponse{Commands: []CommandStatus{c}})
			if err != nil {
				t.Fatal(err)
			}
			if len(one) >= 512 {
				t.Fatalf("one command status encodes to %d bytes, want under 512", len(one))
			}
			p, err := EncodeMessage(resp)
			if err != nil {
				t.Fatal(err)
			}
			if len(p) > MaxHeaderPayload {
				t.Fatalf("%d command statuses encode to %d bytes, over MaxHeaderPayload %d", MaxStatusCommands, len(p), MaxHeaderPayload)
			}
			var back StatusResponse
			if err := DecodeMessage(p, &back); err != nil {
				t.Fatalf("decoding the full response: %v", err)
			}
			if len(back.Commands) != MaxStatusCommands {
				t.Fatalf("decoded %d commands", len(back.Commands))
			}
		})
	}
}

// TestCommandStatusLostCause checks that the lost cause is present only on a lost command status
// and only with a known value, on encoding and decoding.
func TestCommandStatusLostCause(t *testing.T) {
	lost := &Status{Reason: "lost", FinishedAt: msgTestFinished}
	for _, cause := range []string{"", LostCauseNotStarted, LostCauseSupervisorGone} {
		resp := StatusResponse{Commands: []CommandStatus{{ID: "a", Status: lost, LostCause: cause}}}
		p, err := EncodeMessage(resp)
		if err != nil {
			t.Fatalf("cause %q: %v", cause, err)
		}
		if has := strings.Contains(string(p), "lost_cause"); has != (cause != "") {
			t.Errorf("cause %q: key lost_cause present %v in %s", cause, has, p)
		}
		var back StatusResponse
		if err := DecodeMessage(p, &back); err != nil {
			t.Fatalf("cause %q: decoding %s: %v", cause, p, err)
		}
		if !reflect.DeepEqual(back, resp) {
			t.Errorf("cause %q: round trip = %#v, want %#v", cause, back, resp)
		}
	}
	exited := msgTestStatus()
	for name, c := range map[string]CommandStatus{
		"unknown cause":          {ID: "a", Status: lost, LostCause: "timeout"},
		"cause in another case":  {ID: "a", Status: lost, LostCause: "Not-Started"},
		"cause on a running one": {ID: "a", Running: true, LostCause: LostCauseNotStarted},
		"cause on an exited one": {ID: "a", Status: exited, LostCause: LostCauseSupervisorGone},
		"cause without a status": {ID: "a", LostCause: LostCauseNotStarted},
	} {
		if _, err := EncodeMessage(StatusResponse{Commands: []CommandStatus{c}}); err == nil {
			t.Errorf("%s: encoding accepted it", name)
		}
	}
	const lostJSON = `{"reason":"lost","exit_code":0,"finished_at":"2026-12-29T10:00:00Z","stdout_length":0,"stderr_length":0,"oom_killed":false}`
	for name, p := range map[string]string{
		"unknown cause":          `{"commands":[{"id":"a","running":false,"status":` + lostJSON + `,"lost_cause":"timeout"}]}`,
		"cause on a running one": `{"commands":[{"id":"a","running":true,"lost_cause":"not-started"}]}`,
		"cause on an exited one": `{"commands":[{"id":"a","running":false,"status":{"reason":"exited","exit_code":0,"finished_at":"2026-12-29T10:00:00Z","stdout_length":0,"stderr_length":0,"oom_killed":false},"lost_cause":"supervisor-gone"}]}`,
		"numeric cause":          `{"commands":[{"id":"a","running":false,"status":` + lostJSON + `,"lost_cause":1}]}`,
	} {
		if err := DecodeMessage([]byte(p), new(StatusResponse)); err == nil {
			t.Errorf("%s: decoding accepted %s", name, p)
		}
	}
}

// TestAckPayload checks that an acknowledgement offset survives encoding and decoding as eight
// big-endian bytes and that any other length or a negative offset is refused.
func TestAckPayload(t *testing.T) {
	for _, n := range []int64{0, 1, 65536, 1<<63 - 1} {
		got, err := DecodeAck(EncodeAck(n))
		if err != nil || got != n {
			t.Errorf("DecodeAck(EncodeAck(%d)) = %d, %v", n, got, err)
		}
	}
	if p := EncodeAck(258); !reflect.DeepEqual(p, []byte{0, 0, 0, 0, 0, 0, 1, 2}) {
		t.Errorf("EncodeAck(258) = %v, want 8 bytes big-endian", p)
	}
	for name, p := range map[string][]byte{
		"empty":    nil,
		"short":    make([]byte, 7),
		"long":     make([]byte, 9),
		"negative": EncodeAck(-1),
		"min":      {0x80, 0, 0, 0, 0, 0, 0, 0},
	} {
		if _, err := DecodeAck(p); err == nil {
			t.Errorf("%s ack payload accepted", name)
		}
	}
}

// TestOutputChunkPayload checks that an output chunk survives encoding and decoding as a big-endian
// offset followed by the data and that a short payload or negative offset is refused.
func TestOutputChunkPayload(t *testing.T) {
	for _, tc := range []struct {
		offset int64
		data   []byte
	}{{0, nil}, {0, []byte("x")}, {1 << 40, []byte("hello\x00world")}, {1<<63 - 1, []byte{}}} {
		off, data, err := DecodeOutputChunk(EncodeOutputChunk(tc.offset, tc.data))
		if err != nil || off != tc.offset || string(data) != string(tc.data) {
			t.Errorf("round trip of %d %q = %d %q, %v", tc.offset, tc.data, off, data, err)
		}
	}
	if p := EncodeOutputChunk(258, []byte("ab")); !reflect.DeepEqual(p, []byte{0, 0, 0, 0, 0, 0, 1, 2, 'a', 'b'}) {
		t.Errorf("EncodeOutputChunk = %v, want 8 bytes big-endian then the data", p)
	}
	for name, p := range map[string][]byte{
		"empty":    nil,
		"short":    make([]byte, 7),
		"negative": EncodeOutputChunk(-1, []byte("a")),
	} {
		if _, _, err := DecodeOutputChunk(p); err == nil {
			t.Errorf("%s output payload accepted", name)
		}
	}
}
