package authorize

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/kv"
)

// ModuleName is this module's name in the registry.
const ModuleName = "authn.authorize"

// The two records are short-lived key-value entries under this module's
// namespace. An approval must happen within pendingTTL; the code it writes must
// be redeemed within codeTTL.
const (
	pendingKeyPrefix = "authn.authorize.request."
	codeKeyPrefix    = "authn.authorize.code."

	defaultPendingTTL = 10 * time.Minute
	defaultCodeTTL    = 60 * time.Second
)

// The phases a code record moves through. A swap that takes the record into the
// next phase keeps the expiry the approval gave it.
const (
	phaseIssued     = "issued"
	phaseExchanging = "exchanging"
	phaseRedeemed   = "redeemed"
	phaseReused     = "reused"
	phaseSpent      = "spent"
)

// pendingTombstone replaces a taken request so a second taker loses the swap. It
// is not a decodeable record, so a reader that finds it treats the request as
// gone.
var pendingTombstone = []byte("taken")

// pendingRequest is one authorization request awaiting the user's decision.
type pendingRequest struct {
	ClientID      string `json:"client_id"`
	ClientName    string `json:"client_name"`
	SelfDescribed bool   `json:"self_described"`
	RedirectURI   string `json:"redirect_uri"`
	CodeChallenge string `json:"code_challenge"`
	State         string `json:"state,omitempty"`
	Resource      string `json:"resource,omitempty"`
}

// codeRecord is the authorization code written at approval and redeemed at the
// token endpoint. It carries the authentication facts the token session is
// built from.
type codeRecord struct {
	Phase         string            `json:"phase"`
	ClientID      string            `json:"client_id"`
	ClientName    string            `json:"client_name"`
	RedirectURI   string            `json:"redirect_uri"`
	CodeChallenge string            `json:"code_challenge"`
	Resource      string            `json:"resource,omitempty"`
	BoundTenant   string            `json:"bound_tenant,omitempty"`
	Account       authn.AccountID   `json:"account"`
	Methods       []authn.Method    `json:"methods"`
	Assurance     authn.Assurance   `json:"assurance"`
	IDPAssured    bool              `json:"idp_assured,omitempty"`
	AuthTime      time.Time         `json:"auth_time"`
	Provider      string            `json:"provider,omitempty"`
	Attributes    map[string]string `json:"attributes,omitempty"`
	Session       authn.SessionID   `json:"session,omitempty"`
}

// exchangeState is how beginExchange left the record for the caller.
type exchangeState uint8

const (
	exchangeGone     exchangeState = iota // no record, or one this exchange may not touch
	exchangeWon                           // the caller owns the record in exchanging
	exchangeRedeemed                      // an earlier exchange completed
	exchangeReused                        // an earlier exchange was still running
	exchangeSpent                         // a check failed and the record is dead
)

// store keeps both records in the key-value store; the TTLs are fields so a
// test can shorten them.
type store struct {
	kv         kv.KV
	pendingTTL time.Duration
	codeTTL    time.Duration
}

func newStore(k kv.KV) *store {
	return &store{kv: k, pendingTTL: defaultPendingTTL, codeTTL: defaultCodeTTL}
}

func pendingKey(id string) string { return pendingKeyPrefix + id }

func codeKey(code string) string {
	sum := sha256.Sum256([]byte(code))
	return codeKeyPrefix + base64.RawURLEncoding.EncodeToString(sum[:])
}

// newOpaque returns a fresh 32-byte identifier in base64url without padding.
func newOpaque() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", unavailable("drawing a random identifier", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func unavailable(op string, err error) error {
	return fmt.Errorf("%w: %s: %w", authn.ErrUnavailable, op, err)
}

func errPendingGone() error {
	return fmt.Errorf("%w: the request is missing, expired or decided", authn.ErrAuthorizeRequestInvalid)
}

func errCodeGone() error {
	return fmt.Errorf("%w: the code is missing or expired", authn.ErrInvalidGrant)
}

func (s *store) createPending(ctx context.Context, req pendingRequest) (string, error) {
	id, err := newOpaque()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("%s: encoding a pending request: %w", ModuleName, err)
	}
	if err := s.kv.Set(ctx, pendingKey(id), raw, s.pendingTTL); err != nil {
		return "", unavailable("writing a pending request", err)
	}
	return id, nil
}

func (s *store) loadPending(ctx context.Context, id string) (pendingRequest, []byte, error) {
	raw, present, err := s.kv.Get(ctx, pendingKey(id))
	if err != nil {
		return pendingRequest{}, nil, unavailable("reading a pending request", err)
	}
	if !present {
		return pendingRequest{}, nil, errPendingGone()
	}
	var req pendingRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pendingRequest{}, nil, errPendingGone()
	}
	return req, raw, nil
}

func (s *store) readPending(ctx context.Context, id string) (pendingRequest, error) {
	req, _, err := s.loadPending(ctx, id)
	return req, err
}

// takePending reads a request and claims it before removing it. The key-value
// contract has no compare-and-delete, so the claim is a swap to a tombstone; the
// delete is housekeeping that a crash may skip without letting a second taker in.
func (s *store) takePending(ctx context.Context, id string) (pendingRequest, error) {
	req, raw, err := s.loadPending(ctx, id)
	if err != nil {
		return pendingRequest{}, err
	}
	swapped, err := s.kv.CompareAndSwap(ctx, pendingKey(id), raw, pendingTombstone)
	if err != nil {
		return pendingRequest{}, unavailable("claiming a pending request", err)
	}
	if !swapped {
		return pendingRequest{}, errPendingGone()
	}
	_ = s.kv.Delete(ctx, pendingKey(id))
	return req, nil
}

func (s *store) writeCode(ctx context.Context, code string, rec codeRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("%s: encoding a code record: %w", ModuleName, err)
	}
	if err := s.kv.Set(ctx, codeKey(code), raw, s.codeTTL); err != nil {
		return unavailable("writing a code record", err)
	}
	return nil
}

func (s *store) loadCode(ctx context.Context, code string) (codeRecord, []byte, error) {
	raw, present, err := s.kv.Get(ctx, codeKey(code))
	if err != nil {
		return codeRecord{}, nil, unavailable("reading a code record", err)
	}
	if !present {
		return codeRecord{}, nil, errCodeGone()
	}
	var rec codeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return codeRecord{}, nil, errCodeGone()
	}
	return rec, raw, nil
}

// advance writes rec in phase over raw, keeping the key's expiry.
func (s *store) advance(ctx context.Context, code string, raw []byte, rec codeRecord, phase string) ([]byte, bool, error) {
	rec.Phase = phase
	next, err := json.Marshal(rec)
	if err != nil {
		return nil, false, fmt.Errorf("%s: encoding a code record: %w", ModuleName, err)
	}
	swapped, err := s.kv.CompareAndSwap(ctx, codeKey(code), raw, next)
	if err != nil {
		return nil, false, unavailable("swapping a code record", err)
	}
	return next, swapped, nil
}

// beginExchange moves an issued record to exchanging and reports how the record
// stood for this caller. A second exchange that finds exchanging moves the
// record to reused. A lost swap is re-read until the record reaches a settled
// phase: phases only advance, so the loop is bounded, and a redeemed or
// redeeming record always reaches the caller for revocation.
func (s *store) beginExchange(ctx context.Context, code string) (codeRecord, []byte, exchangeState, error) {
	for {
		rec, raw, err := s.loadCode(ctx, code)
		if err != nil {
			if errors.Is(err, authn.ErrInvalidGrant) {
				return codeRecord{}, nil, exchangeGone, nil
			}
			return codeRecord{}, nil, exchangeGone, err
		}
		switch rec.Phase {
		case phaseIssued:
			next, swapped, err := s.advance(ctx, code, raw, rec, phaseExchanging)
			if err != nil {
				return codeRecord{}, nil, exchangeGone, err
			}
			if swapped {
				rec.Phase = phaseExchanging
				return rec, next, exchangeWon, nil
			}
		case phaseExchanging:
			if _, swapped, err := s.advance(ctx, code, raw, rec, phaseReused); err != nil {
				return codeRecord{}, nil, exchangeGone, err
			} else if swapped {
				return rec, nil, exchangeReused, nil
			}
		case phaseRedeemed:
			return rec, raw, exchangeRedeemed, nil
		case phaseReused:
			return rec, raw, exchangeReused, nil
		default:
			return rec, raw, exchangeSpent, nil
		}
	}
}

// finishExchange takes an exchanging record to redeemed and records the session
// the exchange made. A false result means another writer moved the record first.
func (s *store) finishExchange(ctx context.Context, code string, raw []byte, rec codeRecord, session authn.SessionID) (bool, error) {
	rec.Session = session
	_, swapped, err := s.advance(ctx, code, raw, rec, phaseRedeemed)
	return swapped, err
}

// markSpent ends a record whose exchange failed a check.
func (s *store) markSpent(ctx context.Context, code string, raw []byte, rec codeRecord) error {
	_, _, err := s.advance(ctx, code, raw, rec, phaseSpent)
	return err
}
