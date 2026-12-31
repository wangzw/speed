package delivery

import (
	"encoding/json"
	"testing"
	"time"
)

// TestAWSCredentialProcessReply checks that every call is a fetch without a
// host and that the reply is the JSON object with Version 1, the declared
// slots only and Expiration in RFC 3339 UTC when a value expires.
func TestAWSCredentialProcessReply(t *testing.T) {
	a := awsCredentialProcess{}
	for i, r := range []HelperRequest{{}, {Args: []string{"store"}, Stdin: []byte("host=example.com\n")}} {
		if c := a.parse(r); !c.fetch || c.host != "" {
			t.Errorf("request %d: parse = fetch %v, host of %d bytes; want a fetch without a host", i, c.fetch, len(c.host))
		}
	}
	cases := []struct {
		name   string
		slots  map[string]string
		expiry time.Time
		want   string
	}{
		{
			"all with expiry",
			map[string]string{"AccessKeyId": "AK1", "SecretAccessKey": "SK1", "SessionToken": "ST1"},
			answerExpiry,
			`{"Version":1,"AccessKeyId":"AK1","SecretAccessKey":"SK1","SessionToken":"ST1","Expiration":"2026-12-31T04:00:00Z"}` + "\n",
		},
		{
			"no session token",
			map[string]string{"AccessKeyId": "AK1", "SecretAccessKey": "SK1"},
			time.Time{},
			`{"Version":1,"AccessKeyId":"AK1","SecretAccessKey":"SK1"}` + "\n",
		},
		{
			"empty session token",
			map[string]string{"AccessKeyId": "AK1", "SecretAccessKey": "SK1", "SessionToken": ""},
			time.Time{},
			`{"Version":1,"AccessKeyId":"AK1","SecretAccessKey":"SK1","SessionToken":""}` + "\n",
		},
		{
			"undeclared slot",
			map[string]string{"AccessKeyId": "AK1", "Region": "r1"},
			time.Time{},
			`{"Version":1,"AccessKeyId":"AK1"}` + "\n",
		},
		{"no slots", map[string]string{}, time.Time{}, `{"Version":1}` + "\n"},
	}
	for _, c := range cases {
		got, ok := a.reply(valueCall{fetch: true}, c.slots, c.expiry)
		if !ok {
			t.Errorf("%s: reply reports it cannot answer", c.name)
			continue
		}
		answerCheckReply(t, c.name, got, HelperReply{Stdout: []byte(c.want)})
	}

	got, _ := a.reply(valueCall{fetch: true}, map[string]string{"AccessKeyId": "AK1"}, answerExpiry)
	var out struct{ Expiration string }
	if err := json.Unmarshal(got.Stdout, &out); err != nil {
		t.Fatalf("a reply of %d bytes is not JSON", len(got.Stdout))
	}
	exp, err := time.Parse(time.RFC3339, out.Expiration)
	switch {
	case err != nil:
		t.Errorf("Expiration of %d bytes is not RFC 3339", len(out.Expiration))
	case !exp.Equal(answerExpiry):
		t.Errorf("Expiration is %v from the expiry", exp.Sub(answerExpiry))
	case exp.Location() != time.UTC:
		t.Errorf("Expiration is written in %v, want UTC", exp.Location())
	}

	if _, ok := a.reply(valueCall{fetch: true}, map[string]string{"SecretAccessKey": "SK\xff"}, time.Time{}); ok {
		t.Error("a slot that is not UTF-8 is answered, want the reply to report it cannot answer")
	}
}

// TestAWSCredentialProcessNoCredential checks that aws-credential-process
// answers no credential with an empty output and exit code 1.
func TestAWSCredentialProcessNoCredential(t *testing.T) {
	answerCheckReply(t, "aws-credential-process none", awsCredentialProcess{}.none(), HelperReply{ExitCode: 1})
}
