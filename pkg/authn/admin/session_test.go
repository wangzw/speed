package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
)

const (
	sessionOwn   = authn.SessionID("0190a6f2-3b6c-7c2e-8a4d-5e6f7a8b9c1a")
	sessionOther = authn.SessionID("0190a6f2-3b6c-7c2e-8a4d-5e6f7a8b9c1b")
	sessionThird = authn.SessionID("0190a6f2-3b6c-7c2e-8a4d-5e6f7a8b9c1c")
)

type sessionRowIDs struct {
	Sessions []struct {
		ID      string `json:"id"`
		Current bool   `json:"current"`
	} `json:"sessions"`
}

func decodeSessionRows(t *testing.T, body []byte) sessionRowIDs {
	t.Helper()
	var rows sessionRowIDs
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatalf("decoding the session list: %v", err)
	}
	return rows
}

func (r sessionRowIDs) currentRows() []string {
	var out []string
	for _, row := range r.Sessions {
		if row.Current {
			out = append(out, row.ID)
		}
	}
	return out
}

// TestOnlyTheCallersOwnSessionIsMarkedCurrent checks that only the caller's own session is marked current.
func TestOnlyTheCallersOwnSessionIsMarkedCurrent(t *testing.T) {
	t.Run("the caller's own account", func(t *testing.T) {
		r := newRig(t)
		r.sessions.put(authn.SessionInfo{ID: sessionOwn, Account: adminID, Kind: authn.SessionBrowser})
		r.sessions.put(authn.SessionInfo{ID: sessionOther, Account: adminID, Kind: authn.SessionBrowser})
		r.sessions.put(authn.SessionInfo{ID: sessionThird, Account: adminID, Kind: authn.SessionBrowser})
		rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(adminID)+"/sessions", nil,
			fresh(authntest.WithSession(sessionOwn))...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing the caller's own account answered %d: %s", rec.Code, rec.Body.String())
		}
		rows := decodeSessionRows(t, rec.Body.Bytes())
		if got := rows.currentRows(); len(got) != 1 || got[0] != string(sessionOwn) {
			t.Errorf("the listing marks %v current, want only the caller's session %q", got, sessionOwn)
		}
	})

	t.Run("another account", func(t *testing.T) {
		r := newRig(t)
		r.sessions.put(authn.SessionInfo{ID: sessionOther, Account: userID, Kind: authn.SessionBrowser})
		r.sessions.put(authn.SessionInfo{ID: sessionThird, Account: userID, Kind: authn.SessionBrowser})
		rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(userID)+"/sessions", nil,
			fresh(authntest.WithSession(sessionOwn))...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing another account answered %d: %s", rec.Code, rec.Body.String())
		}
		rows := decodeSessionRows(t, rec.Body.Bytes())
		if got := rows.currentRows(); len(got) != 0 {
			t.Errorf("listing another account marks %v current, want none", got)
		}
	})

	t.Run("a token-kind caller session", func(t *testing.T) {
		r := newRig(t)
		r.sessions.put(authn.SessionInfo{ID: sessionOther, Account: adminID, Kind: authn.SessionBrowser})
		r.sessions.put(authn.SessionInfo{ID: sessionOwn, Account: adminID, Kind: authn.SessionToken})
		rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(adminID)+"/sessions", nil,
			fresh(authntest.WithSession(sessionOwn))...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing a token-kind caller's account answered %d: %s", rec.Code, rec.Body.String())
		}
		rows := decodeSessionRows(t, rec.Body.Bytes())
		if got := rows.currentRows(); len(got) != 1 || got[0] != string(sessionOwn) {
			t.Errorf("the listing marks %v current, want only the token-kind caller's session %q", got, sessionOwn)
		}
	})
}

// TestTheSessionListDeclaresTheCurrentFlag checks that the declared operation carries the current flag as a required boolean.
func TestTheSessionListDeclaresTheCurrentFlag(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Required   []string `json:"required"`
				Properties map[string]struct {
					Type any `json:"type"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(adminFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	schema := doc.Components.Schemas["AuthnAdminSession"]
	required := false
	for _, name := range schema.Required {
		if name == "current" {
			required = true
		}
	}
	if !required {
		t.Error("AuthnAdminSession does not declare current as a required field")
	}
	if prop, ok := schema.Properties["current"]; !ok || prop.Type != "boolean" {
		t.Errorf("AuthnAdminSession declares current as %+v, want a boolean", prop)
	}
}

// TestTheSessionListCarriesTheClientTheSessionWasOpenedFrom checks that the management view
// publishes the address and user agent recorded when the session was created.
func TestTheSessionListCarriesTheClientTheSessionWasOpenedFrom(t *testing.T) {
	const (
		clientIP  = "203.0.113.7"
		userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	)
	rowsByID := func(t *testing.T, body []byte) map[string]map[string]any {
		t.Helper()
		var page struct {
			Sessions []map[string]any `json:"sessions"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatalf("decoding the session list: %v", err)
		}
		out := make(map[string]map[string]any, len(page.Sessions))
		for _, row := range page.Sessions {
			id, _ := row["id"].(string)
			out[id] = row
		}
		return out
	}

	t.Run("a session opened from a browser", func(t *testing.T) {
		r := newRig(t)
		r.sessions.put(authn.SessionInfo{
			ID: sessionOther, Account: userID, Kind: authn.SessionBrowser,
			Client: authn.ClientInfo{IP: clientIP, UserAgent: userAgent},
		})
		rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(userID)+"/sessions", nil,
			fresh(authntest.WithSession(sessionOwn))...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing the account's sessions answered %d: %s", rec.Code, rec.Body.String())
		}
		row, ok := rowsByID(t, rec.Body.Bytes())[string(sessionOther)]
		if !ok {
			t.Fatalf("the listing holds no row for %q: %s", sessionOther, rec.Body.String())
		}
		if got := row["client_ip"]; got != clientIP {
			t.Errorf("the row's client_ip = %v, want %q", got, clientIP)
		}
		if got := row["user_agent"]; got != userAgent {
			t.Errorf("the row's user_agent = %v, want %q", got, userAgent)
		}
	})

	t.Run("a session with no recorded client", func(t *testing.T) {
		r := newRig(t)
		r.sessions.put(authn.SessionInfo{ID: sessionOther, Account: userID, Kind: authn.SessionBrowser})
		rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(userID)+"/sessions", nil,
			fresh(authntest.WithSession(sessionOwn))...)
		if rec.Code != http.StatusOK {
			t.Fatalf("listing the account's sessions answered %d: %s", rec.Code, rec.Body.String())
		}
		row, ok := rowsByID(t, rec.Body.Bytes())[string(sessionOther)]
		if !ok {
			t.Fatalf("the listing holds no row for %q: %s", sessionOther, rec.Body.String())
		}
		for _, name := range []string{"client_ip", "user_agent"} {
			value, present := row[name]
			if !present {
				t.Errorf("the row carries no %s member", name)
			} else if value != "" {
				t.Errorf("the row's %s = %v, want the empty string", name, value)
			}
		}
	})
}

// TestTheSessionListDeclaresTheClientFields checks that the declared operation carries the
// client's address and user agent as required strings.
func TestTheSessionListDeclaresTheClientFields(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Required   []string `json:"required"`
				Properties map[string]struct {
					Type any `json:"type"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(adminFragment, &doc); err != nil {
		t.Fatalf("the fragment is not JSON: %v", err)
	}
	schema := doc.Components.Schemas["AuthnAdminSession"]
	required := make(map[string]bool, len(schema.Required))
	for _, name := range schema.Required {
		required[name] = true
	}
	for _, name := range []string{"client_ip", "user_agent"} {
		if !required[name] {
			t.Errorf("AuthnAdminSession does not declare %s as a required field", name)
		}
		if prop, ok := schema.Properties[name]; !ok || prop.Type != "string" {
			t.Errorf("AuthnAdminSession declares %s as %+v, want a string", name, prop)
		}
	}
}
