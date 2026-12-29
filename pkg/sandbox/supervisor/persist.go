//go:build linux

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	// persistFileMode is the mode of the files persistWriteFile and persistCreateExclusive
	// create. Segment files take captureFileMode instead.
	persistFileMode os.FileMode = 0o644
	// persistTempPrefix starts every temporary file name. A name is the prefix plus 32 random
	// hexadecimal digits, so it is none of the fixed record names and is not a segment name,
	// which is exactly 19 decimal digits.
	persistTempPrefix = ".tmp-"
	// persistGenerationLimit bounds the generation file read; an int64 has at most 19 digits.
	persistGenerationLimit = 64
	// persistWorkDirLimit bounds the workdir file read, the longest path Linux accepts.
	persistWorkDirLimit = 4096
)

// persistWriteHooks replaces the write and rename steps of persistWriteFile; a nil field
// selects the real operation. Tests use it to make either step fail.
type persistWriteHooks struct {
	write  func(f *os.File, data []byte) error
	rename func(oldpath, newpath string) error
}

// persistWriteFile makes path hold data by creating a temporary file in the same directory,
// writing it and renaming it over path, so a reader sees the old content or the whole new
// one. The temporary file is created exclusively without following links, named
// ".tmp-" plus 32 random hexadecimal digits. Every failure removes it and leaves path as it was.
func persistWriteFile(path string, data []byte) error {
	return persistWriteFileWith(path, data, persistWriteHooks{})
}

func persistWriteFileWith(path string, data []byte, hooks persistWriteHooks) error {
	write := hooks.write
	if write == nil {
		write = func(f *os.File, p []byte) error {
			_, err := f.Write(p)
			return err
		}
	}
	rename := hooks.rename
	if rename == nil {
		rename = os.Rename
	}
	tmp, f, err := persistCreateTemp(filepath.Dir(path))
	if err != nil {
		return err
	}
	if err := write(f, data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}
	if err := rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", filepath.Base(path), err)
	}
	return nil
}

// persistCreateTemp creates a uniquely named temporary file in dir.
func persistCreateTemp(dir string) (string, *os.File, error) {
	var lastErr error
	for range 8 {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", nil, fmt.Errorf("random name: %w", err)
		}
		name := filepath.Join(dir, persistTempPrefix+hex.EncodeToString(raw[:]))
		f, err := wire.OpenRegular(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, persistFileMode)
		if err == nil {
			return name, f, nil
		}
		lastErr = err
		if !errors.Is(err, os.ErrExist) {
			break
		}
	}
	return "", nil, fmt.Errorf("create temporary file: %w", lastErr)
}

// persistOutcome is the result of persistCreateExclusive.
type persistOutcome int

const (
	// persistCreated means this call made the file.
	persistCreated persistOutcome = iota
	// persistExisted means something already holds the name.
	persistExisted
	// persistFailed means the file could not be made for another reason.
	persistFailed
)

// persistCreateExclusive creates an empty file at path with O_CREAT|O_EXCL|O_NOFOLLOW. A
// symbolic link at path counts as existing and is not followed. The error is set only for
// persistFailed.
func persistCreateExclusive(path string) (persistOutcome, error) {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, uint32(persistFileMode))
	switch {
	case err == nil:
		_ = syscall.Close(fd)
		return persistCreated, nil
	case errors.Is(err, syscall.EEXIST), errors.Is(err, syscall.ELOOP):
		return persistExisted, nil
	default:
		return persistFailed, &os.PathError{Op: "create", Path: filepath.Base(path), Err: err}
	}
}

// persistReadSmall reads the regular file at path, refusing more than limit bytes.
func persistReadSmall(path string, limit int64) ([]byte, error) {
	f, err := wire.OpenRegular(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	p, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(p)) > limit {
		return nil, fmt.Errorf("%s is longer than %d bytes", filepath.Base(path), limit)
	}
	return p, nil
}

// persistReadGeneration reads the boot generation from path, which is wire.GenerationPath
// in production. The content must be what wire.DecodeBoot accepts.
func persistReadGeneration(path string) (int64, error) {
	p, err := persistReadSmall(path, persistGenerationLimit)
	if err != nil {
		return 0, fmt.Errorf("read generation: %w", err)
	}
	generation, ok := wire.DecodeBoot(p)
	if !ok {
		return 0, errors.New("generation is not a decimal number")
	}
	return generation, nil
}

// persistReadWorkDir reads <root>/workdir. found is false only when the file does not
// exist, so the caller may wait for it. In every other case dir is usable: the content
// when it is an absolute path without NUL and within 4096 bytes, "/" when the file cannot
// be read or its content is not such a path.
func persistReadWorkDir(root string) (dir string, found bool) {
	p, err := persistReadSmall(filepath.Join(root, wire.WorkDirFile), persistWorkDirLimit)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "/", false
		}
		return "/", true
	}
	s := string(p)
	if !strings.HasPrefix(s, "/") || strings.ContainsRune(s, 0) {
		return "/", true
	}
	return s, true
}
