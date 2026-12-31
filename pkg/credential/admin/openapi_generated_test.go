package admin

import (
	"bytes"
	"os"
	"testing"

	"github.com/vislake/speed/pkg/core"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/internal/openapigen"
	"github.com/vislake/speed/pkg/ops/openapi"
)

const (
	selfFragmentPath   = "openapi/credential.admin.json"
	tenantFragmentPath = "openapi/credential.admin.tenants.json"
)

// TestTheFragmentIsGeneratedFromTheDeclarations checks that the committed fragments match what the declarations generate.
func TestTheFragmentIsGeneratedFromTheDeclarations(t *testing.T) {
	for _, fragment := range []struct {
		path       string
		operations speedhttp.Operations
	}{
		{selfFragmentPath, selfOperations},
		{tenantFragmentPath, tenantOperations},
	} {
		generated, err := openapigen.Generate(fragmentTitle, fragmentVersion, fragment.operations)
		if err != nil {
			t.Fatalf("generating %s: %v", fragment.path, err)
		}
		if os.Getenv("UPDATE_FRAGMENTS") == "1" {
			if writeErr := os.WriteFile(fragment.path, generated, 0o644); writeErr != nil {
				t.Fatalf("writing %s: %v", fragment.path, writeErr)
			}
		}
		committed, err := os.ReadFile(fragment.path)
		if err != nil {
			t.Fatalf("reading %s: %v", fragment.path, err)
		}
		if !bytes.Equal(generated, committed) {
			t.Errorf("the committed fragment %s is out of step with the declarations; regenerate it "+
				"with UPDATE_FRAGMENTS=1 go -C pkg test ./credential/admin "+
				"-run TestTheFragmentIsGeneratedFromTheDeclarations", fragment.path)
		}
	}
}

// TestTheTwoFragmentsMerge checks that the two groups' fragments merge into one
// document, as they do when the ops module serves both.
func TestTheTwoFragmentsMerge(t *testing.T) {
	_, err := openapi.Merge([]core.Resource[speedhttp.Spec]{
		{Module: ModuleName, Value: tenantSpec},
		{Module: ModuleName, Value: selfSpec},
	}, openapi.Options{Title: fragmentTitle, Version: fragmentVersion})
	if err != nil {
		t.Fatalf("merging the two groups' fragments: %v", err)
	}
}
