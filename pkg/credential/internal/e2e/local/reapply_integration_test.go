//go:build integration

package local

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	credlocal "github.com/vislake/speed/pkg/credential/local"
)

const (
	reapplyGitProtocol = "git-credential"
	reapplySettleTime  = 3 * time.Second
)

// reapplyFiles are the paths, relative to the environment root, of everything the reapplied plan
// delivers: the helper program with its conf file and the two files.
var reapplyFiles = []string{
	"home/app/bin/git-credential-journey",
	"home/app/bin/git-credential-journey.conf",
	"home/app/.gitconfig",
	"home/app/.config/tool/token",
}

// TestApplyTwiceLeavesDeliveredContent checks that applying the same plan to a local environment a
// second time, and waiting afterwards, leaves every delivered file, the helper program and its conf
// file, the delivery status and the environment's use of each credential as the first Apply made them.
func TestApplyTwiceLeavesDeliveredContent(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyTenantID)

		code := reg.Authorize(t, ctx, journeyGrant{
			Owner: credential.Owner{User: journeyUserA}, Name: "reapply-code", Account: "alice",
		})
		tool, err := reg.Credentials.Create(journeyBound(t, ctx), credential.Spec{
			Name: "reapply-tool", Kind: "static", CreatedBy: journeyUserA,
			Owner:  credential.Owner{User: journeyUserA},
			Fields: map[string][]byte{"token": []byte("reapply-tool-field")},
		})
		if err != nil {
			t.Fatalf("creating the static credential: %v", err)
		}
		hosting, err := url.Parse(bed.Hosting.URL)
		if err != nil {
			t.Fatalf("parsing the hosting service address: %v", err)
		}

		env := delivery.Environment{Kind: credlocal.Kind, ID: "reapply"}
		if err = reg.Locals.Open(journeyBound(t, ctx), env.ID, credlocal.LocalSpec{Root: bed.Root}); err != nil {
			t.Fatalf("opening the local environment: %v", err)
		}
		plan := reapplyPlan(code.ID, tool.ID, hosting.Host)
		credentials := []string{code.ID, tool.ID}

		if err = reg.Deliveries.Apply(journeyBound(t, ctx), env, plan); err != nil {
			t.Fatalf("applying the plan the first time: %v", err)
		}
		first := reapplyCapture(t, bed, reg, ctx, env, credentials)
		reapplyCheckDelivered(t, bed, first, env, credentials)

		if err = reg.Deliveries.Apply(journeyBound(t, ctx), env, plan); err != nil {
			t.Fatalf("applying the same plan the second time: %v", err)
		}
		second := reapplyCapture(t, bed, reg, ctx, env, credentials)
		if diff := reapplyChanges(first, second); len(diff) != 0 {
			t.Errorf("applying the same plan again changed what was delivered: %q", diff)
		}

		reapplySettle(t)
		settled := reapplyCapture(t, bed, reg, ctx, env, credentials)
		if diff := reapplyChanges(first, settled); len(diff) != 0 {
			t.Errorf("after %s the delivered content differs from the first Apply: %q", coretest.Scale(reapplySettleTime), diff)
		}
	})
}

// reapplyPlan returns the plan of a git-credential helper for hostPort, answering with the access
// token of the credential code, a gitconfig that names the helper and a file holding the token
// field of the credential tool.
func reapplyPlan(code, tool, hostPort string) delivery.Plan {
	const helperPath = "/home/app/bin/git-credential-journey"
	return delivery.Plan{
		OnBehalfOf: journeyUserA,
		Use: map[string]credential.Use{
			"code": {Credential: code},
			"tool": {Credential: tool},
		},
		Items: []delivery.Item{
			{Helper: &delivery.HelperTarget{
				Path:     helperPath,
				Protocol: reapplyGitProtocol,
				Routes: []delivery.Route{{
					Host:  hostPort,
					Slots: map[string]string{"username": "journey", "password": "${code.access_token}"},
				}},
			}},
			{File: &delivery.FileTarget{Path: "/home/app/.gitconfig"}, Value: "[credential]\n\thelper = ${root}" + helperPath + "\n"},
			{File: &delivery.FileTarget{Path: "/home/app/.config/tool/token", Mode: 0o600}, Value: "${tool.token}"},
		},
	}
}

// reapplyState is what one reading of the environment finds: the root's tree, the identity of each
// delivered file, the delivery status and who holds each credential.
type reapplyState struct {
	tree    journeyTree
	files   map[string]fs.FileInfo
	status  delivery.PlanStatus
	holders map[string][]credential.Holder
}

// reapplyCapture reads the state of the environment env, whose root is the bed's, and fails the
// test if a delivery failure has been announced.
func reapplyCapture(t *testing.T, bed *journeyBed, reg *journeyRegistry, ctx context.Context, env delivery.Environment, credentials []string) reapplyState {
	t.Helper()
	state := reapplyState{
		tree:    journeySnapshot(t, bed.Root, ""),
		files:   map[string]fs.FileInfo{},
		holders: map[string][]credential.Holder{},
	}
	for _, rel := range reapplyFiles {
		info, err := os.Lstat(filepath.Join(bed.Root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading the delivered file %s: %v", rel, err)
		}
		state.files[rel] = info
	}
	status, err := reg.Deliveries.Status(journeyBound(t, ctx), env)
	if err != nil {
		t.Fatalf("reading the delivery status: %v", err)
	}
	state.status = status
	for _, id := range credentials {
		holders, holdersErr := reg.Credentials.Holders(journeyBound(t, ctx), id)
		if holdersErr != nil {
			t.Fatalf("reading the holders of credential %s: %v", id, holdersErr)
		}
		state.holders[id] = holders
	}
	if n := bed.Events.Count(delivery.EventDeliveryFailed, nil); n != 0 {
		t.Errorf("%d credential.delivery.failed events arrived, want none", n)
	}
	return state
}

// reapplyCheckDelivered fails the test unless the first reading shows the plan delivered: every
// file in place with its mode, every item delivered from a credential version, and env the only
// holder of each credential.
func reapplyCheckDelivered(t *testing.T, bed *journeyBed, s reapplyState, env delivery.Environment, credentials []string) {
	t.Helper()
	modes := map[string]fs.FileMode{
		reapplyFiles[0]: 0o755,
		reapplyFiles[1]: 0o644,
		reapplyFiles[3]: 0o600,
	}
	for _, rel := range reapplyFiles {
		entry, ok := s.tree[rel]
		switch {
		case !ok || !entry.Mode.IsRegular() || entry.Size == 0:
			t.Errorf("the delivered file %s is missing or empty under %s", rel, bed.Root)
		default:
			if want, has := modes[rel]; has && entry.Mode.Perm() != want {
				t.Errorf("the delivered file %s has mode %s, want %s", rel, entry.Mode.Perm(), want)
			}
		}
	}
	if len(s.status.Items) != 3 {
		t.Fatalf("the delivery status lists %d items, want 3", len(s.status.Items))
	}
	// The gitconfig names no alias, so only the helper and the token file derive from a version.
	derived := map[int]bool{0: true, 2: true}
	for i, item := range s.status.Items {
		if !item.Delivered || item.Reason != "" || (derived[i] && len(item.Versions) == 0) {
			t.Errorf("item %d is delivered %t with reason %q and %d credential versions, want delivered, no reason and versions where it uses a credential",
				i, item.Delivered, item.Reason, len(item.Versions))
		}
	}
	for _, id := range credentials {
		if holders := s.holders[id]; !slices.Equal(holders, []credential.Holder{env}) {
			t.Errorf("credential %s has the holders %v, want only %v", id, holders, env)
		}
	}
}

// reapplyChanges lists what differs between two readings of the environment: every file the tree
// snapshot sees added, removed or changed, a delivered file replaced by another file of the same
// path, and any change in the delivery status or the holders.
func reapplyChanges(before, after reapplyState) []string {
	diff := journeyTreeDiff(before.tree, after.tree)
	for _, rel := range reapplyFiles {
		if !os.SameFile(before.files[rel], after.files[rel]) {
			diff = append(diff, rel+": replaced by another file")
		}
	}
	if len(before.status.Items) != len(after.status.Items) {
		diff = append(diff, fmt.Sprintf("status: %d items, was %d", len(after.status.Items), len(before.status.Items)))
	} else {
		for i, was := range before.status.Items {
			if now := after.status.Items[i]; !reapplySameItemStatus(was, now) {
				diff = append(diff, fmt.Sprintf("status of item %d: delivered %t, reason %q, versions %v, expires %v; was delivered %t, reason %q, versions %v, expires %v",
					i, now.Delivered, now.Reason, now.Versions, now.ExpiresAt, was.Delivered, was.Reason, was.Versions, was.ExpiresAt))
			}
		}
	}
	for id, was := range before.holders {
		if now := after.holders[id]; !slices.Equal(now, was) {
			diff = append(diff, fmt.Sprintf("holders of credential %s: %v, was %v", id, now, was))
		}
	}
	return diff
}

// reapplySameItemStatus reports whether two statuses of one item agree on whether it is delivered,
// why not, the credential versions and the expiry.
func reapplySameItemStatus(a, b delivery.ItemStatus) bool {
	sameExpiry := a.ExpiresAt == b.ExpiresAt || (a.ExpiresAt != nil && b.ExpiresAt != nil && a.ExpiresAt.Equal(*b.ExpiresAt))
	return a.Delivered == b.Delivered && a.Reason == b.Reason && maps.Equal(a.Versions, b.Versions) && sameExpiry
}

// reapplySettle waits for reapplySettleTime, scaled by coretest.Scale, so that anything the second
// Apply set going in the background has run before the next reading.
func reapplySettle(t *testing.T) {
	t.Helper()
	timer := time.NewTimer(coretest.Scale(reapplySettleTime))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-t.Context().Done():
	}
}
