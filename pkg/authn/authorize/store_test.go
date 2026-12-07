package authorize

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/kv"
	kvmemory "github.com/vislake/speed/pkg/kv/memory"
)

type noConfig struct{}

func (noConfig) Decode(string, any) error { return nil }

func memoryKV(t *testing.T) kv.KV {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(noConfig{}, config.ModuleName)
	reg.Register(kvmemory.Module())
	if err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{kvmemory.ModuleName},
	}); err != nil {
		t.Fatalf("assembling the in-memory key-value store: %v", err)
	}
	store, err := core.Resolve[kv.KV](reg)
	if err != nil {
		t.Fatalf("resolving the in-memory key-value store: %v", err)
	}
	return store
}

func newTestStore(t *testing.T) *store {
	t.Helper()
	return newStore(memoryKV(t))
}

func samplePending() pendingRequest {
	return pendingRequest{
		ClientID:      "example-cli",
		ClientName:    "Example CLI",
		SelfDescribed: false,
		RedirectURI:   "http://127.0.0.1:7777/callback",
		CodeChallenge: "0123456789012345678901234567890123456789012",
		State:         "state-1",
		Resource:      "https://api.example.com",
	}
}

func sampleCode(phase string) codeRecord {
	return codeRecord{
		Phase:         phase,
		ClientID:      "example-cli",
		ClientName:    "Example CLI",
		RedirectURI:   "http://127.0.0.1:7777/callback",
		CodeChallenge: "0123456789012345678901234567890123456789012",
		Resource:      "https://api.example.com",
		Account:       "acct-1",
		Methods:       []authn.Method{authn.MethodPassword},
		Assurance:     authn.AssuranceSingle,
		AuthTime:      time.Unix(1700000000, 0).UTC(),
		Provider:      "password",
		Attributes:    map[string]string{"idp.email": "a@example.com"},
	}
}

// A pending request round-trips and only one take wins.
func TestThePendingRequestRoundTripsAndIsTakenOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	id, err := s.createPending(ctx, samplePending())
	if err != nil {
		t.Fatalf("createPending: %v", err)
	}
	got, err := s.readPending(ctx, id)
	if err != nil {
		t.Fatalf("readPending: %v", err)
	}
	if got != samplePending() {
		t.Fatalf("readPending returned %+v, want %+v", got, samplePending())
	}

	taken, err := s.takePending(ctx, id)
	if err != nil {
		t.Fatalf("takePending: %v", err)
	}
	if taken != samplePending() {
		t.Fatalf("takePending returned %+v, want %+v", taken, samplePending())
	}
	if _, err := s.readPending(ctx, id); !errors.Is(err, authn.ErrAuthorizeRequestInvalid) {
		t.Fatalf("readPending after a take: %v, want ErrAuthorizeRequestInvalid", err)
	}
	if _, err := s.takePending(ctx, id); !errors.Is(err, authn.ErrAuthorizeRequestInvalid) {
		t.Fatalf("second takePending: %v, want ErrAuthorizeRequestInvalid", err)
	}
}

// Concurrent takes have exactly one winner.
func TestTwoConcurrentTakesHaveOneWinner(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, err := s.createPending(ctx, samplePending())
	if err != nil {
		t.Fatalf("createPending: %v", err)
	}

	const takers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	wins := make(chan pendingRequest, takers)
	failures := make(chan error, takers)
	for range takers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got, err := s.takePending(ctx, id)
			if err != nil {
				failures <- err
				return
			}
			wins <- got
		}()
	}
	close(start)
	wg.Wait()
	close(wins)
	close(failures)

	for err := range failures {
		if !errors.Is(err, authn.ErrAuthorizeRequestInvalid) {
			t.Fatalf("a losing take reported %v, want ErrAuthorizeRequestInvalid", err)
		}
	}
	if n := len(wins); n != 1 {
		t.Fatalf("%d takes won, want exactly 1", n)
	}
}

// An expired pending request cannot be taken.
func TestAnExpiredPendingRequestCannotBeTaken(t *testing.T) {
	s := newTestStore(t)
	s.pendingTTL = 20 * time.Millisecond
	ctx := context.Background()
	id, err := s.createPending(ctx, samplePending())
	if err != nil {
		t.Fatalf("createPending: %v", err)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := s.takePending(ctx, id); !errors.Is(err, authn.ErrAuthorizeRequestInvalid) {
		t.Fatalf("takePending after the expiry: %v, want ErrAuthorizeRequestInvalid", err)
	}
}

// The code record is keyed by the SHA-256 of the code, not the raw code.
func TestTheCodeKeyIsTheSHA256OfTheCode(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	code := "a-code-value"
	if err := s.writeCode(ctx, code, sampleCode(phaseIssued)); err != nil {
		t.Fatalf("writeCode: %v", err)
	}
	digest := sha256.Sum256([]byte(code))
	want := codeKeyPrefix + base64.RawURLEncoding.EncodeToString(digest[:])
	raw, present, err := s.kv.Get(ctx, want)
	if err != nil || !present {
		t.Fatalf("Get under the digest key: present=%v err=%v", present, err)
	}
	if len(raw) == 0 {
		t.Fatal("the code record was stored empty")
	}
	if _, present, _ := s.kv.Get(ctx, code); present {
		t.Fatal("the raw code is its own key; the record must be stored under its digest")
	}
}

// A code record advances to exchanging and then redeemed.
func TestTheCodeRecordAdvancesThroughItsPhases(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	code := "code-1"
	if err := s.writeCode(ctx, code, sampleCode(phaseIssued)); err != nil {
		t.Fatalf("writeCode: %v", err)
	}

	rec, raw, state, err := s.beginExchange(ctx, code)
	if err != nil || state != exchangeWon {
		t.Fatalf("beginExchange = (%v, %v), want exchangeWon", state, err)
	}
	if rec.Phase != phaseExchanging {
		t.Fatalf("the record after beginExchange is in phase %q, want %q", rec.Phase, phaseExchanging)
	}
	won, err := s.finishExchange(ctx, code, raw, rec, "session-1")
	if err != nil || !won {
		t.Fatalf("finishExchange = (%v, %v), want true", won, err)
	}

	rec, _, state, err = s.beginExchange(ctx, code)
	if err != nil || state != exchangeRedeemed {
		t.Fatalf("beginExchange on a redeemed code = (%v, %v), want exchangeRedeemed", state, err)
	}
	if rec.Session != "session-1" {
		t.Fatalf("the redeemed record carries session %q, want session-1", rec.Session)
	}
}

// An advance keeps the expiry the code was written with.
func TestACodeAdvanceKeepsTheOriginalExpiry(t *testing.T) {
	s := newTestStore(t)
	s.codeTTL = 120 * time.Millisecond
	ctx := context.Background()
	code := "code-expiry"
	if err := s.writeCode(ctx, code, sampleCode(phaseIssued)); err != nil {
		t.Fatalf("writeCode: %v", err)
	}
	rec, raw, state, err := s.beginExchange(ctx, code)
	if err != nil || state != exchangeWon {
		t.Fatalf("beginExchange = (%v, %v), want exchangeWon", state, err)
	}
	if won, err := s.finishExchange(ctx, code, raw, rec, "session-1"); err != nil || !won {
		t.Fatalf("finishExchange = (%v, %v), want true", won, err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, _, err := s.loadCode(ctx, code); !errors.Is(err, authn.ErrInvalidGrant) {
		t.Fatalf("loadCode past the original expiry: %v, want ErrInvalidGrant", err)
	}
}

// Concurrent exchanges have one winner and leave the record reused.
func TestTwoConcurrentExchangesHaveOneWinner(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	code := "code-race"
	if err := s.writeCode(ctx, code, sampleCode(phaseIssued)); err != nil {
		t.Fatalf("writeCode: %v", err)
	}

	const exchangers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	wins := make(chan struct{}, exchangers)
	failures := make(chan error, exchangers)
	for i := range exchangers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, _, state, err := s.beginExchange(ctx, code)
			if err != nil {
				failures <- err
				return
			}
			if state == exchangeWon {
				wins <- struct{}{}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(wins)
	close(failures)
	for err := range failures {
		t.Fatalf("a concurrent beginExchange failed: %v", err)
	}
	if n := len(wins); n != 1 {
		t.Fatalf("%d exchanges won the issued record, want exactly 1", n)
	}

	rec, _, state, err := s.beginExchange(ctx, code)
	if err != nil {
		t.Fatalf("beginExchange after the race: %v", err)
	}
	if state != exchangeReused {
		t.Fatalf("the contested record is in state %v, want exchangeReused (phase %q)", state, rec.Phase)
	}
}

// Concurrent finishes have exactly one winner.
func TestTwoConcurrentFinishesHaveOneWinner(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	code := "code-finish-race"
	if err := s.writeCode(ctx, code, sampleCode(phaseIssued)); err != nil {
		t.Fatalf("writeCode: %v", err)
	}
	rec, raw, state, err := s.beginExchange(ctx, code)
	if err != nil || state != exchangeWon {
		t.Fatalf("beginExchange = (%v, %v), want exchangeWon", state, err)
	}

	const finishers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	wins := make(chan struct{}, finishers)
	for i := range finishers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			won, err := s.finishExchange(ctx, code, raw, rec, authn.SessionID("session-"+string(rune('a'+i))))
			if err != nil {
				t.Errorf("finishExchange: %v", err)
				return
			}
			if won {
				wins <- struct{}{}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(wins)
	if n := len(wins); n != 1 {
		t.Fatalf("%d finishes won, want exactly 1", n)
	}
}

// beginExchange reports the state each phase stands for.
func TestBeginExchangeReportsEveryPhase(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		phase string
		want  exchangeState
	}{
		{"issued", phaseIssued, exchangeWon},
		{"exchanging", phaseExchanging, exchangeReused},
		{"redeemed", phaseRedeemed, exchangeRedeemed},
		{"reused", phaseReused, exchangeReused},
		{"spent", phaseSpent, exchangeSpent},
		{"unknown", "elsewhere", exchangeSpent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			code := "code-" + tc.name
			if err := s.writeCode(ctx, code, sampleCode(tc.phase)); err != nil {
				t.Fatalf("writeCode: %v", err)
			}
			_, _, state, err := s.beginExchange(ctx, code)
			if err != nil {
				t.Fatalf("beginExchange: %v", err)
			}
			if state != tc.want {
				t.Fatalf("beginExchange reported %v, want %v", state, tc.want)
			}
		})
	}

	t.Run("absent", func(t *testing.T) {
		s := newTestStore(t)
		_, _, state, err := s.beginExchange(ctx, "no-such-code")
		if err != nil {
			t.Fatalf("beginExchange: %v", err)
		}
		if state != exchangeGone {
			t.Fatalf("beginExchange reported %v, want exchangeGone", state)
		}
	})
}

// A store failure is ErrUnavailable on every operation.
func TestAStoreFailureIsUnavailable(t *testing.T) {
	ctx := context.Background()
	broken := brokenKV{}
	s := newStore(broken)

	if _, err := s.createPending(ctx, samplePending()); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("createPending on a broken store: %v, want ErrUnavailable", err)
	}
	if _, err := s.readPending(ctx, "id"); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("readPending on a broken store: %v, want ErrUnavailable", err)
	}
	if _, err := s.takePending(ctx, "id"); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("takePending on a broken store: %v, want ErrUnavailable", err)
	}
	if err := s.writeCode(ctx, "code", sampleCode(phaseIssued)); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("writeCode on a broken store: %v, want ErrUnavailable", err)
	}
	if _, _, _, err := s.beginExchange(ctx, "code"); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("beginExchange on a broken store: %v, want ErrUnavailable", err)
	}
}

// TestTheRecordTtlsAndIdentifiersAreTheDesigns pins the pending request's ten
// minutes, the code's sixty seconds and the 32-byte identifiers.
func TestTheRecordTtlsAndIdentifiersAreTheDesigns(t *testing.T) {
	if defaultPendingTTL != 10*time.Minute {
		t.Errorf("defaultPendingTTL = %v, want 10m", defaultPendingTTL)
	}
	if defaultCodeTTL != 60*time.Second {
		t.Errorf("defaultCodeTTL = %v, want 60s", defaultCodeTTL)
	}

	recorder := &recordingKV{}
	s := newStore(recorder)
	recorder.KV = memoryKV(t)
	ctx := context.Background()
	id, err := s.createPending(ctx, samplePending())
	if err != nil {
		t.Fatalf("createPending: %v", err)
	}
	if writeErr := s.writeCode(ctx, "code", sampleCode(phaseIssued)); writeErr != nil {
		t.Fatalf("writeCode: %v", writeErr)
	}
	if got := recorder.ttlOf(pendingKeyPrefix); got != 10*time.Minute {
		t.Errorf("the pending request's TTL = %v, want 10m", got)
	}
	if got := recorder.ttlOf(codeKeyPrefix); got != 60*time.Second {
		t.Errorf("the code record's TTL = %v, want 60s", got)
	}

	if len(id) != 43 {
		t.Errorf("the request identifier is %d characters, want 43", len(id))
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || len(raw) != 32 {
		t.Errorf("the request identifier decodes to %d bytes (err %v), want 32", len(raw), err)
	}
	code, err := newOpaque()
	if err != nil {
		t.Fatalf("newOpaque: %v", err)
	}
	codeRaw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil || len(codeRaw) != 32 {
		t.Errorf("the code decodes to %d bytes (err %v), want 32", len(codeRaw), err)
	}
	if code == id {
		t.Error("two identifiers are equal; the source is not random")
	}
}

// TestATakeWhoseSwapFailsIsUnavailable holds a compare-and-swap failure while
// claiming a request to the unavailable answer, and leaves the request in place.
func TestATakeWhoseSwapFailsIsUnavailable(t *testing.T) {
	ctx := context.Background()
	s := newStore(&casFailingKV{KV: memoryKV(t)})
	id, err := s.createPending(ctx, samplePending())
	if err != nil {
		t.Fatalf("createPending: %v", err)
	}
	if _, err := s.takePending(ctx, id); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("takePending with a failing swap: %v, want ErrUnavailable", err)
	}
	if _, err := s.readPending(ctx, id); err != nil {
		t.Fatalf("the request was taken despite the failing swap: %v", err)
	}
}

// recordingKV records the expiry of every write.
type recordingKV struct {
	kv.KV

	mu   sync.Mutex
	sets []kvSet
}

type kvSet struct {
	key string
	ttl time.Duration
}

func (r *recordingKV) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	r.mu.Lock()
	r.sets = append(r.sets, kvSet{key: key, ttl: ttl})
	r.mu.Unlock()
	return r.KV.Set(ctx, key, value, ttl)
}

func (r *recordingKV) ttlOf(prefix string) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, set := range r.sets {
		if strings.HasPrefix(set.key, prefix) {
			return set.ttl
		}
	}
	return 0
}

func (r *recordingKV) setKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make([]string, len(r.sets))
	for i, set := range r.sets {
		keys[i] = set.key
	}
	return keys
}

// TestAPersistentSwapFaultEndsTheExchange pins the retry loop's bound: with a
// store whose compare-and-swap always fails, beginning an exchange of an issued
// or an exchanging record returns unavailable instead of retrying forever.
func TestAPersistentSwapFaultEndsTheExchange(t *testing.T) {
	ctx := context.Background()
	for _, phase := range []string{phaseIssued, phaseExchanging} {
		t.Run(phase, func(t *testing.T) {
			counting := &countingCASFailingKV{casFailingKV: casFailingKV{KV: memoryKV(t)}, t: t, bound: 16}
			s := newStore(counting)
			code := "code-fault-" + phase
			if err := s.writeCode(ctx, code, sampleCode(phase)); err != nil {
				t.Fatalf("writeCode: %v", err)
			}
			if _, _, _, err := s.beginExchange(ctx, code); !errors.Is(err, authn.ErrUnavailable) {
				t.Fatalf("beginExchange on a %s record under a persistent swap fault = %v, want ErrUnavailable", phase, err)
			}
		})
	}
}

// casFailingKV fails every compare-and-swap but serves reads and writes.
type casFailingKV struct{ kv.KV }

func (casFailingKV) CompareAndSwap(context.Context, string, []byte, []byte) (bool, error) {
	return false, errBroken
}

// countingCASFailingKV fails every compare-and-swap and fails the test when the
// store retries past bound, so an unbounded retry loop fails fast instead of
// reaching the test timeout.
type countingCASFailingKV struct {
	casFailingKV
	t     *testing.T
	bound int
	mu    sync.Mutex
	calls int
}

func (f *countingCASFailingKV) CompareAndSwap(ctx context.Context, key string, old, next []byte) (bool, error) {
	f.mu.Lock()
	f.calls++
	calls := f.calls
	f.mu.Unlock()
	if calls > f.bound {
		f.t.Fatalf("the exchange made %d compare-and-swap calls under a persistent fault, want at most %d", calls, f.bound)
	}
	return f.casFailingKV.CompareAndSwap(ctx, key, old, next)
}

// brokenKV fails every read and write the store makes.
type brokenKV struct{ kv.KV }

var errBroken = errors.New("broken store")

func (brokenKV) Get(context.Context, string) ([]byte, bool, error) {
	return nil, false, errBroken
}

func (brokenKV) Set(context.Context, string, []byte, time.Duration) error {
	return errBroken
}

func (brokenKV) Delete(context.Context, string) error {
	return errBroken
}

func (brokenKV) CompareAndSwap(context.Context, string, []byte, []byte) (bool, error) {
	return false, errBroken
}
