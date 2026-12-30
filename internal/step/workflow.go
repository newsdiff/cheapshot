package step

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
	"gopkg.in/yaml.v3"
)

// workflow is a folder with steps that hand records on to each other. docs/project-files.md is the contract of its files.
type workflow struct {
	dir          string
	set          workflowSettings
	described    map[string]*shape // the records of records.json
	script       *script           // the file under rules
	rules        map[string]*rule  // those that workflow.yaml names, by function
	fingerprints map[string]string // by file
}

type workflowSettings struct {
	Decides string     `yaml:"decides"`
	About   string     `yaml:"about"`
	Rules   string     `yaml:"rules"`
	Takes   []string   `yaml:"takes"`
	Gives   []string   `yaml:"gives"`
	Steps   []workStep `yaml:"steps"`
}

type workStep struct {
	Title    string `yaml:"title"`
	Rule     string `yaml:"rule"`
	Prompt   string `yaml:"prompt"`
	Layout   string `yaml:"layout"`
	Input    string `yaml:"input"`
	Each     string `yaml:"each"`
	OnlyWhen string `yaml:"only_when"`
	Writes   names  `yaml:"writes"`

	forms  map[string]*Step
	layout *layout
	at     string // where the prompt or the layout lies
}

// names is written as one name or as a list.
type names []string

func (n *names) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*n = names{node.Value}
		return nil
	}
	return node.Decode((*[]string)(n))
}

func loadWorkflow(ctx context.Context, dir string) (*workflow, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	w := &workflow{dir: dir, rules: make(map[string]*rule), fingerprints: make(map[string]string)}
	path := filepath.Join(dir, paths.Workflow)
	raw, err := w.read(paths.Workflow)
	if err != nil {
		return nil, err
	}
	if err := jsonl.DecodeYAML(raw, &w.set); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := w.describe(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := w.readRules(ctx); err != nil {
		return nil, err
	}
	for i := range w.set.Steps {
		s := &w.set.Steps[i]
		if err := w.load(ctx, s); err != nil {
			return nil, fmt.Errorf("%s: step %d, %q: %w", path, i+1, s.Title, err)
		}
	}
	if err := w.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return w, nil
}

// readRules reads the script of the rules, and records the fingerprint of every one beside it: each can be imported.
func (w *workflow) readRules(ctx context.Context) (err error) {
	if w.script, err = loadRules(ctx, filepath.Join(w.dir, paths.Workflow), w.set.Rules); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(w.script.path), "*.py"))
	if err != nil {
		return err
	}
	for _, file := range files {
		if _, err := w.read(rulesFolder + "/" + filepath.Base(file)); err != nil {
			return err
		}
	}
	return nil
}

// describe reads records.json, of the workflow's own folder where it has one, else of the folder above, its group.
func (w *workflow) describe() error {
	path := filepath.Join(w.dir, "records.json")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		path = filepath.Join(filepath.Dir(w.dir), "records.json")
	}
	records, err := loadShape(path)
	if err != nil {
		return err
	}
	if len(records.Required) < len(records.Properties) {
		return fmt.Errorf("%s: required must name every record: takes says which are handed in, and all of those must be there", path)
	}
	w.described = records.Properties
	for _, name := range w.set.Takes {
		if w.described[name] == nil {
			return fmt.Errorf("takes: %s does not describe %q", path, name)
		}
	}
	for _, name := range w.set.Gives {
		if w.described[name] == nil {
			return fmt.Errorf("gives: %s does not describe %q", path, name)
		}
	}
	return nil
}

func (w *workflow) named(name string) (string, error) {
	return paths.Named(filepath.Join(w.dir, paths.Workflow), name)
}

// read reads a file by the name that workflow.yaml has for it, and records its fingerprint.
func (w *workflow) read(name string) ([]byte, error) {
	path, err := w.named(name)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	w.fingerprints[name] = Fingerprint(string(raw))
	return raw, err
}

func (w *workflow) load(ctx context.Context, s *workStep) error {
	if err := s.check(); err != nil {
		return err
	}
	var err error
	if s.Rule == "" {
		if s.at, err = w.named(s.Prompt + s.Layout); err != nil {
			return err
		}
	}
	switch {
	case s.Prompt != "":
		if err := checkSameProject(w.dir, s.at); err != nil {
			return err
		}
		if s.forms, err = loadForms(ctx, s.at); err != nil {
			return err
		}
	case s.Layout != "":
		raw, err := w.read(s.Layout)
		if err != nil {
			return err
		}
		if s.layout, err = readLayout(raw); err != nil {
			return fmt.Errorf("%s: %w", s.Layout, err)
		}
	}
	own, err := w.script.rule(s.function())
	if err != nil {
		return err
	}
	w.rules[own.function] = own
	return nil
}

// check refuses keys that do not go together.
func (s *workStep) check() error {
	switch {
	case s.Title == "":
		return errors.New("title is missing")
	case !isOne(s.Rule, s.Prompt, s.Layout):
		return errors.New("a step has exactly one of rule, prompt and layout")
	case len(s.Writes) == 0 || (len(s.Writes) > 1 && s.Rule == ""):
		return errors.New("writes takes one name, and with rule also a list")
	case s.Rule != "" && s.Input != "":
		return errors.New("input goes with prompt and layout")
	case s.Rule == "" && s.Input == "":
		return errors.New("a prompt and a layout need input, the rule that says what they are given")
	case s.Prompt == "" && (s.Each != "" || s.OnlyWhen != ""):
		return errors.New("each and only_when go with prompt")
	}
	return nil
}

// isOne says whether exactly one of the texts is there.
func isOne(texts ...string) bool {
	return len(slices.DeleteFunc(texts, func(text string) bool { return text == "" })) == 1
}

// function returns the rule the step calls, or the one that prepares its input.
func (s *workStep) function() string { return s.Rule + s.Input }

// reads returns the records the step needs.
func (w *workflow) reads(s *workStep) []string {
	reads := slices.Clone(w.rules[s.function()].Takes)
	if s.Each == "" {
		return reads
	}
	reads = slices.DeleteFunc(reads, func(name string) bool { return name == itemRoot })
	if slices.Contains(reads, s.Each) {
		return reads
	}
	return append(reads, s.Each)
}

// check follows every record through the steps. A step can be skipped when a record it reads may not be there.
func (w *workflow) check() error {
	if len(w.set.Takes) == 0 || len(w.set.Gives) == 0 || len(w.set.Steps) == 0 {
		return errors.New("takes, gives or steps is missing or empty")
	}
	all := slices.Concat(w.set.Takes, w.set.Gives)
	for i := range w.set.Steps {
		all = append(all, w.set.Steps[i].Writes...)
	}
	if slices.Contains(all, itemRoot) {
		return fmt.Errorf("a record may not be named %q, the word for one item under each", itemRoot)
	}
	isSure := make(map[string]bool) // false for a record that may not be there
	for _, name := range w.set.Takes {
		isSure[name] = true
	}
	for i := range w.set.Steps {
		s := &w.set.Steps[i]
		canBeSkipped := s.OnlyWhen != ""
		for _, name := range w.reads(s) {
			sure, isKnown := isSure[name]
			if !isKnown {
				return fmt.Errorf("%q reads %q, which is neither taken nor written above it", s.Title, name)
			}
			canBeSkipped = canBeSkipped || !sure
		}
		for _, name := range s.Writes {
			switch {
			case !canBeSkipped:
				isSure[name] = true
			case isSure[name]:
			case s.Prompt == "":
				return fmt.Errorf("%q may be skipped and writes %q, which may not be there before it", s.Title, name)
			default:
				isSure[name] = false
			}
		}
	}
	for _, name := range w.set.Gives {
		if !isSure[name] {
			return fmt.Errorf("gives has %q, which may not be there at the end", name)
		}
	}
	return nil
}

// Call is one call of a prompt step: the form, the item it is for (nil without each) and the input, which fits the form.
type Call struct {
	Prompt string
	Step   *Step
	Item   json.RawMessage
	Input  json.RawMessage
}

// Answered is the answer kept of a call, and how it came.
type Answered struct {
	Form string `json:"form"`
	*Asked
	Draw           int             `json:"draw"`
	Tries          int             `json:"tries"`
	RecordedFaults []RecordedFault `json:"recorded_faults"`
	Replies        []Reply         `json:"answers"`
	Text           string          `json:"-"`
}

// Asked is the profile of the line-up that a form was asked on.
type Asked struct {
	Profile  string          `json:"profile,omitempty"`
	Model    string          `json:"model,omitempty"`
	Maker    string          `json:"maker,omitempty"`
	Call     string          `json:"call,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
}

// Reply is what one answer of a model used. The accepted one is the last of its call; those before it were sent back or
// belong to a draw given up, and were paid for too.
type Reply struct {
	Draw          int      `json:"draw"`
	ReportedModel string   `json:"reported_model,omitempty"`
	Usage         *Usage   `json:"usage,omitempty"`
	CostUSD       *float64 `json:"cost_usd,omitempty"`
	Version       string   `json:"command_version,omitempty"`
	LatencyMs     int64    `json:"latency_ms"`
	FromStore     bool     `json:"from_store"`
}

// Usage counts cached input as input and thinking as output: the makers differ in which part they report apart.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	OutputTokens     int `json:"output_tokens"`
	ThinkingTokens   int `json:"thinking_tokens,omitempty"`
}

func (u *Usage) Add(other *Usage) *Usage {
	if other == nil {
		return u
	}
	var sum Usage
	if u != nil {
		sum = *u
	}
	sum.InputTokens += other.InputTokens
	sum.CacheReadTokens += other.CacheReadTokens
	sum.CacheWriteTokens += other.CacheWriteTokens
	sum.OutputTokens += other.OutputTokens
	sum.ThinkingTokens += other.ThinkingTokens
	return &sum
}

// Ask gives an accepted answer to every call of one step, in their order, or fails.
type Ask func(ctx context.Context, calls []Call) ([]Answered, error)

// WorkflowRun says what was run and with which files.
type WorkflowRun struct {
	Workflow     string            `json:"workflow"`
	Fingerprints map[string]string `json:"fingerprints"`
	Steps        []stepRun         `json:"steps"`
}

type stepRun struct {
	Title  string     `json:"title"`
	Did    string     `json:"did"`
	Prompt *promptRun `json:"prompt,omitempty"`
	*Asked            // nil when two profiles answered: then each call names its own
	Calls  []Answered `json:"calls,omitempty"`
}

func (r *stepRun) nameAskedOnce() {
	if len(r.Calls) == 0 || r.Calls[0].Asked == nil { // a stored answer of a case names nobody
		return
	}
	if slices.ContainsFunc(r.Calls, func(a Answered) bool { return a.Profile != r.Calls[0].Profile }) {
		return
	}
	r.Asked = r.Calls[0].Asked
	for i := range r.Calls {
		r.Calls[i].Asked = nil
	}
}

// promptRun is a prompt as a run found it, whether or not a call was made.
type promptRun struct {
	Name         string            `json:"name"`
	Version      int               `json:"version"`
	IsSealed     bool              `json:"sealed"`
	Fingerprints map[string]string `json:"fingerprints"` // by form
}

func (s *workStep) promptRun() *promptRun {
	if s.Prompt == "" {
		return nil
	}
	run := &promptRun{Fingerprints: make(map[string]string)}
	for name, form := range s.forms {
		run.Name, run.Version, run.IsSealed = form.Name, form.Version, form.IsSealed
		run.Fingerprints[name] = form.Fingerprint()
	}
	return run
}

// records are JSON texts by name, kept as they were written: a model is given them in that order of keys.
type records = map[string]json.RawMessage

// run is handed the records taken as its state, and writes into it.
func (w *workflow) run(ctx context.Context, state records, ask Ask) (given records, did *WorkflowRun, err error) {
	did = &WorkflowRun{Workflow: filepath.Base(w.dir), Fingerprints: w.fingerprints}
	for _, name := range w.set.Takes {
		if err := w.described[name].hold(state[name], name); err != nil {
			return nil, nil, fmt.Errorf("%s takes: %w", did.Workflow, err)
		}
	}
	for i := range w.set.Steps {
		s := &w.set.Steps[i]
		one := stepRun{Title: s.Title, Did: "skipped", Prompt: s.promptRun()}
		if !slices.ContainsFunc(w.reads(s), func(name string) bool { return state[name] == nil }) {
			one.Did = "ran"
			switch {
			case s.Prompt != "":
				one.Calls, err = w.prompt(ctx, s, state, ask)
				if one.Calls == nil {
					one.Did = "made no call"
				}
				one.nameAskedOnce()
			case s.Layout != "":
				err = w.fill(ctx, s, state)
			default:
				err = w.apply(ctx, s, state)
			}
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %q: %w", did.Workflow, s.Title, err)
		}
		did.Steps = append(did.Steps, one)
	}
	given = make(records)
	for _, name := range w.set.Gives {
		given[name] = w.described[name].trim(state[name])
		if err := w.described[name].hold(given[name], name); err != nil {
			return nil, nil, fmt.Errorf("%s gives: %w", did.Workflow, err)
		}
	}
	return given, did, nil
}

// call runs a rule on the records it takes.
func (w *workflow) call(ctx context.Context, function string, state records) (json.RawMessage, error) {
	r := w.rules[function]
	return r.run(ctx, object(r.Takes, state))
}

func (w *workflow) apply(ctx context.Context, s *workStep, state records) error {
	out, err := w.call(ctx, s.Rule, state)
	if err != nil {
		return err
	}
	written, err := s.written(out)
	maps.Copy(state, written)
	return err
}

// written reads what the rule of a rule step returned.
func (s *workStep) written(out []byte) (written records, err error) {
	if err := jsonl.DecodeStrict(out, &written); err != nil {
		return nil, fmt.Errorf("%s: the output is not one object: %s", s.Rule, show(string(out)))
	}
	if err := sameNames(s.Writes, written); err != nil {
		return nil, fmt.Errorf("%s: what it returned is not what writes names: %w", s.Rule, err)
	}
	return written, nil
}

func (w *workflow) fill(ctx context.Context, s *workStep, state records) error {
	out, err := w.call(ctx, s.Input, state)
	if err != nil {
		return err
	}
	made, err := s.printed(out)
	if err != nil {
		return err
	}
	state[s.Writes[0]] = encode(made)
	return nil
}

// printed fills the layout with what its input rule returned.
func (s *workStep) printed(out []byte) (*filled, error) {
	var given struct {
		Now    json.RawMessage `json:"now"`
		Before json.RawMessage `json:"before"`
	}
	if err := jsonl.DecodeStrict(out, &given); err != nil {
		return nil, fmt.Errorf(`%s: the output is not {"now": {...}, "before": [...]}: %w`, s.Input, err)
	}
	made, err := s.layout.fill(given.Now, given.Before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Layout, err)
	}
	return made, nil
}

// prompt returns no calls when there were none to make; the record then stays as it was.
func (w *workflow) prompt(ctx context.Context, s *workStep, state records, ask Ask) ([]Answered, error) {
	items := []json.RawMessage{nil}
	if s.Each != "" {
		if err := json.Unmarshal(state[s.Each], &items); err != nil {
			return nil, fmt.Errorf("each: %s is not a list", s.Each)
		}
	}
	var calls []Call
	for _, item := range items {
		call, err := w.prepare(ctx, s, state, item)
		if err != nil {
			return nil, err
		}
		if call != nil {
			calls = append(calls, *call)
		}
	}
	if len(calls) == 0 && s.OnlyWhen != "" {
		return nil, nil
	}
	answers := []Answered{}
	if len(calls) > 0 {
		var err error
		if answers, err = ask(ctx, calls); err != nil {
			return nil, err
		}
	}
	if s.Each == "" {
		state[s.Writes[0]] = json.RawMessage(answers[0].Text)
		return answers, nil
	}
	type answeredItem struct {
		Item   json.RawMessage `json:"item"`
		Answer json.RawMessage `json:"answer"`
	}
	list := []answeredItem{}
	for i := range answers {
		list = append(list, answeredItem{calls[i].Item, json.RawMessage(answers[i].Text)})
	}
	state[s.Writes[0]] = encode(list)
	return answers, nil
}

func (w *workflow) prepare(ctx context.Context, s *workStep, state records, item json.RawMessage) (*Call, error) {
	if item != nil {
		state = maps.Clone(state)
		state[itemRoot] = item
	}
	out, err := w.call(ctx, s.Input, state)
	if err != nil {
		return nil, err
	}
	return s.asked(out, item)
}

// asked reads what the input rule of a prompt returned, nil when it answers that no call is made.
func (s *workStep) asked(out []byte, item json.RawMessage) (*Call, error) {
	var given struct {
		Form  string          `json:"form"`
		Input json.RawMessage `json:"input"`
	}
	if err := jsonl.DecodeStrict(out, &given); err != nil || (given.Form == "") != (given.Input == nil) {
		return nil, fmt.Errorf(`%s: the output is neither {"form": ..., "input": ...} nor {}: %s`, s.Input, show(string(out)))
	}
	if given.Form == "" {
		if s.OnlyWhen == "" {
			return nil, fmt.Errorf("%s: the answer is no call, and the step has no only_when", s.Input)
		}
		return nil, nil
	}
	form, err := pickForm(s.Prompt, s.forms, given.Form)
	if err == nil {
		err = form.CheckInput(given.Input)
	}
	if err != nil {
		return nil, fmt.Errorf("%s, form %s: %w", s.Prompt, given.Form, err)
	}
	return &Call{s.Prompt, form, item, given.Input}, nil
}

// sameNames says which name is missing or one too many.
func sameNames[V any](want []string, have map[string]V) error {
	for _, name := range want {
		if _, ok := have[name]; !ok {
			return fmt.Errorf("%q is missing", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(have)) {
		if !slices.Contains(want, name) {
			return fmt.Errorf("%q is not asked for", name)
		}
	}
	return nil
}
