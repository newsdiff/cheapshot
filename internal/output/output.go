package output

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// Create opens path.partial, which Finish renames to path.
func Create(path string) (*os.File, error) {
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	partial := path + ".partial"
	f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666) //nolint:gosec // the mode os.Create uses
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("%s was left by an earlier run and may hold its answers; read it with extract, then move or delete it", partial)
	}
	return f, err
}

// Check fails where Create would, so that a batch is not paid for when its output is bound to be refused.
func Check(path string) error {
	f, err := Create(path)
	if err != nil {
		return err
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// Finish closes out and returns the name it ends under, or "" when it was empty and is removed.
// A file of nothing but error lines keeps .partial when path exists: it must not replace an
// earlier run's answers.
func Finish(out *os.File, path string, complete, hasAnswer bool) (string, error) {
	info, err := out.Stat()
	if err = errors.Join(err, out.Close()); err != nil {
		return "", fmt.Errorf("writing output: %w", err)
	}
	if info.Size() == 0 {
		return "", os.Remove(out.Name())
	}
	_, statErr := os.Stat(path)
	if !complete || (statErr == nil && !hasAnswer) {
		return out.Name(), nil
	}
	return path, os.Rename(out.Name(), path)
}
