package manager

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// snapshotWrite writes files into dir in the given order, with their
// permissions.
func snapshotWrite(t *testing.T, dir string, files []snapshotFile) {
	t.Helper()
	for _, f := range files {
		path := filepath.Join(dir, filepath.FromSlash(f.Path))
		dirWriteHostFile(t, path, string(f.Content))
		if err := os.Chmod(path, os.FileMode(f.Mode)); err != nil {
			t.Fatal(err)
		}
	}
}

// snapshotCollectFor collects every file of the directory at path.
func snapshotCollectFor(t *testing.T, path string, limit int64) snapshotContent {
	t.Helper()
	content, err := snapshotCollect(dirOpenForTest(t, path), nil, limit)
	if err != nil {
		t.Fatalf("snapshotCollect: %v", err)
	}
	return content
}

// TestSnapshotDigestStable checks that the digest depends on the paths,
// permissions and content of the files and on nothing else, such as the order
// they were written in, and that a digest of metadata never equals a digest of
// content.
func TestSnapshotDigestStable(t *testing.T) {
	base := []snapshotFile{
		{Path: "a", Mode: 0o600, Content: []byte("1")},
		{Path: "b/c", Mode: 0o640, Content: []byte("22")},
	}
	if digest := snapshotDigest(base); digest == "" || snapshotDigest(slices.Clone(base)) != digest {
		t.Fatalf("the digest is not a stable value")
	}
	variants := map[string][]snapshotFile{
		"content":    {{Path: "a", Mode: 0o600, Content: []byte("2")}, base[1]},
		"permission": {{Path: "a", Mode: 0o644, Content: []byte("1")}, base[1]},
		"path":       {{Path: "z", Mode: 0o600, Content: []byte("1")}, base[1]},
		"boundary":   {{Path: "a1", Mode: 0o600, Content: nil}, base[1]},
		"fewer":      base[:1],
		"none":       {},
	}
	for name, files := range variants {
		if snapshotDigest(files) == snapshotDigest(base) {
			t.Errorf("changing the %s leaves the digest as it was", name)
		}
	}

	forward, backward := t.TempDir(), t.TempDir()
	snapshotWrite(t, forward, base)
	snapshotWrite(t, backward, []snapshotFile{base[1], base[0]})
	first, second := snapshotCollectFor(t, forward, 1<<20), snapshotCollectFor(t, backward, 1<<20)
	if first.digest != snapshotDigest(base) || second.digest != first.digest {
		t.Errorf("the same files written in two orders digest to %q and %q, want both %q",
			first.digest, second.digest, snapshotDigest(base))
	}
	over := snapshotCollectFor(t, forward, 1)
	if !over.overLimit || over.files != nil || over.bytes != 3 || over.digest == first.digest {
		t.Errorf("over the limit: overLimit %v, files %+v, bytes %d, digest %q; want true, none, 3 and a digest other than %q",
			over.overLimit, over.files, over.bytes, over.digest, first.digest)
	}
}

// TestSnapshotRoundTripsThroughRebuild checks that a snapshot collected from
// a directory, stored on the row and rebuilt by ensure gives back the same
// files and digest.
func TestSnapshotRoundTripsThroughRebuild(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		path := f.mustCreate(t, "c1")
		snapshotWrite(t, path, dirSnapshot)
		collected := snapshotCollectFor(t, path, 1<<20)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) {
			r.Snapshot = inspectEncoded(t, collected.files)
			r.ContentDigest = collected.digest
		})
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}

		if _, err := f.store.ensure(t.Context(), dirTenant, "c1"); err != nil {
			t.Fatalf("ensure: %v", err)
		}

		rebuilt := snapshotCollectFor(t, path, 1<<20)
		if !reflect.DeepEqual(rebuilt.files, dirSnapshot) || rebuilt.digest != collected.digest {
			t.Errorf("the rebuilt directory holds %+v with digest %q; want %+v with digest %q",
				rebuilt.files, rebuilt.digest, dirSnapshot, collected.digest)
		}
	})
}
