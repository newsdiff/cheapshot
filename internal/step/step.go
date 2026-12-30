// Package step reads one step of a chain from its folder, builds the texts a model is given and judges its answers.
package step

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
	"gopkg.in/yaml.v3"
)

// What is wrong with an answer, in the words the model is given.
const (
	FaultCut      = "the answer was cut short before its end"
	FaultNoAnswer = "no answer was given"
	faultNotJSON  = "the answer was not readable JSON"
	faultShape    = "the answer did not have the agreed shape: "
)

const (
	keyFaults     = "faults_in_last_answer"
	keyLastAnswer = "last_answer"
)

// Step is one form of a step.
type Step struct {
	Name         string
	Form         string
	Tier         string
	Answer       json.RawMessage // the answer's description, for the model
	Retries      int
	Version      int
	IsRestricted bool
	IsSealed     bool
	Draft        error    // why the step is not the one its seal is of; nil without a seal
	StaleFor     []string // of the files its test cases rest on, those that are not as they were when it was sealed

	prompt, retry         string
	sealedWith            []string // the texts a rule takes words from for the model
	inputShape, wantShape *shape
	checks                []check
	isWriting             bool // a check writes into the answer
}

// check has a rule, or a function that counts what fails.
type check struct {
	name    string
	isRetry bool
	failing func(d data) int
	rule    *rule
}

// RecordedFault is a failed check that did not send the answer back. Items counts the items or groups that failed, or
// the sentences of a rule.
type RecordedFault struct {
	Check     string   `json:"check"`
	Items     int      `json:"items"`
	Sentences []string `json:"sentences,omitempty"`
}

type settings struct {
	Step         string `yaml:"step"`
	Tier         string `yaml:"tier"`
	IsRestricted bool   `yaml:"reads_raw_articles"`
	Version      int    `yaml:"version"`
	Forms        map[string]struct {
		Prompt []string `yaml:"prompt"`
		Input  string   `yaml:"input"`
	} `yaml:"forms"`
	Answer      string          `yaml:"answer"`
	Retry       *retrySettings  `yaml:"retry"`
	Checks      []checkSettings `yaml:"checks"`
	SealedWith  []string        `yaml:"sealed_with"`
	CasesRestOn []string        `yaml:"cases_rest_on"`

	retryFrom string       // the file that states retry
	script    *script      // the rules of the step's workflow, once a check names one
	lacks     map[lack]int // in how many forms
}

type retrySettings struct {
	Text  string `yaml:"text"`
	Times *int   `yaml:"times"`
}

func (r *retrySettings) check() error {
	switch {
	case r == nil:
		return errors.New("retry is missing: state it here or, for every step of a project, in its pipeline.yaml")
	case r.Times == nil:
		return errors.New("retry.times is missing or empty")
	case *r.Times < 0:
		return fmt.Errorf("retry.times is %d", *r.Times)
	case *r.Times == 0 && r.Text != "":
		return errors.New("retry.text is never sent at retry.times 0: take retry.text out")
	case *r.Times > 0 && r.Text == "":
		return errors.New("retry.text is missing or empty")
	}
	return nil
}

// lack is a path into the input that a check, by its place in the list, does not find in a form.
type lack struct {
	check int
	path  string
}

type checkSettings struct {
	Name      string         `yaml:"name"`
	OnFail    string         `yaml:"on_fail"`
	Form      string         `yaml:"form"`
	Rule      string         `yaml:"rule"`
	WriteInto string         `yaml:"write_into"`
	Row       map[string]any `yaml:",inline"`
}

// Load reads every form of the step, so that a fault in any of them is found, and returns the one named; for "" the only
// one it has.
func Load(ctx context.Context, dir, form string) (*Step, error) {
	forms, err := loadForms(ctx, dir)
	if err != nil {
		return nil, err
	}
	if form == "" && len(forms) == 1 {
		form = slices.Collect(maps.Keys(forms))[0]
	}
	return pickForm(dir, forms, form)
}

func pickForm(dir string, forms map[string]*Step, form string) (*Step, error) {
	s := forms[form]
	if s == nil {
		return nil, fmt.Errorf("%s has no form %q (it has: %s)", dir, form, strings.Join(slices.Sorted(maps.Keys(forms)), ", "))
	}
	return s, nil
}

// loadForms refuses a draft.
func loadForms(ctx context.Context, dir string) (map[string]*Step, error) {
	forms, err := loadDraft(ctx, dir)
	for _, s := range forms {
		if s.Draft != nil {
			return nil, s.Draft
		}
	}
	return forms, err
}

// loadDraft returns the forms of a step also when they are not what its seal is of.
func loadDraft(ctx context.Context, dir string) (map[string]*Step, error) {
	f, err := readFolder(ctx, dir)
	if err != nil {
		return nil, err
	}
	sealed, err := readSeal(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", sealPath(dir), err)
	}
	if sealed == nil {
		return f.forms, nil
	}
	draft := sealed.check(f)
	if draft != nil {
		draft = fmt.Errorf("%s: %w", sealPath(dir), draft)
	}
	stale := slices.DeleteFunc(slices.Sorted(maps.Keys(f.casesRestOn)), func(file string) bool { return sealed.CasesRestOn[file] == f.casesRestOn[file] })
	for _, s := range f.forms {
		s.IsSealed, s.Draft, s.StaleFor = draft == nil, draft, stale
	}
	return f.forms, nil
}

// folder is a step as its files are now.
type folder struct {
	version     int
	forms       map[string]*Step
	casesRestOn map[string]string // fingerprints by file
}

func readSettings(dir string) (path string, set *settings, err error) {
	path = filepath.Join(dir, paths.Step)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", nil, fmt.Errorf("reading step: %w", err)
	}
	set = &settings{lacks: make(map[lack]int)}
	if err := jsonl.DecodeYAML(raw, set); err != nil {
		return "", nil, fmt.Errorf("%s: %w", path, err)
	}
	return path, set, nil
}

func readFolder(ctx context.Context, dir string) (*folder, error) {
	path, set, err := readSettings(dir)
	if err != nil {
		return nil, err
	}
	whole, err := filepath.Abs(dir)
	if err == nil {
		err = set.takeRetry(path)
	}
	if err == nil {
		err = set.check(filepath.Base(whole))
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	f := &folder{set.Version, make(map[string]*Step), make(map[string]string)}
	for _, name := range slices.Sorted(maps.Keys(set.Forms)) {
		if f.forms[name], err = set.load(ctx, dir, name); err != nil {
			return nil, fmt.Errorf("%s: form %s: %w", path, name, err)
		}
	}
	if err := set.findLacking(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	sealedWith, err := readListed(path, "sealed_with", set.SealedWith)
	if err != nil {
		return nil, err
	}
	for _, s := range f.forms {
		s.sealedWith = sealedWith
	}
	restOn, err := readListed(path, "cases_rest_on", set.CasesRestOn)
	if err != nil {
		return nil, err
	}
	for i, file := range set.CasesRestOn {
		f.casesRestOn[file] = Fingerprint(restOn[i])
	}
	return f, nil
}

// takeRetry gives a step that states no retry the one of its project.
func (set *settings) takeRetry(path string) error {
	set.retryFrom = path
	if set.Retry != nil {
		return nil
	}
	root, err := paths.ProjectOf(filepath.Dir(path))
	if err != nil || root == "" {
		return err
	}
	set.retryFrom = filepath.Join(root, paths.Pipeline)
	_, set.Retry, err = readEntries(set.retryFrom)
	return err
}

// readListed returns the texts of the files that the step.yaml at path lists under key.
func readListed(path, key string, files []string) ([]string, error) {
	texts := make([]string, len(files))
	for i, file := range files {
		at, err := paths.Named(path, file)
		if err == nil {
			err = checkSameProject(filepath.Dir(path), filepath.Dir(at))
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, key, err)
		}
		text, err := os.ReadFile(at)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, key, err)
		}
		texts[i] = string(text)
	}
	return texts, nil
}

// findLacking refuses a check that reads a path which no form it is for has: it would pass on nothing.
func (set *settings) findLacking() error {
	for one, count := range set.lacks {
		given := set.Checks[one.check]
		if given.Form == "" && count < len(set.Forms) {
			continue
		}
		return fmt.Errorf("check %q: %s is in the input of no form the check is for", given.Name, one.path)
	}
	return nil
}

// check is given the name of the step's folder.
func (set *settings) check(folder string) error {
	if set.Step != folder {
		return fmt.Errorf("step is %q, not the name of its folder, %q", set.Step, folder)
	}
	for _, key := range []struct {
		name  string
		isSet bool
	}{
		{"tier", set.Tier != ""},
		{"forms", len(set.Forms) > 0},
		{"answer", set.Answer != ""},
		{"checks", len(set.Checks) > 0},
	} {
		if !key.isSet {
			return fmt.Errorf("%s is missing or empty", key.name)
		}
	}
	if err := set.Retry.check(); err != nil {
		return err
	}
	for i, c := range set.Checks {
		if c.Name == "" {
			return fmt.Errorf("check %d has no name", i+1)
		}
		if c.OnFail != "retry" && c.OnFail != "record" {
			return fmt.Errorf("check %q: on_fail must be retry or record, not %q", c.Name, c.OnFail)
		}
		if _, ok := set.Forms[c.Form]; c.Form != "" && !ok {
			return fmt.Errorf("check %q: the step has no form %q", c.Name, c.Form)
		}
	}
	return nil
}

func (set *settings) load(ctx context.Context, dir, form string) (*Step, error) {
	files := set.Forms[form]
	if len(files.Prompt) == 0 || files.Input == "" {
		return nil, errors.New("prompt and input must both be there")
	}
	s := &Step{
		Name: set.Step, Form: form, Tier: set.Tier, Retries: *set.Retry.Times,
		Version: set.Version, IsRestricted: set.IsRestricted,
	}
	own := filepath.Join(dir, paths.Step)
	var err error
	if s.prompt, err = joinFiles(own, files.Prompt...); err != nil {
		return nil, err
	}
	if set.Retry.Text != "" {
		if s.retry, err = joinFiles(set.retryFrom, set.Retry.Text); err != nil {
			return nil, err
		}
	}
	input, err := paths.Named(own, files.Input)
	if err != nil {
		return nil, err
	}
	if s.inputShape, err = loadShape(input); err != nil {
		return nil, err
	}
	for _, key := range []string{keyFaults, keyLastAnswer} {
		if s.inputShape.Properties[key] != nil {
			return nil, fmt.Errorf("%s: %q is added to the input of a retry and may not be a key of its own", files.Input, key)
		}
	}
	answer, err := paths.Named(own, set.Answer)
	if err != nil {
		return nil, err
	}
	if s.wantShape, s.Answer, err = loadAnswerShape(answer); err != nil {
		return nil, err
	}
	if s.wantShape.Properties[itemRoot] != nil {
		return nil, fmt.Errorf("%s: %q is the item of a check in a path and may not be a key at the top", set.Answer, itemRoot)
	}
	for i := range set.Checks {
		given := &set.Checks[i]
		if given.Form != "" && given.Form != form {
			continue
		}
		c := newCompiler(s.wantShape, s.inputShape)
		one, err := set.compile(ctx, dir, c, given)
		if err != nil {
			return nil, fmt.Errorf("check %q: %w", given.Name, err)
		}
		s.checks = append(s.checks, one)
		s.isWriting = s.isWriting || given.WriteInto != ""
		for path := range c.lacks {
			set.lacks[lack{i, path}]++
		}
	}
	return s, nil
}

func (set *settings) compile(ctx context.Context, dir string, c compiler, given *checkSettings) (one check, err error) {
	one = check{name: given.Name, isRetry: given.OnFail == "retry"}
	switch {
	case given.Row["script"] != nil:
		err = errors.New("a check names its function alone: take script out, and name the file once, under rules in the workflow.yaml of the step's workflow")
	case given.Rule == "":
		c.writeInto = given.WriteInto
		one.failing, err = c.row(given.Row)
	case len(given.Row) > 0 || given.WriteInto != "":
		err = errors.New("a check by a rule has no test of its own")
	default:
		one.rule, err = set.rule(ctx, dir, given.Rule)
	}
	return one, err
}

// rule reads the rules once for all the checks that name one.
func (set *settings) rule(ctx context.Context, dir, function string) (r *rule, err error) {
	if set.script == nil {
		if set.script, err = rulesOfStep(ctx, dir); err != nil {
			return nil, err
		}
	}
	s := set.script
	if r, err = s.rule(function); err != nil {
		return nil, err
	}
	if !slices.Equal(slices.Sorted(slices.Values(r.Takes)), []string{ruleAnswer, ruleInput}) {
		return nil, fmt.Errorf("%s: %s takes %s: a check gives it input and answer", s.path, function, cmp.Or(strings.Join(r.Takes, ", "), "nothing"))
	}
	return r, nil
}

// joinFiles joins the texts that the file from names.
func joinFiles(from string, names ...string) (string, error) {
	texts := make([]string, len(names))
	for i, name := range names {
		path, err := paths.Named(from, name)
		if err != nil {
			return "", err
		}
		if texts[i], err = readText(path); err != nil {
			return "", err
		}
	}
	return strings.Join(texts, "\n\n"), nil
}

var (
	includeLine = regexp.MustCompile(`^\{\{include ([^\s{}](?:[^{}]*[^\s{}])?)\}\}$`)
	includeMark = regexp.MustCompile(`\{\{[ \t]*include\b`) // also in one that is written wrong, which no model should be given
)

// readText puts the text of a file in the place of each line {{include FILE}} that names it.
func readText(path string) (string, error) {
	text, above, err := readPlain(path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !includeMark.MatchString(line) {
			continue
		}
		if lines[i], err = readIncluded(path, strings.TrimSuffix(line, "\r")); err != nil {
			return "", fmt.Errorf("%s, line %d: %w", path, above+i+1, err)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func readIncluded(from, line string) (string, error) {
	named := includeLine.FindStringSubmatch(line)
	if named == nil {
		return "", errors.New("{{include FILE}} must be the whole line, written just so")
	}
	path, err := paths.Named(from, named[1])
	if err != nil {
		return "", fmt.Errorf("%s: %w", line, err)
	}
	text, _, err := readPlain(path)
	if err == nil && includeMark.MatchString(text) {
		err = errors.New("the file has an {{include}} itself: one that is included must be whole")
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", line, err)
	}
	return text, nil
}

// readPlain returns the text of a file for a model, and how many lines of the file stand above it.
func readPlain(path string) (text string, above int, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", 0, explainMissing(path, err)
	}
	if text, above, err = cutHeader(strings.TrimRight(string(raw), "\r\n")); err != nil {
		return "", 0, fmt.Errorf("%s: %w", path, err)
	}
	return text, above, nil
}

var headerKey = regexp.MustCompile(`^[A-Za-z_][\w-]*:(\s|$)`)

// cutHeader leaves out a header block, which is about the file and not for the model, with the empty lines under it. What
// opens like one and is none is refused: cut or kept, the model would get another text than the file's author meant.
func cutHeader(text string) (rest string, cut int, err error) {
	lines := strings.Split(text, "\n")
	isEdge := func(line string) bool { return strings.TrimRight(line, " \t\r") == "---" }
	if len(lines) < 2 || !isEdge(lines[0]) || !headerKey.MatchString(lines[1]) {
		return text, 0, nil
	}
	const hint = "; if the first line is a horizontal rule, put an empty line under it"
	end := slices.IndexFunc(lines[1:], isEdge) + 1
	if end == 0 {
		return "", 0, errors.New("the header block has no closing line ---" + hint)
	}
	var header map[string]any
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &header); err != nil {
		return "", 0, fmt.Errorf("the header block is no YAML of keys and values: %w%s", err, hint)
	}
	for cut = end + 1; cut < len(lines) && strings.TrimRight(lines[cut], "\r") == ""; cut++ {
	}
	return strings.Join(lines[cut:], "\n"), cut, nil
}

// explainMissing says what to do about a file that is missing because the folder it is reached through was never fetched.
func explainMissing(path string, err error) error {
	for dir := filepath.Dir(path); errors.Is(err, fs.ErrNotExist) && dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		entries, dirErr := os.ReadDir(dir)
		if errors.Is(dirErr, fs.ErrNotExist) {
			continue
		}
		if dirErr == nil && len(entries) == 0 {
			return fmt.Errorf("%w: the folder %s is empty; if it is linked to another repository, fetch it with: git submodule update --init", err, dir)
		}
		break
	}
	return err
}

// Served is what a line-up gives the form its profile by.
func (s *Step) Served() config.Served {
	return config.Served{Prompt: s.Name, Form: s.Form, Tier: s.Tier}
}

// Heading names the form and the version of its text as a ranking page does.
func (s *Step) Heading() string {
	unsealed := ""
	if !s.IsSealed {
		unsealed = ", not sealed"
	}
	return fmt.Sprintf("Form: %s — prompt version %d%s (`%s`)", s.Form, s.Version, unsealed, s.Fingerprint()[:8])
}

// CheckInput says where the input differs from its description.
func (s *Step) CheckInput(input json.RawMessage) error {
	if err := s.inputShape.hold(input, "$"); err != nil {
		return fmt.Errorf("the input did not have the described shape: %w", err)
	}
	return nil
}

// Texts returns the two texts of a call.
func (s *Step) Texts(input json.RawMessage) (prompt, text string) {
	return s.prompt, string(compact(input))
}

// RetryTexts returns the two texts of the call that sends an answer back.
func (s *Step) RetryTexts(input json.RawMessage, faults []string, lastAnswer string) (prompt, text string) {
	last := []byte(lastAnswer)
	if !json.Valid(last) {
		last = encode(lastAnswer)
	}
	// Written at the end by hand: the rest of the input stays as it was, its order of keys too.
	added := fmt.Sprintf(`%q:%s,%q:%s}`, keyFaults, encode(faults), keyLastAnswer, compact(last))
	given := strings.TrimSuffix(string(compact(input)), "}")
	if given != "{" {
		given += ","
	}
	return s.prompt + "\n\n" + s.retry, given + added
}

// Judged is what the checks make of an answer. One with Faults is sent back; without, Text is the answer to hand on,
// with what the checks write into it, and Recorded the faults to keep beside it. Counted is Faults by name and count,
// with no word of the answer.
type Judged struct {
	Text     string
	Faults   []string
	Counted  []string
	Recorded []RecordedFault
}

// Judge fails with ErrRule. The input has passed CheckInput.
func (s *Step) Judge(ctx context.Context, input json.RawMessage, text string) (Judged, error) {
	answer, err := decode([]byte(text))
	if err != nil {
		return Judged{Faults: []string{faultNotJSON}, Counted: []string{faultNotJSON}}, nil //nolint:nilerr // a fault of the answer
	}
	var faults, counted []string
	for _, fault := range s.wantShape.faults(answer, "$") {
		faults = append(faults, faultShape+fault)
	}
	if len(faults) > 0 {
		return Judged{Faults: faults, Counted: []string{fmt.Sprintf("%s (%d)", strings.TrimSuffix(faultShape, ": "), len(faults))}}, nil
	}
	d := data{answer: answer}
	d.input, _ = decode(input)
	recorded := []RecordedFault{}
	for _, c := range s.checks {
		fault := RecordedFault{Check: c.name}
		if c.rule == nil {
			fault.Items = c.failing(d)
		} else {
			if fault.Sentences, err = c.rule.faults(ctx, input, json.RawMessage(text)); err != nil {
				return Judged{}, fmt.Errorf("check %q: %w", c.name, err)
			}
			fault.Items = len(fault.Sentences)
		}
		switch {
		case fault.Items == 0:
		case !c.isRetry:
			recorded = append(recorded, fault)
		case c.rule != nil:
			faults = append(faults, fault.Sentences...)
			counted = append(counted, fmt.Sprintf("%s (%d)", c.name, fault.Items))
		default:
			faults, counted = append(faults, c.name), append(counted, c.name)
		}
	}
	if len(faults) > 0 {
		return Judged{Faults: faults, Counted: counted}, nil
	}
	if s.isWriting {
		text = string(encode(d.answer))
	}
	return Judged{Text: text, Recorded: recorded}, nil
}
