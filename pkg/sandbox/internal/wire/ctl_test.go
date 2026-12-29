package wire

import (
	"strings"
	"testing"
)

var ctlTestOps = []CtlOp{CtlInput, CtlClose, CtlResize, CtlCancel, CtlDiscard}

// TestCtlRequestRoundTrip checks that every control operation's request survives encoding and
// decoding, a resize keeping its terminal size.
func TestCtlRequestRoundTrip(t *testing.T) {
	for _, op := range ctlTestOps {
		req := CtlRequest{Op: op}
		if op == CtlResize {
			req.TTY = TTYSize{Rows: 24, Cols: 80}
		}
		p, err := EncodeMessage(req)
		if err != nil {
			t.Fatalf("%s: encode: %v", op, err)
		}
		var got CtlRequest
		if err := DecodeMessage(p, &got); err != nil {
			t.Fatalf("%s: decode: %v", op, err)
		}
		if got != req {
			t.Fatalf("%s: got %+v, want %+v", op, got, req)
		}
	}
}

// TestCtlRequestRejects checks that decoding refuses a control request with an unknown or missing
// operation, an invalid or misplaced terminal size, an unknown field or trailing content, and that
// encoding refuses an unknown operation or a resize without a size.
func TestCtlRequestRejects(t *testing.T) {
	cases := map[string]string{
		"unknown op":         `{"op":"kill","tty":{"rows":0,"cols":0}}`,
		"empty op":           `{"tty":{"rows":0,"cols":0}}`,
		"resize no size":     `{"op":"resize"}`,
		"resize zero rows":   `{"op":"resize","tty":{"rows":0,"cols":80}}`,
		"resize zero cols":   `{"op":"resize","tty":{"rows":24,"cols":0}}`,
		"cancel with size":   `{"op":"cancel","tty":{"rows":24,"cols":80}}`,
		"input with size":    `{"op":"input","tty":{"rows":1,"cols":1}}`,
		"unknown field":      `{"op":"cancel","extra":1}`,
		"trailing content":   `{"op":"cancel"} {"op":"cancel"}`,
		"negative dimension": `{"op":"resize","tty":{"rows":-1,"cols":80}}`,
	}
	for name, payload := range cases {
		var got CtlRequest
		if err := DecodeMessage([]byte(payload), &got); err == nil {
			t.Errorf("%s: accepted %s as %+v", name, payload, got)
		}
	}
	if _, err := EncodeMessage(CtlRequest{Op: CtlResize}); err == nil {
		t.Error("encoded a resize without a size")
	}
	if _, err := EncodeMessage(CtlRequest{Op: "kill"}); err == nil {
		t.Error("encoded an unknown operation")
	}
}

// TestCtlResponseRoundTrip checks that every control response survives encoding and decoding, and
// that a response with an unknown code, a negative or misplaced written count, an unknown field or
// trailing content is refused.
func TestCtlResponseRoundTrip(t *testing.T) {
	cases := []struct {
		op   CtlOp
		resp CtlResponse
	}{
		{CtlInput, CtlResponse{Code: CodeOK, Written: 4096}},
		{CtlInput, CtlResponse{Code: CodeFinished}},
		{CtlClose, CtlResponse{Code: CodeInvalid}},
		{CtlResize, CtlResponse{Code: CodeNoTTY}},
		{CtlCancel, CtlResponse{Code: CodeOK}},
		{CtlDiscard, CtlResponse{Code: CodeOK}},
	}
	for _, c := range cases {
		p, err := EncodeCtlResponse(c.op, c.resp)
		if err != nil {
			t.Fatalf("%s %+v: encode: %v", c.op, c.resp, err)
		}
		got, err := DecodeCtlResponse(p, c.op)
		if err != nil {
			t.Fatalf("%s %+v: decode: %v", c.op, c.resp, err)
		}
		if got != c.resp {
			t.Fatalf("%s: got %+v, want %+v", c.op, got, c.resp)
		}
	}
	var viaMessage CtlResponse
	if err := DecodeMessage([]byte(`{"code":"ok","written":3}`), &viaMessage); err != nil || viaMessage.Written != 3 {
		t.Fatalf("DecodeMessage: %+v, %v", viaMessage, err)
	}
	for _, bad := range []string{`{"code":"nope","written":0}`, `{"code":"ok","written":-1}`} {
		var r CtlResponse
		if err := DecodeMessage([]byte(bad), &r); err == nil {
			t.Errorf("DecodeMessage accepted %s", bad)
		}
	}
	for _, bad := range []string{
		`{"code":"ok","written":0,"extra":true}`,
		`{"code":"ok","written":0} {}`,
		`{"code":"","written":0}`,
		`{"code":"ok","written":-5}`,
	} {
		if _, err := DecodeCtlResponse([]byte(bad), CtlInput); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := DecodeCtlResponse([]byte(`{"code":"ok","written":7}`), CtlCancel); err == nil {
		t.Error("accepted a written count on cancel")
	}
	if _, err := DecodeCtlResponse([]byte(`{"code":"ok","written":0}`), "kill"); err == nil {
		t.Error("accepted an unknown operation")
	}
}

// TestCtlResponseCodesPerOp checks that each control operation encodes and decodes only the
// response codes it may answer with, and that the error names the operation.
func TestCtlResponseCodesPerOp(t *testing.T) {
	allCodes := []Code{
		CodeOK, CodeNotFound, CodeNotRegular, CodeIsDirectory, CodePermission, CodeTooLarge,
		CodeMountTarget, CodeStaleGeneration, CodeNoInput, CodeNoTTY, CodeFinished, CodeInvalid,
	}
	allowed := map[CtlOp][]Code{
		CtlInput:   {CodeOK, CodeNoInput, CodeFinished},
		CtlClose:   {CodeOK, CodeNoInput, CodeInvalid, CodeFinished},
		CtlResize:  {CodeOK, CodeNoTTY, CodeInvalid, CodeFinished},
		CtlCancel:  {CodeOK},
		CtlDiscard: {CodeOK},
	}
	for _, op := range ctlTestOps {
		in := map[Code]bool{}
		for _, c := range allowed[op] {
			in[c] = true
		}
		for _, c := range allCodes {
			_, err := EncodeCtlResponse(op, CtlResponse{Code: c})
			if in[c] && err != nil {
				t.Errorf("%s rejects %s: %v", op, c, err)
			}
			if !in[c] && err == nil {
				t.Errorf("%s accepts %s", op, c)
			}
			_, err = DecodeCtlResponse([]byte(`{"code":"`+string(c)+`","written":0}`), op)
			if in[c] != (err == nil) {
				t.Errorf("%s decode of %s: err %v, allowed %v", op, c, err, in[c])
			}
		}
	}
	err := CtlResponse{Code: CodeNoTTY}.ValidateFor(CtlInput)
	if err == nil || !strings.Contains(err.Error(), "input") {
		t.Errorf("error does not name the operation: %v", err)
	}
}
