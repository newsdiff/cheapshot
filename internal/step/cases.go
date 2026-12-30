package step

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
)

const (
	kindFiles   = "workflow files"
	kindRuns    = "whole runs"
	kindSecond  = "second runs"
	kindPages   = "written pages"
	kindCases   = "test cases"
	kindLineup  = "line-up file"
	kindFaults  = "table of faults"
	kindReferee = "referee"
)

// Where the tests lie, in the project's folder; in no project in the workflow's, or in the step's own.
const (
	wholeRuns   = "tests/runs"    // RUN.json
	promptCases = "tests/prompts" // PROMPT/FORM/CASE/
)

// casesOf returns the folder that holds the test cases of the step in the folder dir, by form.
func casesOf(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	home, err := paths.TopOf(filepath.Join(dir, paths.Step))
	return filepath.Join(home, promptCases, filepath.Base(dir)), err
}

// tally counts what holds, by kind, and names each failure.
type tally struct {
	base        string // the folder that paths are named from
	said        strings.Builder
	held, count map[string]int
	chains      map[string]*Chain      // what a whole run can be of, by name: nil for one that does not load
	isWriting   bool                   // of the pages: write what they lack, in place of a failure
	overview    map[rankedForm]figures // of the project's ranking page, nil when it was never written
	faults      *FaultTable            // nil without one, and for one that cannot be read
}

func (t *tally) add(kind, path string, err error) {
	t.count[kind]++
	if err == nil {
		t.held[kind]++
		return
	}
	fmt.Fprintf(&t.said, "FAILS %s: %s: %v\n", kind, t.name(path), err)
}

func (t *tally) name(path string) string {
	if name, err := filepath.Rel(t.base, path); err == nil {
		return name
	}
	return path
}

// Test holds the project that dir lies in, or the one workflow in the folder only, to its files and its tests, on stored
// answers: no model is called.
func Test(ctx context.Context, dir, only string, isWriting bool, out io.Writer) error {
	t := &tally{held: make(map[string]int), count: make(map[string]int), chains: make(map[string]*Chain), isWriting: isWriting}
	root, err := paths.ProjectOf(cmp.Or(only, dir))
	if err == nil && only != "" {
		only, err = filepath.Abs(only)
	}
	if err != nil {
		return err
	}
	t.base = cmp.Or(root, filepath.Dir(only))
	if root != "" {
		if t.overview, err = readOverview(root); err != nil {
			return err
		}
		t.testFaults(root)
	}
	switch {
	case only != "":
		t.testAlone(ctx, root, only)
	case root == "":
		return fmt.Errorf("%w: run it in the project's folder, or name the folder of a workflow", errNoProject)
	default:
		t.testProject(ctx, root)
	}
	if ctx.Err() != nil {
		return ctx.Err() // what failed since then failed by that
	}

	isWhole := true
	for _, kind := range []string{kindFiles, kindRuns, kindSecond, kindPages, kindCases, kindLineup, kindFaults, kindReferee} {
		fmt.Fprintf(&t.said, "%s: %d of %d\n", kind, t.held[kind], t.count[kind])
		isWhole = isWhole && t.held[kind] == t.count[kind]
	}
	if _, err := io.WriteString(out, t.said.String()); err != nil {
		return err
	}
	if !isWhole {
		return errors.New("not every test holds")
	}
	return nil
}

func (t *tally) testFaults(root string) {
	table, err := LoadFaults(root)
	if table == nil && err == nil {
		return
	}
	t.add(kindFaults, filepath.Join(root, FaultsFile), err)
	if err == nil {
		t.faults = table
		t.said.WriteString(table.Notice())
	}
}

// testReferee holds the prompt of the referees to its rules, like any step's, and its cases: a kind of theirs is of no
// table, because no line-up is scored by it.
func (t *tally) testReferee(ctx context.Context, root string, named []string) {
	r, err := LoadReferee(ctx, root, t.faults, named)
	if r == nil && err == nil {
		return
	}
	dir := filepath.Join(root, RefereeFolder)
	switch {
	case err != nil:
	case r.Step.Draft != nil:
		err = r.Step.Draft
	case !r.Step.IsSealed:
		err = fmt.Errorf("it was never sealed: run cheapshot seal %s", dir)
	}
	t.add(kindReferee, dir, err)
	if err == nil {
		t.testPrompt(ctx, dir, map[string]*Step{r.Step.Form: r.Step}, nil)
	}
}

// testAlone tests one workflow: in a project one that pipeline.yaml names, or one in no project.
func (t *tally) testAlone(ctx context.Context, root, folder string) {
	if err := checkNamed(root, folder); err != nil {
		t.add(kindFiles, filepath.Join(folder, paths.Workflow), err)
		return
	}
	t.testWorkflow(ctx, folder)
	t.testRuns(ctx, filepath.Join(cmp.Or(root, folder), wholeRuns), root != "")
}

func (t *tally) testProject(ctx context.Context, root string) {
	path := filepath.Join(root, paths.Pipeline)
	entries, err := readPipeline(root)
	if err != nil {
		t.add(kindFiles, path, fmt.Errorf("%w; no workflow was tested", err))
		return
	}
	named := workflowsOf(entries)
	for _, name := range named {
		t.testWorkflow(ctx, filepath.Join(root, name))
	}
	t.findUnnamed(root, named)
	lineup, lineupErr := LoadLineup(root, "")
	t.add(kindLineup, filepath.Join(root, lineupFile), lineupErr)
	if lineupErr == nil && t.faults != nil {
		t.testReferee(ctx, root, lineup.Referees)
	}

	for i := range entries {
		if loadErr := entries[i].load(ctx, root); loadErr != nil {
			err = errors.Join(err, fmt.Errorf("entry %d: %w", i+1, loadErr))
		}
	}
	t.add(kindFiles, path, err)
	for i := range entries {
		if e := &entries[i]; e.Chain != "" {
			t.chains[e.Chain] = e.joined
		}
	}
	t.testRuns(ctx, filepath.Join(root, wholeRuns), false)
	if err == nil {
		t.findUnasked(root)
		front := filepath.Join(root, "README.md")
		page, err := withDiagram(front, entries)
		t.testPage(front, page, err)
	}
}

// workflowsOf returns every workflow the entries name, once.
func workflowsOf(entries []entry) (names []string) {
	for i := range entries {
		for _, name := range entries[i].folders() {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// findUnnamed looks everywhere in the project but in hidden folders, which may hold another copy of it, and in another
// project inside it.
func (t *tally) findUnnamed(root string, named []string) {
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, at fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case at.IsDir() && path != "." && strings.HasPrefix(at.Name(), "."):
			return fs.SkipDir
		case at.IsDir():
			if home, err := paths.ProjectOf(filepath.Join(root, path)); err != nil || home != root {
				return cmp.Or(err, fs.SkipDir)
			}
		case at.Name() == paths.Workflow && !slices.Contains(named, filepath.Dir(path)):
			t.add(kindFiles, filepath.Join(root, path), errNotNamed)
		}
		return nil
	})
	if err != nil {
		t.add(kindFiles, root, err)
	}
}

// findUnasked names each folder of test cases that is of no prompt of the project.
func (t *tally) findUnasked(root string) {
	dir := filepath.Join(root, promptCases)
	prompts, err := Prompts(root)
	found, errFound := folders(dir, "")
	if !errors.Is(errFound, fs.ErrNotExist) {
		err = errors.Join(err, errFound)
	}
	if err != nil {
		t.add(kindCases, dir, err)
		return
	}
	for _, name := range found {
		if name != filepath.Base(RefereeFolder) && !slices.ContainsFunc(prompts, func(p Prompt) bool { return p.Name == name }) {
			t.add(kindCases, filepath.Join(dir, name), errors.New("the project has no prompt of this name"))
		}
	}
}

func (t *tally) testWorkflow(ctx context.Context, folder string) {
	c, err := loadAlone(ctx, folder)
	t.add(kindFiles, folder, err)
	t.chains[t.name(folder)] = c
	if err != nil {
		return
	}
	w := c.workflows[0]
	page, err := w.page()
	t.testPage(filepath.Join(folder, "README.md"), page, err)
	isTested := make(map[string]bool)
	for i := range w.set.Steps {
		if s := &w.set.Steps[i]; s.Prompt != "" && !isTested[s.at] {
			isTested[s.at] = true
			t.testPrompt(ctx, s.at, s.forms, t.faults)
		}
	}
}

// testPrompt tests every case of a prompt, where it has any, and holds the files they rest on and the ranking page
// against the prompt as it is.
func (t *tally) testPrompt(ctx context.Context, dir string, steps map[string]*Step, faults *FaultTable) {
	pack, err := casesOf(dir)
	var forms []string
	if err == nil {
		forms, err = folders(pack, "")
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.add(kindCases, dir, err)
	}
	marks := make(map[string]string) // of the pack, by the heading of its form; "" when a case cannot be read
	for _, form := range forms {
		s, err := pickForm(dir, steps, form)
		names, listErr := folders(filepath.Join(pack, form), "")
		if err := errors.Join(err, listErr); err != nil {
			t.add(kindCases, filepath.Join(pack, form), err)
			continue
		}
		var texts []string
		isRead := len(names) > 0
		for _, name := range names {
			at := filepath.Join(pack, form, name)
			files, err := testCase(ctx, at, s, faults)
			t.add(kindCases, at, err)
			texts, isRead = append(texts, files...), isRead && files != nil
		}
		if isRead {
			marks[s.Heading()] = packMark(Fingerprint(texts...))
		} else if len(names) > 0 {
			marks[s.Heading()] = ""
		}
	}
	for _, file := range slices.Collect(maps.Values(steps))[0].StaleFor { // the same for every form
		if at, err := paths.Named(filepath.Join(dir, paths.Step), file); err == nil {
			file = t.name(at)
		}
		fmt.Fprintf(&t.said, "NOTICE %s is not as it was when %s was sealed, and the prompt's test cases rest on it. Look them over, then run cheapshot seal\n", file, t.name(dir))
	}
	t.compareRanking(filepath.Join(dir, RankingFile), marks)
}

// testCase loads a case and holds the answers that a person wrote beside it, where there are any, to its key; the right
// one to the step's own checks too. With a table of faults the case's kind must be one of it. The files are those
// loadCase returns.
func testCase(ctx context.Context, dir string, s *Step, faults *FaultTable) (files []string, err error) {
	c, files, err := loadCase(dir, s)
	if err != nil {
		return nil, err
	}
	if faults != nil && (c.HasKey() || c.Kind != "") {
		if _, err := faults.OfKey(c.Kind, s.Name); err != nil {
			return files, fmt.Errorf("case.yaml: %w", err)
		}
	}
	return files, s.testAnswers(ctx, dir, c)
}

func (s *Step) testAnswers(ctx context.Context, dir string, c *Case) error {
	for _, file := range []string{rightAnswer, wrongAnswer} {
		text, err := os.ReadFile(filepath.Join(dir, file))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = unquoted(c.Data, s.wantShape.hold(text, "$"), "the answer did not have the agreed shape")
		}
		answer := string(text)
		if err == nil && file == rightAnswer {
			answer, err = s.holdRight(ctx, c, answer)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		failed := c.Failed(answer)
		switch {
		case file == rightAnswer && len(failed) > 0:
			return fmt.Errorf("%s: it fails the case's key: %s", file, strings.Join(failed, "; "))
		case file == wrongAnswer && !c.HasKey():
			return fmt.Errorf("%s: the case has no key that it could fail", file)
		case file == wrongAnswer && len(failed) == 0:
			return fmt.Errorf("%s: it passes the case's key", file)
		}
	}
	return nil
}

// holdRight refuses an answer that any check of the step finds a fault in, one that is only recorded included.
func (s *Step) holdRight(ctx context.Context, c *Case, answer string) (string, error) {
	judged, err := s.Judge(ctx, c.Input, answer)
	if err != nil {
		return "", unquoted(c.Data, err, ErrRule.Error())
	}
	failed := judged.Counted
	for _, fault := range judged.Recorded {
		failed = append(failed, fault.Check)
	}
	if len(failed) > 0 {
		return "", fmt.Errorf("it fails the step's own checks: %s", strings.Join(failed, "; "))
	}
	return judged.Text, nil
}

// wholeRun is a file of wholeRuns.
type wholeRun struct {
	What        string       `json:"what"`
	Of          string       `json:"of"`           // the path of a workflow, as pipeline.yaml names it, or the name of a chain
	CarriedFrom string       `json:"carried_from"` // the run it goes on from
	Given       records      `json:"given"`
	Answers     []storedCall `json:"answers"`
	HandedBack  records      `json:"handed_back"`
	SecondRun   records      `json:"second_run"` // by path
}

// storedCall is a call as a whole run lists it.
type storedCall struct {
	Prompt string          `json:"prompt"`
	Form   string          `json:"form"`
	Item   json.RawMessage `json:"item"`
	Answer json.RawMessage `json:"answer"`
}

// testRuns tests the whole runs in the folder dir. Each workflow and each chain must have one. isPart is of one workflow of
// a project: the runs of the others are passed over.
func (t *tally) testRuns(ctx context.Context, dir string, isPart bool) {
	files, _ := fs.Glob(os.DirFS(dir), "*.json")
	hasRun := make(map[string]bool)
	for _, file := range files {
		path := filepath.Join(dir, file)
		var run wholeRun
		err := readJSON(path, &run)
		c, isNamed := t.chains[run.Of]
		switch {
		case err != nil:
			t.add(kindRuns, path, err)
		case !isNamed && !isPart:
			t.add(kindRuns, path, fmt.Errorf("of: there is no workflow and no chain %q", run.Of))
		case c != nil:
			hasRun[run.Of] = true
			t.testRun(ctx, path, c, &run)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.chains)) {
		if t.chains[name] != nil && !hasRun[name] {
			t.add(kindRuns, dir, fmt.Errorf("%s has no whole run", name))
		}
	}
}

func (t *tally) testRun(ctx context.Context, path string, c *Chain, run *wholeRun) {
	var before wholeRun
	if run.CarriedFrom != "" {
		file, err := paths.Named(path, run.CarriedFrom+".json")
		if err == nil {
			err = readJSON(file, &before)
		}
		if err != nil {
			t.add(kindRuns, path, fmt.Errorf("carried_from: %w", err))
			return
		}
	}
	given := c.taken(before.HandedBack)
	maps.Copy(given, run.Given)
	t.add(kindRuns, path, c.testRun(ctx, given, run.Answers, run.HandedBack))
	if run.SecondRun != nil {
		maps.Copy(given, c.taken(run.HandedBack))
		t.add(kindSecond, path, c.testSecondRun(ctx, given, run.HandedBack, run.SecondRun))
	}
}

// taken returns those of the records that the chain takes.
func (c *Chain) taken(back records) records {
	taken := make(records)
	for name := range c.takes {
		if value, ok := back[name]; ok {
			taken[name] = value
		}
	}
	return taken
}

func (c *Chain) testRun(ctx context.Context, given records, answers []storedCall, want records) error {
	made, _, err := c.Run(ctx, encode(given), func(ctx context.Context, calls []Call) ([]Answered, error) {
		answered := make([]Answered, len(calls))
		for i := range calls {
			if len(answers) == 0 {
				return nil, fmt.Errorf("a call the run does not list: %s", calls[i].describe())
			}
			var err error
			if answered[i], err = answers[0].answer(ctx, &calls[i]); err != nil {
				return nil, err
			}
			answers = answers[1:]
		}
		return answered, nil
	})
	if err != nil {
		return err
	}
	if len(answers) > 0 {
		return fmt.Errorf("a call the run lists was not made: %s, form %s", answers[0].Prompt, answers[0].Form)
	}
	return difference(made, encode(want), "handed_back")
}

func (c *Call) describe() string {
	text := c.Prompt + ", form " + c.Step.Form
	if c.Item != nil {
		text += ", item " + show(c.Item)
	}
	return text
}

// answer judges a stored answer as a live one is judged; one that would be sent back fails the run.
func (s *storedCall) answer(ctx context.Context, c *Call) (Answered, error) {
	if s.Prompt != c.Prompt || s.Form != c.Step.Form || (s.Item == nil) != (c.Item == nil) || (s.Item != nil && difference(c.Item, s.Item, "item") != nil) {
		return Answered{}, fmt.Errorf("a call the run does not list next: %s", c.describe())
	}
	judged, err := c.Step.Judge(ctx, c.Input, string(s.Answer))
	if err == nil && len(judged.Faults) > 0 {
		err = errors.New(judged.Faults[0])
	}
	if err != nil {
		return Answered{}, fmt.Errorf("the stored answer of %s: %w", c.describe(), err)
	}
	return Answered{Text: judged.Text}, nil
}

// testSecondRun runs once more on what was handed back: no call may be made, and the same must come back.
func (c *Chain) testSecondRun(ctx context.Context, given, back, settings records) error {
	for _, path := range slices.Sorted(maps.Keys(settings)) {
		if err := put(given, path, settings[path]); err != nil {
			return fmt.Errorf("second_run: %w", err)
		}
	}
	want := maps.Clone(back)
	for _, w := range c.workflows {
		for i := range w.set.Steps {
			s := &w.set.Steps[i]
			if s.layout == nil || want[s.Writes[0]] == nil {
				continue
			}
			if err := s.layout.putNoChanges(want, s.Writes[0]); err != nil {
				return fmt.Errorf("handed_back: %w", err)
			}
		}
	}
	return c.testRun(ctx, given, nil, want)
}

// putNoChanges makes of what the layout wrote what it writes when nothing has changed.
func (l *layout) putNoChanges(given records, name string) error {
	noTexts := make(map[string]string)
	for text := range l.Texts {
		noTexts[text] = ""
	}
	return errors.Join(put(given, name+".update_texts", encode(noTexts)), put(given, name+".new", json.RawMessage("[]")),
		put(given, name+".changed", json.RawMessage("[]")), put(given, name+".gone", json.RawMessage("[]")))
}

// put sets the value at a path: fields, and [] for every item of a list.
func put(given records, path string, value json.RawMessage) error {
	hops, err := parsePath(path)
	if err != nil {
		return err
	}
	changed, err := replace(encode(given), hops, value)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return json.Unmarshal(changed, &given)
}

func replace(at json.RawMessage, hops []hop, value json.RawMessage) (json.RawMessage, error) {
	if len(hops) == 0 {
		return value, nil
	}
	var err error
	name := hops[0].field
	if name == "" {
		var items []json.RawMessage
		if hops[0].filter != "" || json.Unmarshal(at, &items) != nil {
			return nil, errors.New("[] stands for every item of a list, without a filter")
		}
		for i := range items {
			if items[i], err = replace(items[i], hops[1:], value); err != nil {
				return nil, err
			}
		}
		return encode(items), nil
	}
	var fields records
	if json.Unmarshal(at, &fields) != nil || fields[name] == nil {
		return nil, fmt.Errorf("there is no such field: %s", name)
	}
	fields[name], err = replace(fields[name], hops[1:], value)
	return encode(fields), err
}

// difference names the first place where what was made is not what was wanted.
func difference(made, want json.RawMessage, name string) error {
	a, errA := decode(made)
	b, errB := decode(want)
	if err := errors.Join(errA, errB); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if path, x, y := firstDifference(a, b, name); path != "" {
		return fmt.Errorf("%s is %s, not %s", path, show(x), show(y))
	}
	return nil
}

func firstDifference(a, b any, path string) (at string, x, y any) {
	fieldsA, isObjectA := a.(map[string]any)
	fieldsB, isObjectB := b.(map[string]any)
	itemsA, isListA := a.([]any)
	itemsB, isListB := b.([]any)
	switch {
	case isObjectA && isObjectB:
		both := maps.Clone(fieldsA)
		maps.Copy(both, fieldsB)
		for _, key := range slices.Sorted(maps.Keys(both)) {
			x, inA := fieldsA[key]
			y, inB := fieldsB[key]
			switch {
			case !inA:
				return path + "." + key, "not there", y
			case !inB:
				return path + "." + key, x, "not there"
			}
			if at, x, y = firstDifference(x, y, path+"."+key); at != "" {
				return at, x, y
			}
		}
	case isListA && isListB:
		for i := range max(len(itemsA), len(itemsB)) {
			if i >= len(itemsA) || i >= len(itemsB) {
				return path, fmt.Sprintf("%d items", len(itemsA)), fmt.Sprintf("%d items", len(itemsB))
			}
			if at, x, y = firstDifference(itemsA[i], itemsB[i], fmt.Sprintf("%s[%d]", path, i)); at != "" {
				return at, x, y
			}
		}
	case !same(a, b):
		return path, a, b
	}
	return "", nil, nil
}

func readJSON(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := jsonl.DecodeStrict(raw, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
