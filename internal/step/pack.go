package step

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
)

// What an input is.
const (
	DataReal     = "real"
	DataInvented = "invented"
)

// The page in a step's folder, and an answer that a person wrote in a case's.
const (
	RankingFile = "ranking.md"
	rightAnswer = "right-answer.json"
	wrongAnswer = "wrong-answer.json"
)

// Pack is the test cases of one form of a step.
type Pack struct {
	Step        *Step
	Cases       []*Case
	Fingerprint string // of every file of every case
}

// PlainName is a name that can be a part of a path.
var PlainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Mark names the cases as they were when they were run, as a ranking page does.
func (p *Pack) Mark() string { return packMark(p.Fingerprint) }

func packMark(fingerprint string) string { return "(`" + fingerprint[:8] + "`)" }

// Case is one input and what a right answer to it holds.
type Case struct {
	Name  string
	Data  string
	Kind  string // of the fault a wrong answer is, "" for none named
	Input json.RawMessage

	rows []check
}

type caseSettings struct {
	Case     string `yaml:"case"`
	Step     string `yaml:"step"`
	Form     string `yaml:"form"`
	Data     string `yaml:"data"`
	Language string `yaml:"language"`
	Input    string `yaml:"input"`
	Fault    string `yaml:"fault"`
	Kind     string `yaml:"kind"`
	Expect   []struct {
		Name string         `yaml:"name"`
		Row  map[string]any `yaml:",inline"`
	} `yaml:"expect"`
}

// LoadPacks reads the cases in DIR/FORM/CASE, a pack for each form; form and name, when given, pick out a part. Without
// dir it reads those that casesOf names. The step can be a draft.
func LoadPacks(ctx context.Context, stepDir, dir, form, name string) ([]*Pack, error) {
	own, err := casesOf(stepDir)
	if err != nil {
		return nil, err
	}
	dir = cmp.Or(dir, own)
	forms, err := folders(dir, form)
	if err != nil {
		return nil, err
	}
	steps, err := loadDraft(ctx, stepDir)
	if err != nil {
		return nil, err
	}
	var packs []*Pack
	for _, form := range forms {
		cases, err := folders(filepath.Join(dir, form), name)
		if err != nil {
			return nil, err
		}
		if len(cases) == 0 {
			continue
		}
		s, err := pickForm(stepDir, steps, form)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Join(dir, form), err)
		}
		pack := &Pack{Step: s}
		var texts []string
		for _, name := range cases {
			c, files, err := loadCase(filepath.Join(dir, form, name), s)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", filepath.Join(dir, form, name), err)
			}
			pack.Cases = append(pack.Cases, c)
			texts = append(texts, files...)
		}
		pack.Fingerprint = Fingerprint(texts...)
		packs = append(packs, pack)
	}
	if len(packs) == 0 {
		return nil, fmt.Errorf("%s holds no such case (a case is a folder, FORM/CASE)", dir)
	}
	return packs, nil
}

// HasReal says whether any case is real, which puts the whole run under the rules for real data.
func HasReal(packs []*Pack) bool {
	return slices.ContainsFunc(packs, func(p *Pack) bool {
		return slices.ContainsFunc(p.Cases, func(c *Case) bool { return c.Data == DataReal })
	})
}

// folders lists the folders in dir by name, or only the one named.
func folders(dir, only string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || (only != "" && entry.Name() != only) {
			continue // hidden: a pack can be a repository of its own
		}
		info, err := os.Stat(filepath.Join(dir, entry.Name())) // follows a link, which entry does not
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			found = append(found, entry.Name())
		}
	}
	return found, nil
}

func loadCase(dir string, s *Step) (c *Case, files []string, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "case.yaml"))
	if err != nil {
		return nil, nil, err
	}
	var set caseSettings
	if err := jsonl.DecodeYAML(raw, &set); err != nil {
		return nil, nil, fmt.Errorf("case.yaml: %w", err)
	}
	if err := set.check(filepath.Base(dir), s); err != nil {
		return nil, nil, fmt.Errorf("case.yaml: %w", err)
	}
	path, err := paths.Named(filepath.Join(dir, "case.yaml"), set.Input)
	if err != nil {
		return nil, nil, fmt.Errorf("case.yaml: %w", err)
	}
	input, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if err := s.CheckInput(input); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", set.Input, unquoted(set.Data, err, "the input did not have the described shape"))
	}
	c = &Case{Name: set.Case, Data: set.Data, Kind: set.Kind, Input: input}
	compile := newCompiler(s.wantShape, s.inputShape)
	for i, given := range set.Expect {
		if given.Name == "" {
			return nil, nil, fmt.Errorf("case.yaml: expect: row %d has no name", i+1)
		}
		failing, err := compile.row(given.Row)
		if err != nil {
			return nil, nil, fmt.Errorf("case.yaml: expect: %q: %w", given.Name, err)
		}
		for path := range compile.lacks {
			return nil, nil, fmt.Errorf("case.yaml: expect: %q: the input of form %s has no %s", given.Name, s.Form, path)
		}
		c.rows = append(c.rows, check{name: given.Name, failing: failing})
	}
	return c, []string{set.Case, string(raw), string(input)}, nil
}

// unquoted puts plain words in the place of an error that may quote a text of a real case.
func unquoted(data string, err error, plain string) error {
	if err == nil || data != DataReal {
		return err
	}
	return errors.New(plain)
}

// check lets a real case go without a key: it is taken from a run, and nobody wrote what a right answer to it holds.
func (set *caseSettings) check(folder string, s *Step) error {
	for _, key := range []struct {
		name  string
		isSet bool
	}{
		{"case", set.Case != ""},
		{"step", set.Step != ""},
		{"form", set.Form != ""},
		{"language", set.Language != ""},
		{"input", set.Input != ""},
		{"fault", set.Fault != "" || set.Data == DataReal},
		{"expect", len(set.Expect) > 0 || set.Data == DataReal},
	} {
		if !key.isSet {
			return fmt.Errorf("%s is missing or empty", key.name)
		}
	}
	switch {
	case set.Step != s.Name:
		return fmt.Errorf("it is a case of step %q, not of %q", set.Step, s.Name)
	case set.Form != s.Form || set.Case != folder:
		return fmt.Errorf("form %q, case %q do not name the folder it lies in, %s/%s", set.Form, set.Case, s.Form, folder)
	case set.Data != DataReal && set.Data != DataInvented:
		return fmt.Errorf("data must be %s or %s, not %q", DataReal, DataInvented, set.Data)
	case set.Kind != "" && !PlainName.MatchString(set.Kind):
		return fmt.Errorf("kind must be one name of letters, digits, '.', '_' and '-', not %q", set.Kind)
	}
	return nil
}

func (c *Case) HasKey() bool { return len(c.rows) > 0 }

// Rows returns the names of the rows of the case's key.
func (c *Case) Rows() []string {
	names := make([]string, len(c.rows))
	for i, row := range c.rows {
		names[i] = row.name
	}
	return names
}

// Failed returns the names of the rows that do not hold on the answer.
func (c *Case) Failed(text string) []string {
	failed := []string{}
	for i, holds := range c.Holds(text) {
		if !holds {
			failed = append(failed, c.rows[i].name)
		}
	}
	return failed
}

// Holds says of each row whether it holds on an answer that a step kept. Without an answer, "", none does.
func (c *Case) Holds(text string) []bool {
	holds := make([]bool, len(c.rows))
	if text == "" {
		return holds
	}
	var d data
	d.answer, _ = decode([]byte(text))
	d.input, _ = decode(c.Input)
	for i, row := range c.rows {
		holds[i] = row.failing(d) == 0
	}
	return holds
}
