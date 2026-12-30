package step

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"gopkg.in/yaml.v3"
)

// seal ties the version, which a person raises, to what a model was given for each form when it was sealed.
type seal struct {
	Version int               `yaml:"version"`
	Forms   map[string]string `yaml:"forms"`
	// CasesRestOn is for the test cases alone: a file that changed since makes no draft.
	CasesRestOn map[string]string `yaml:"cases_rest_on,omitempty"`
}

func Fingerprint(texts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(texts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Fingerprint covers the texts of the step that a model is given, on the first call and, where there is one, on a retry.
func (s *Step) Fingerprint() string {
	texts := []string{s.prompt, string(s.Answer)}
	switch {
	case s.Retries > 0:
		texts = append(texts, s.retry, string(encode(s.sentNames())))
	case len(s.sealedWith) > 0:
		texts = append(texts, "") // the place of a retry text, so that no file is taken for one
	}
	return Fingerprint(append(texts, s.sealedWith...)...)
}

// sentNames returns the names of the checks that a retry can tell the model: of a rule it is told the sentences instead.
func (s *Step) sentNames() []string {
	names := []string{}
	for _, c := range s.checks {
		if c.isRetry && c.rule == nil {
			names = append(names, c.name)
		}
	}
	return names
}

func sealPath(dir string) string { return filepath.Join(dir, "sealed.yaml") }

// readSeal returns nil for a step that was never sealed.
func readSeal(dir string) (*seal, error) {
	raw, err := os.ReadFile(sealPath(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s seal
	if err := jsonl.DecodeYAML(raw, &s); err != nil {
		return nil, err
	}
	if s.Version < 1 {
		return nil, errors.New("version is missing or below 1")
	}
	return &s, nil
}

func (s *seal) check(f *folder) error {
	version, forms := f.version, f.forms
	if s.Version != version {
		return fmt.Errorf("the seal is of version %d and step.yaml of version %d: run cheapshot seal", s.Version, version)
	}
	for _, name := range slices.Sorted(maps.Keys(s.Forms)) {
		if forms[name] == nil {
			return fmt.Errorf("the step has no form %q", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(forms)) {
		sealed, ok := s.Forms[name]
		if !ok {
			return fmt.Errorf("form %s is not sealed: run cheapshot seal", name)
		}
		if sealed != forms[name].Fingerprint() {
			return fmt.Errorf("form %s: a text, the answer's description or a check's name is not the one sealed as version %d: raise the version and run cheapshot seal", name, version)
		}
	}
	return nil
}

// Seal writes the fingerprint of every form and of every file the test cases rest on, with the version, to sealed.yaml.
func Seal(ctx context.Context, dir string) (version int, err error) {
	f, err := readFolder(ctx, dir)
	if err != nil {
		return 0, err
	}
	version, forms := f.version, f.forms
	if version < 1 {
		return 0, fmt.Errorf("%s: version is missing or below 1", filepath.Join(dir, "step.yaml"))
	}
	path := sealPath(dir)
	old, err := readSeal(dir)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	if old != nil && old.Version > version {
		return 0, fmt.Errorf("%s: the seal is of version %d: the version cannot go down", path, old.Version)
	}
	s := seal{Version: version, Forms: make(map[string]string), CasesRestOn: f.casesRestOn}
	for _, name := range slices.Sorted(maps.Keys(forms)) {
		s.Forms[name] = forms[name].Fingerprint()
		if old == nil || old.Version < version {
			continue
		}
		if sealed, ok := old.Forms[name]; ok && sealed != s.Forms[name] {
			return 0, fmt.Errorf("%s: form %s: a text, the answer's description or a check's name changed: raise the version", path, name)
		}
	}
	text, err := yaml.Marshal(s)
	if err != nil {
		return 0, err
	}
	return version, WriteProjectFile(path, "# Written by cheapshot seal, never by hand.\n"+string(text))
}
