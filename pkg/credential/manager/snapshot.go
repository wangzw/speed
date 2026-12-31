package manager

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// snapshotContent is what one reading of a credential directory found.
type snapshotContent struct {
	// digest identifies the content: equal content gives an equal digest.
	digest string
	// files holds the content ordered by path. It is nil when the content was
	// over the limit and was not read.
	files []snapshotFile
	// overLimit says the files together were larger than the limit.
	overLimit bool
	// bytes is the size of the files together.
	bytes int64
	// skipped counts the entries the listing passed over, such as symbolic
	// links and pipes.
	skipped int
}

// snapshotCollect reads the regular files of dir that belong to the
// credential: those at or below one of paths, every file when paths is empty.
// It checks the sizes before reading anything; when they add up to more than
// limit bytes it reads no content and digests the paths, permissions, sizes
// and modification times instead. A file that disappears between the listing
// and its reading is left out; any other failure is returned.
func snapshotCollect(dir *dirHandle, paths []string, limit int64) (snapshotContent, error) {
	listed, skipped, err := dir.listCounted()
	if err != nil {
		return snapshotContent{}, err
	}
	infos := slices.DeleteFunc(listed, func(info fs.FileInfo) bool { return !snapshotBelongs(info.Name(), paths) })
	slices.SortFunc(infos, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
	out := snapshotContent{skipped: skipped}
	for _, info := range infos {
		out.bytes += info.Size()
	}
	if out.bytes > limit {
		out.overLimit = true
		out.digest = snapshotMetaDigest(infos)
		return out, nil
	}
	files := make([]snapshotFile, 0, len(infos))
	var read int64
	for _, info := range infos {
		data, readErr := dir.ReadFile(info.Name(), limit-read)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return snapshotContent{}, readErr
		}
		read += int64(len(data))
		files = append(files, snapshotFile{Path: info.Name(), Mode: uint32(info.Mode().Perm()), Content: data})
	}
	out.files = files
	out.digest = snapshotDigest(files)
	return out, nil
}

// snapshotBelongs reports whether the file name is at or below one of paths;
// every file belongs when paths is empty.
func snapshotBelongs(name string, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	for _, p := range paths {
		p = path.Clean(p)
		if p == "." || name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

// The leading byte of what each digest hashes keeps a digest of content apart
// from a digest of metadata.
const (
	snapshotDigestContent  = 'c'
	snapshotDigestMetadata = 'm'
)

// snapshotDigest returns the digest of files, which must be ordered by path:
// a SHA-256 over each file's path, permissions and content, every part
// prefixed by its length so that no two different lists hash alike.
func snapshotDigest(files []snapshotFile) string {
	h := sha256.New()
	h.Write([]byte{snapshotDigestContent})
	for _, f := range files {
		snapshotWriteField(h, []byte(f.Path))
		snapshotWriteNumber(h, f.Mode)
		snapshotWriteField(h, f.Content)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// snapshotMetaDigest returns the digest of files that were not read, which
// must be ordered by name: a SHA-256 over each file's path, permissions, size
// and modification time.
func snapshotMetaDigest(infos []fs.FileInfo) string {
	h := sha256.New()
	h.Write([]byte{snapshotDigestMetadata})
	for _, info := range infos {
		snapshotWriteField(h, []byte(info.Name()))
		snapshotWriteNumber(h, uint32(info.Mode().Perm()))
		snapshotWriteNumber(h, info.Size())
		snapshotWriteNumber(h, info.ModTime().UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func snapshotWriteField(h hash.Hash, b []byte) {
	snapshotWriteNumber(h, int64(len(b)))
	h.Write(b)
}

// snapshotWriteNumber writes v, a fixed-size number, big-endian. Writing to a
// hash never fails.
func snapshotWriteNumber[N uint32 | int64](h hash.Hash, v N) {
	_ = binary.Write(h, binary.BigEndian, v)
}
