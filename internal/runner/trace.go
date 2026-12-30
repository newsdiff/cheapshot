package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// trace is what a command had written when it was stopped at its time limit. It can hold the input, so it goes into the
// store or nowhere.
type trace struct {
	files     []traceFile
	room      int64    // bytes still free
	leftOut   []string // each with its reason
	lastWrite time.Time
	stopped   time.Time

	why string // how the call ended
	dir string // where it is kept, "" for nowhere
}

type traceFile struct {
	name string
	data []byte
}

// add leaves a file that has no room out whole: a part of a conversation file cannot be opened.
func (t *trace) add(name string, size int64, written time.Time, read func() ([]byte, error)) {
	if size == 0 {
		return
	}
	if written.After(t.lastWrite) {
		t.lastWrite = written
	}
	if size > t.room {
		t.leftOut = append(t.leftOut, name+" (no room within late_trace_mb)")
		return
	}
	data, err := read()
	if err != nil {
		t.leftOut = append(t.leftOut, fmt.Sprintf("%s (%v)", name, err))
		return
	}
	t.files, t.room = append(t.files, traceFile{name, data}), t.room-size
}

func (t *trace) addOutput(name string, out *heard) {
	t.add(name, int64(out.text.Len()), out.last, func() ([]byte, error) { return out.text.Bytes(), nil })
}

// addFolder passes links over: one leads out of the call, as that to the sign-in does.
func (t *trace) addFolder(root, name string) {
	entries, err := os.ReadDir(filepath.Join(root, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.leftOut = append(t.leftOut, fmt.Sprintf("%s (%v)", name, err))
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			file := filepath.Join(name, entry.Name())
			t.add(file, info.Size(), info.ModTime(), func() ([]byte, error) { return os.ReadFile(filepath.Join(root, file)) })
		}
	}
}

// late says how far the command had come by when it last wrote: that holds whatever a maker's files look like.
func (t *trace) late(why string) lateError {
	if t.lastWrite.IsZero() {
		return lateError{error: unanswered(why + "; it had written nothing")}
	}
	t.why = why + "; it was writing until then"
	if ago := t.stopped.Sub(t.lastWrite).Round(time.Second); ago > 0 {
		t.why = fmt.Sprintf("%s; it last wrote %s before that", why, ago)
	}
	return lateError{unanswered(t.why + "; a store (--store) would have kept what it had written"), t}
}

// keep puts the trace beside the place of the answer that did not come, in a folder of its own, which no later call
// touches, late or answered.
func (t *trace) keep(answerPath string) lateError {
	why := t.why
	if err := t.write(strings.TrimSuffix(answerPath, ".json")); err != nil {
		why += fmt.Sprintf("; what it had written could not be kept: %v", err)
	} else if t.dir != "" {
		why += "; what it had written: " + t.dir
	}
	if len(t.leftOut) > 0 {
		why += "; not kept: " + strings.Join(t.leftOut, ", ")
	}
	return lateError{unanswered(why), t}
}

func (t *trace) write(first string) error {
	if len(t.files) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(first), 0o700); err != nil {
		return err
	}
	var dir string
	for n := 1; ; n++ {
		dir = fmt.Sprintf("%s.late-%d", first, n)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	for _, file := range t.files {
		path := filepath.Join(dir, file.name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, file.data, 0o600); err != nil {
			return err
		}
	}
	t.dir = dir
	return nil
}
