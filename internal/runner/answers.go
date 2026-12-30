package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// Answers is a folder with one file for each answer a step was given.
type Answers struct {
	dir   string
	locks sync.Map // by answerKey: two lines of one input can ask for the same answer at once
}

type answerKey struct {
	Step    string `json:"step"`
	Form    string `json:"form"`
	Prompt  string `json:"prompt"` // a fingerprint, with the answer's description in it
	Input   string `json:"input"`  // a fingerprint
	Profile string `json:"profile"`
	Model   string `json:"model"` // the one asked for
	// Left out when there are none: the answers stored before a profile could have settings keep their key.
	Settings string `json:"settings,omitempty"`
	Draw     int    `json:"draw"`
}

type storedAnswer struct {
	answerKey
	answer
	Fault     string    `json:"fault,omitempty"`
	ArrivedAt time.Time `json:"arrived_at"`
	LatencyMs int64     `json:"latency_ms"`
	// MaxTokens is the length limit it was asked under, left out for none. It is no part of the key.
	MaxTokens float64 `json:"max_tokens,omitempty"`
	// The profile's, for the reader. An answer stored before they were kept lacks them.
	Maker string `json:"maker,omitempty"`
	Call  string `json:"call,omitempty"`
}

// whole gives the answer what is stored beside it, the same on the run that asked for it and on every later one.
func (s *storedAnswer) whole() answer {
	a := s.answer
	a.arrivedAt, a.latencyMs, a.maker, a.call = s.ArrivedAt, s.LatencyMs, s.Maker, s.Call
	return a
}

// errUnstored stops the run: the next answer would be paid for and not kept either.
var errUnstored = errors.New("the answer could not be stored")

// OpenAnswers refuses what would fail only once an answer is paid for, and real answers inside a git work tree.
func OpenAnswers(dir string, s *step.Step, profile string, isReal bool) (*Answers, error) {
	if dir == "" {
		return nil, errors.New("it names no folder")
	}
	for _, name := range []struct{ what, value string }{{"step (in step.yaml)", s.Name}, {"form", s.Form}, {"profile", profile}} {
		if !step.PlainName.MatchString(name.value) {
			return nil, fmt.Errorf("the %s is named %q: a stored answer's path needs a name of letters, digits, '.', '_' and '-'", name.what, name.value)
		}
	}
	if isReal {
		if err := RefuseWorkTree(dir); err != nil {
			return nil, err
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return &Answers{dir: dir}, os.MkdirAll(dir, 0o700)
}

// RefuseWorkTree keeps what is made from real data out of a folder whose files can end up in a commit. path is the
// folder, or a file that is written in place.
func RefuseWorkTree(path string) error {
	root, err := workTree(path)
	if err == nil && root != "" {
		err = fmt.Errorf("%s lies in the git work tree %s, where nothing made from real data may be kept; use another folder, or say that the data is invented if it is", path, root)
	}
	return err
}

// workTree returns the git work tree that path lies in, "" for none. path need not exist yet.
func workTree(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for {
		// A link can lead into a work tree from outside.
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = resolved
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || path == filepath.Dir(path) {
			return "", err
		}
		if target, err := os.Readlink(path); err == nil { // what is written to it is made where it leads
			if !filepath.IsAbs(target) {
				folder, err := filepath.EvalSymlinks(filepath.Dir(path))
				if err != nil {
					return "", err
				}
				target = filepath.Join(folder, target)
			}
			path = target
			continue
		}
		path = filepath.Dir(path)
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		path = filepath.Dir(path)
	}
	for {
		_, err := os.Lstat(filepath.Join(path, ".git")) // a folder, or a file in a linked work tree
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if path == filepath.Dir(path) {
			return "", nil
		}
		path = filepath.Dir(path)
	}
}

// path holds the start of a fingerprint of the model and the settings, not the model's name, which can hold a slash or a
// colon.
func (a *Answers) path(key *answerKey) string {
	asked := []string{key.Model}
	if key.Settings != "" {
		asked = append(asked, key.Settings)
	}
	name := fmt.Sprintf("%s.%s.%d.json", key.Profile, step.Fingerprint(asked...)[:12], key.Draw)
	return filepath.Join(a.dir, key.Step, key.Form, key.Prompt, key.Input, name)
}

func (a *Answers) read(path string, key *answerKey) (stored storedAnswer, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return stored, err
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return stored, fmt.Errorf("%s: %w", path, err)
	}
	if stored.answerKey != *key {
		return stored, fmt.Errorf("%s holds the answer of another key", path)
	}
	stored.fault, stored.FromStore = stored.Fault, true
	return stored, nil
}

// write returns fs.ErrExist when there is an answer at the path: the first one stays, for every run that asks.
func (a *Answers) write(path string, stored *storedAnswer) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.partial")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // its text is under the answer's name, or goes to the caller
	_, err = f.Write(stored.line())
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func (s *storedAnswer) line() []byte {
	data, _ := json.Marshal(s)
	return append(data, '\n')
}

// storedCaller makes a call only when its answer is not in the store. Without a caller it returns fs.ErrNotExist.
type storedCaller struct {
	caller
	answers *Answers
	shape   string
	key     answerKey // all but the two fingerprints
	target  *config.Target
	limit   float64 // the length limit of the caller, 0 for none
}

// find returns the stored answer of that key, or fs.ErrNotExist and the path it belongs at. One that was cut at a lower
// limit than the caller's is not what the model answers now: it keeps its file, and the answer under the higher limit has
// one beside it. Without a caller that one is read where it is there.
func (c *storedCaller) find(key *answerKey) (a answer, path string, err error) {
	first := strings.TrimSuffix(c.answers.path(key), ".json")
	path = first + ".json"
	for {
		stored, err := c.answers.read(path, key)
		if err != nil || stored.Fault != step.FaultCut || stored.MaxTokens == 0 {
			return stored.whole(), path, err
		}
		above := fmt.Sprintf("%s.above-%.0f.json", first, stored.MaxTokens)
		isHigher := c.limit == 0 || c.limit > stored.MaxTokens
		if c.caller == nil {
			_, err := os.Stat(above)
			isHigher = err == nil
		}
		if !isHigher {
			return stored.whole(), path, nil
		}
		path = above
	}
}

func (c *storedCaller) call(ctx context.Context, req jsonl.Call) (answer, error) {
	key := c.key
	key.Prompt, key.Input = step.Fingerprint(req.Prompt, c.shape), step.Fingerprint(req.Input)
	lock, _ := c.answers.locks.LoadOrStore(key, new(sync.Mutex))
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	a, path, err := c.find(&key)
	if !errors.Is(err, fs.ErrNotExist) || c.caller == nil {
		return a, err
	}
	start := time.Now()
	a, err = c.caller.call(ctx, req)
	if err != nil && a.fault == "" { // a failure, no answer: the next run asks again
		if late := (lateError{}); errors.As(err, &late) && late.trace != nil {
			err = late.trace.keep(path)
		}
		return a, err
	}
	stored := storedAnswer{
		answerKey: key, answer: a, Fault: a.fault, ArrivedAt: time.Now().UTC(), LatencyMs: time.Since(start).Milliseconds(),
		MaxTokens: c.limit, Maker: c.target.Maker, Call: c.target.Call,
	}
	writeErr := c.answers.write(path, &stored)
	switch {
	case errors.Is(writeErr, fs.ErrExist): // another run asked for it at the same time
		fmt.Fprintf(os.Stderr, "\nAnother run stored this answer first, and the second one was not kept: %s\n", path)
		first, err := c.answers.read(path, &key)
		return first.whole(), err
	case writeErr != nil:
		a.fault = "" // the line ends here: a retry would be another answer that cannot be kept
		return a, fmt.Errorf("%w: %w; %s", errUnstored, writeErr, saveUnwritten(stored.line()))
	}
	return stored.whole(), err
}
