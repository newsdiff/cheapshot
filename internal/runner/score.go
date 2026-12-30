package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// CallsFile is a file with the lines of calls. Run names the whole run that those without a case are of: the lines do
// not say it.
type CallsFile struct{ Path, Run string }

// Scores is what the lines of calls say of the line-ups, in two tables that are never added up: test cases, where every
// line-up is given the same inputs, and whole runs, where each works on its own.
type Scores struct {
	IsReal bool

	// Unread says why a referee that was asked left answers unread, nil when none did.
	Unread error

	table       *step.FaultTable
	lineup      *config.Lineup
	cases, runs *board
	isRead      bool // by referees
	notices     []string
}

// SetLineup supplies profile token rates for API-equivalent cost estimation on the score page.
func (s *Scores) SetLineup(lineup *config.Lineup) { s.lineup = lineup }

// board is one of the two tables.
type board struct {
	isRuns   bool
	lineups  []string
	rows     []*scoreRow
	runNames []string
	leftOut  []leftOut       // whole runs
	barred   map[string]bool // line-ups that did not finish a run
	notOurs  []*scoreFault
	calls    []*scoredCall
}

// scoreRow is one prompt, or one form of it, "" for all.
type scoreRow struct {
	prompt   string
	form     string
	wordings []*wording
	columns  []*column
	units    []unit
	leftOut  []leftOut
	own      []*scoreFault // of the prompt itself
}

// unit is what an answer is owed to: a test case, or a whole run, which has no form.
type unit struct{ form, name string }

func (u unit) String() string {
	if u.form == "" {
		return u.name
	}
	return u.name + " (" + u.form + ")"
}

type leftOut struct{ what, why string }

// column is a line-up on one wording of a prompt.
type column struct {
	lineup  string
	wording *wording
	asked   map[string]*scoredCall // the first of each form, for who answers it here
	answers map[unit][]*answers    // in the order of the lines
	faults  []*scoreFault

	owed, weighted, gravest int
	counts                  map[string]int // by class

	cost        float64
	costAnswers int
	usage       step.Usage
	usageCalls  int

	unread map[*scoredCall]bool // answers that count here and that a referee has yet to read
}

func (col *column) hasCost() bool  { return col.owed > 0 && col.costAnswers == col.owed }
func (col *column) hasUsage() bool { return col.owed > 0 && col.usageCalls > 0 }

// answers is the calls that owe one answer: a draw of a case; in a whole run every draw on one input, because a next one
// is asked for only when the one before was refused.
type answers struct {
	owed  string
	calls []*scoredCall
}

// wording is one text of a prompt: a draft has the number of the version it changes, and texts of its own.
type wording struct {
	number int
	texts  map[string]string // the fingerprint of each form that was asked
}

type scoredCall struct {
	stepCall
	file    CallsFile
	at      string // the file and the line
	wording *wording
	reading *reading // nil when no referee is to read the answer
}

func (c *scoredCall) unit() unit {
	if c.Case == "" {
		return unit{name: c.file.Run}
	}
	return unit{c.Form, c.Case}
}

func (c *scoredCall) owed() string {
	if c.Case == "" {
		return c.Form + " " + step.Fingerprint(string(c.Input))
	}
	return fmt.Sprint(c.Draw)
}

func (c *scoredCall) who() string {
	return fmt.Sprintf("%s (%s) %s", c.Profile, c.Model, c.Settings)
}

// scoreFault is a line of the file of faults. rule, about and finding are of what a referee finds.
type scoreFault struct {
	ChargedTo string   `json:"charged_to"`
	Profile   string   `json:"profile"`
	Lineup    string   `json:"lineup"`
	Version   int      `json:"version"`
	Prompt    string   `json:"prompt"`
	Run       string   `json:"run,omitempty"`
	Case      string   `json:"case,omitempty"`
	Step      string   `json:"step"` // the prompt whose call shows it, with its form, draw and item
	Form      string   `json:"form"`
	Draw      int      `json:"draw"`
	Item      string   `json:"item"`
	Kind      string   `json:"kind"`
	Class     string   `json:"class"`
	Source    string   `json:"source"`
	Rule      string   `json:"rule"`
	About     []string `json:"about"`
	Evidence  string   `json:"evidence"`
	State     string   `json:"state"`
	Finding   string   `json:"finding,omitempty"` // of one that a single referee names, for the file of rulings

	kind *step.FaultKind
	unit unit
	call *scoredCall
	item string // the same for two faults of one item of one answer
}

const (
	stateCounts  = "counts"
	stateCovered = "covered" // the item counts already, for a fault at least as grave
	stateOwn     = "prompt's own"
	stateNotOurs = "not ours"

	stateUndecided = "undecided"
	stateRuledOut  = "ruled out" // by a person
	stateMoved     = "moved"     // the review that found it is charged in its place
)

// LoadTable reads the table of faults of the project in the folder root, which must have one.
func LoadTable(root string) (*step.FaultTable, error) {
	table, err := step.LoadFaults(root)
	if err == nil && table == nil {
		err = errors.New("the project has none")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", step.FaultsFile, err)
	}
	return table, nil
}

// ReadCalls reads the lines of the files, which Score then counts.
func ReadCalls(table *step.FaultTable, files []CallsFile) (*Scores, error) {
	s := &Scores{table: table, cases: &board{}, runs: &board{isRuns: true, barred: make(map[string]bool)}}
	for _, file := range files {
		calls, err := readCalls(file, table.PromptNames())
		if err != nil {
			return nil, err
		}
		for _, c := range calls {
			s.IsReal = s.IsReal || c.Data != step.DataInvented
			b := s.cases
			if c.Case == "" {
				b = s.runs
			}
			b.calls = append(b.calls, c)
		}
	}
	return s, nil
}

// Score counts the faults that the lines show. Without referees it calls no model, and with them only when isAsking.
// rulings is the file with a person's word on what only one of them finds.
func (s *Scores) Score(ctx context.Context, referees *Referees, rulings string, isAsking bool) error {
	for _, b := range []*board{s.cases, s.runs} {
		if err := b.count(s.table); err != nil {
			return err
		}
	}
	if s.isRead = referees != nil; s.isRead {
		if err := s.referee(ctx, referees, rulings, isAsking); err != nil {
			return err
		}
	}
	for _, b := range []*board{s.cases, s.runs} {
		b.weigh(s.table.Weights, s.lineup)
	}
	return nil
}

func readCalls(file CallsFile, prompts []string) (calls []*scoredCall, err error) {
	f, err := os.Open(file.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scanner := jsonl.NewScanner(f)
	for n := 1; scanner.Scan(); n++ {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		c := &scoredCall{file: file, at: fmt.Sprintf("%s, line %d", file.Path, n)}
		err := jsonl.DecodeStrict(scanner.Bytes(), &c.stepCall)
		switch {
		case err != nil:
			err = fmt.Errorf("it is no line of a call: %w", err)
		case c.Form == "" || c.Prompt == "" || c.Draw < 1 || len(c.Input) == 0:
			err = errors.New("it is no line of a call: form, prompt, draw and input must be there")
		case !slices.Contains(prompts, c.Step):
			err = fmt.Errorf("%q is no prompt of the project (its prompts: %s)", c.Step, strings.Join(prompts, ", "))
		case len(c.Lineup) == 0:
			err = fmt.Errorf("no line-up gives %s the profile %s, and a score is of a line-up: name the profile in one, and run rank again, which asks for no answer it has", c.Step, c.Profile)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.at, err)
		}
		calls = append(calls, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", file.Path, err)
	}
	return calls, nil
}

func (b *board) count(table *step.FaultTable) error {
	for _, prompt := range table.PromptNames() {
		for _, form := range b.formsApart(prompt) {
			b.rows = append(b.rows, &scoreRow{prompt: prompt, form: form})
		}
	}
	if err := b.findWordings(); err != nil {
		return err
	}
	for _, c := range b.calls {
		if err := b.enter(c); err != nil {
			return err
		}
	}
	b.rows = slices.DeleteFunc(b.rows, func(r *scoreRow) bool { return len(r.columns) == 0 })
	if b.isRuns {
		b.leaveOutRuns()
	}
	for _, r := range b.rows {
		r.order()
		r.leaveOut(b)
	}
	for _, r := range b.rows {
		if err := r.find(table); err != nil {
			return err
		}
	}
	if b.isRuns {
		return b.findReviewed(table)
	}
	return nil
}

func (b *board) weigh(weights map[string]int, lineup *config.Lineup) {
	for _, r := range b.rows {
		if !b.isRuns {
			r.takeOut()
		}
		r.settle(lineup)
		for _, col := range r.columns {
			col.weigh(weights)
		}
	}
}

// formsApart returns the forms that have a row each: those of a prompt of which a line-up answered one version by two
// models. Any other prompt has the one row "", and so has every prompt in whole runs, because a review names the prompt it
// is of and not the form.
func (b *board) formsApart(prompt string) []string {
	type contestant struct {
		lineup  string
		version int
	}
	answeredBy := make(map[contestant]string)
	var forms []string
	isApart := false
	for _, c := range b.calls {
		if c.Step != prompt {
			continue
		}
		if !slices.Contains(forms, c.Form) {
			forms = append(forms, c.Form)
		}
		for _, lineup := range c.Lineup {
			at := contestant{lineup, c.Version}
			if answeredBy[at] == "" {
				answeredBy[at] = c.who()
			}
			isApart = isApart || answeredBy[at] != c.who()
		}
	}
	if b.isRuns || !isApart || len(forms) < 2 {
		return []string{""}
	}
	slices.Sort(forms)
	return forms
}

// row returns the row that holds the form of the prompt, for the form "" the one that holds all.
func (b *board) row(prompt, form string) *scoreRow {
	i := slices.IndexFunc(b.rows, func(r *scoreRow) bool { return r.prompt == prompt && (r.form == "" || r.form == form) })
	if i < 0 {
		return nil
	}
	return b.rows[i]
}

// findWordings tells the texts of a prompt apart. One run asks one text of each form, so the forms of a file belong
// together, and with those of another file that has no other text for any of them.
func (b *board) findWordings() error {
	type version struct {
		file   CallsFile
		row    *scoreRow
		number int
	}
	asked := make(map[version]*wording)
	var order []version
	for _, c := range b.calls {
		at := version{c.file, b.row(c.Step, c.Form), c.Version}
		if asked[at] == nil {
			asked[at] = &wording{c.Version, make(map[string]string)}
			order = append(order, at)
		}
		texts := asked[at].texts
		if texts[c.Form] != "" && texts[c.Form] != c.Prompt {
			return fmt.Errorf("%s: the file holds two texts of %s, form %s, under version %d: put the lines of each into a file of its own", c.at, c.Step, c.Form, c.Version)
		}
		texts[c.Form] = c.Prompt
	}
	for _, at := range order {
		r, one := at.row, asked[at]
		if i := slices.IndexFunc(r.wordings, one.isPartOf); i >= 0 {
			for form, text := range one.texts {
				r.wordings[i].texts[form] = text
			}
			asked[at] = r.wordings[i]
			continue
		}
		r.wordings = append(r.wordings, one)
	}
	for _, c := range b.calls {
		c.wording = asked[version{c.file, b.row(c.Step, c.Form), c.Version}]
	}
	return nil
}

func (w *wording) isPartOf(other *wording) bool {
	if w.number != other.number {
		return false
	}
	for form, text := range w.texts {
		if there, ok := other.texts[form]; ok && there != text {
			return false
		}
	}
	return true
}

// enter puts a call into the column of each of its line-ups. Of two lines of one draw the last counts: a later run asks
// again for what a failed one lacks.
func (b *board) enter(c *scoredCall) error {
	r, u, owed := b.row(c.Step, c.Form), c.unit(), c.owed()
	if b.isRuns && !slices.Contains(b.runNames, u.name) {
		b.runNames = append(b.runNames, u.name)
	}
	if !slices.Contains(r.units, u) {
		r.units = append(r.units, u)
	}
	for _, lineup := range c.Lineup {
		if !slices.Contains(b.lineups, lineup) {
			b.lineups = append(b.lineups, lineup)
		}
		col := r.column(lineup, c)
		if col.asked[c.Form] == nil {
			col.asked[c.Form] = c
		}
		if first := col.asked[c.Form]; first.who() != c.who() {
			return fmt.Errorf("%s: line-up %s answers %s, form %s, by %s here and by %s in %s: a score is of one of them", c.at, lineup, c.Step, c.Form, c.who(), first.who(), first.at)
		}
		i := slices.IndexFunc(col.answers[u], func(a *answers) bool { return a.owed == owed })
		if i < 0 {
			i = len(col.answers[u])
			col.answers[u] = append(col.answers[u], &answers{owed: owed})
		}
		a := col.answers[u][i]
		a.calls = append(slices.DeleteFunc(a.calls, func(other *scoredCall) bool { return other.Draw == c.Draw }), c)
	}
	return nil
}

func (r *scoreRow) column(lineup string, c *scoredCall) *column {
	for _, col := range r.columns {
		if col.lineup == lineup && col.wording == c.wording {
			return col
		}
	}
	col := &column{lineup: lineup, wording: c.wording, asked: make(map[string]*scoredCall), answers: make(map[unit][]*answers), counts: make(map[string]int), unread: make(map[*scoredCall]bool)}
	r.columns = append(r.columns, col)
	return col
}

func (r *scoreRow) order() {
	slices.SortStableFunc(r.wordings, func(a, b *wording) int { return a.number - b.number })
	slices.SortStableFunc(r.columns, func(a, b *column) int {
		return slices.Index(r.wordings, a.wording) - slices.Index(r.wordings, b.wording)
	})
}

// leaveOutRuns leaves out for all what one line-up lacks or did not finish.
func (b *board) leaveOutRuns() {
	for _, run := range b.runNames {
		for _, lineup := range b.lineups {
			isThere, isFinished := false, true
			for _, r := range b.rows {
				for _, col := range r.columns {
					for _, a := range col.answers[unit{name: run}] {
						if col.lineup == lineup {
							isThere, isFinished = true, isFinished && a.last().Error == ""
						}
					}
				}
			}
			if isThere && isFinished {
				continue
			}
			why := lineup + " did not finish it"
			if !isThere {
				why = lineup + " has no such run"
			}
			b.barred[lineup] = true
			b.leftOut = append(b.leftOut, leftOut{run, why})
		}
	}
}

func (a *answers) last() *scoredCall {
	return slices.MaxFunc(a.calls, func(x, y *scoredCall) int { return x.Draw - y.Draw })
}

// leaveOut keeps the units on which every column can be compared.
func (r *scoreRow) leaveOut(b *board) {
	r.units = slices.DeleteFunc(r.units, func(u unit) bool {
		if b.isRuns && slices.ContainsFunc(b.leftOut, func(l leftOut) bool { return l.what == u.name }) {
			return true
		}
		why := r.whyRunOut(u)
		if !b.isRuns {
			why = r.whyCaseOut(u)
		}
		if why != "" {
			r.leftOut = append(r.leftOut, leftOut{u.String(), why})
		}
		return why != ""
	})
}

// whyRunOut is for a prompt with two wordings alone. That a line-up never asked the prompt in a run is no lack: the run
// had nothing to ask it.
func (r *scoreRow) whyRunOut(u unit) string {
	for _, lacking := range r.columns {
		for _, col := range r.columns {
			if col.lineup == lacking.lineup && len(col.answers[u]) > 0 && len(lacking.answers[u]) == 0 {
				return r.label(lacking) + " was not run on it"
			}
		}
	}
	return ""
}

func (r *scoreRow) whyCaseOut(u unit) string {
	var draws []string
	input := ""
	for _, col := range r.columns {
		for _, a := range col.answers[u] {
			if !slices.Contains(draws, a.owed) {
				draws = append(draws, a.owed)
			}
			given := string(a.last().Input)
			if input != "" && input != given {
				return "it was not given with the same input each time"
			}
			input = given
		}
	}
	for _, col := range r.columns {
		if n := len(draws) - len(col.answers[u]); n > 0 {
			return fmt.Sprintf("%s was not asked it in %s of %d", r.label(col), plural(n, "draw"), len(draws))
		}
		for _, a := range col.answers[u] {
			if c := a.last(); c.Error != "" && (c.Missing == "" || c.Missing == step.MissingUnserved) {
				return fmt.Sprintf("%s has no answer in draw %d, and not by a fault of the model", r.label(col), c.Draw)
			}
		}
	}
	return ""
}

// find looks for what the runner and the keys find: a fault of the prompt that was called.
func (r *scoreRow) find(table *step.FaultTable) error {
	for _, col := range r.columns {
		for _, u := range r.units {
			for _, a := range col.answers[u] {
				for _, c := range a.calls {
					faults, err := c.faults(table)
					if err != nil {
						return fmt.Errorf("%s: %w", c.at, err)
					}
					for _, f := range faults {
						f.item = a.owed + " " + f.Item
						col.charge(f)
					}
				}
			}
		}
	}
	return nil
}

func (c *scoredCall) faults(table *step.FaultTable) (faults []*scoreFault, err error) {
	line, err := json.Marshal(c.stepCall)
	if err != nil {
		return nil, err
	}
	for _, kind := range table.Kinds {
		if !kind.Charges(c.Step) {
			continue
		}
		shown, err := kind.OnCall(line)
		if err != nil {
			return nil, err
		}
		for _, one := range shown {
			faults = append(faults, c.fault(kind, step.FoundByRunner, one))
		}
	}
	// Without an answer no row holds, and none was shown to be wrong: that it is missing is the fault.
	if len(c.FailedRows) == 0 || c.Answer == nil {
		return faults, nil
	}
	kind, err := table.OfKey(c.Kind, c.Step)
	if err != nil {
		return nil, fmt.Errorf("case %s failed its key: %w; with the kind in case.yaml rank writes the line again without a call", c.Case, err)
	}
	return append(faults, c.fault(kind, step.FoundByKey, step.ShownFault{Evidence: strings.Join(c.FailedRows, "; ")})), nil
}

func (c *scoredCall) fault(kind *step.FaultKind, source string, shown step.ShownFault) *scoreFault {
	f := &scoreFault{
		ChargedTo: c.Step, Case: c.Case, Step: c.Step, Form: c.Form, Draw: c.Draw, Item: shown.Item,
		Kind: kind.Name, Class: kind.Class, Source: source, About: []string{}, Evidence: shown.Evidence, State: stateCounts,
		kind: kind, unit: c.unit(), call: c,
	}
	if c.Case == "" {
		f.Run = c.file.Run
	}
	return f
}

// charge fills in who answers in the column: a line can stand in two.
func (col *column) charge(f *scoreFault) {
	f.Lineup, f.Profile, f.Version, f.Prompt = col.lineup, col.profileOf(f), col.wording.number, col.wording.texts[f.Form]
	col.faults = append(col.faults, f)
}

// profileOf returns "" for the fault that a review finds where two profiles answered the prompt in the run: which form it
// read stands nowhere.
func (col *column) profileOf(f *scoreFault) string {
	if f.ChargedTo == f.Step {
		return f.call.Profile
	}
	profile := ""
	for _, a := range col.answers[f.unit] {
		one := a.last().Profile
		if profile != "" && profile != one {
			return ""
		}
		profile = one
	}
	return profile
}

// findReviewed looks for what a reviewing prompt found in the answers of another. Its own row is of no matter here.
func (b *board) findReviewed(table *step.FaultTable) error {
	for _, r := range b.rows {
		for _, col := range r.columns {
			for _, run := range b.runNames {
				if slices.ContainsFunc(b.leftOut, func(l leftOut) bool { return l.what == run }) {
					continue
				}
				for _, a := range col.answers[unit{name: run}] {
					if err := b.readReview(table, col.lineup, a); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (b *board) readReview(table *step.FaultTable, lineup string, a *answers) error {
	c := a.last()
	for _, kind := range table.Kinds {
		shown, err := kind.InAnswer(c.Step, c.Answer)
		if err != nil {
			return fmt.Errorf("%s: %w", c.at, err)
		}
		if len(shown) == 0 || (kind.Reviewed() == "" && !kind.IsListed) {
			continue
		}
		at, err := b.reviewed(kind.Reviewed(), lineup, c)
		if err != nil {
			return err
		}
		for _, one := range shown {
			f := c.fault(kind, step.FoundByReview, one)
			f.ChargedTo, f.item = kind.Reviewed(), c.Step+" "+a.owed+" "+f.Item
			switch {
			case at == nil:
				f.Lineup, f.State = lineup, stateNotOurs
				b.notOurs = append(b.notOurs, f)
			case slices.Contains(b.row(f.ChargedTo, "").units, f.unit):
				at.charge(f)
			}
		}
	}
	return nil
}

// reviewed returns the column whose answers a review was of, nil when the run holds none: what was made before it is not
// among the answers owed.
func (b *board) reviewed(prompt, lineup string, review *scoredCall) (*column, error) {
	r := b.row(prompt, "")
	if r == nil {
		return nil, nil
	}
	var inFile, inRun []*column
	for _, col := range r.columns {
		of := col.answers[review.unit()]
		if col.lineup != lineup || len(of) == 0 {
			continue
		}
		inRun = append(inRun, col)
		if slices.ContainsFunc(of, func(a *answers) bool { return a.last().file == review.file }) {
			inFile = append(inFile, col)
		}
	}
	switch {
	case len(inFile) == 1:
		return inFile[0], nil
	case len(inRun) > 1:
		return nil, fmt.Errorf("%s: run %s of %s holds two versions of %s, and nothing says which of them the review is of: give each run a name of its own", review.at, review.file.Run, lineup, prompt)
	case len(inRun) == 1:
		return inRun[0], nil
	}
	return nil, nil
}

// takeOut finds the faults that are the prompt's own: every column shows them on the same input in most draws. It takes
// two models to say so, because one that repeats itself says as much of itself.
func (r *scoreRow) takeOut() {
	models := make(map[string]bool)
	for _, col := range r.columns {
		for _, c := range col.asked {
			models[c.Model] = true
		}
	}
	if len(models) < 2 {
		return
	}
	for _, u := range r.units {
		isOwn := make(map[*step.FaultKind]bool)
		for _, f := range r.columns[0].faults {
			isOwn[f.kind] = !slices.ContainsFunc(r.columns, func(col *column) bool { return !col.isUsual(u, f.kind) })
		}
		for _, col := range r.columns {
			for _, f := range col.faults {
				if f.unit == u && isOwn[f.kind] && f.isFound() {
					f.State = stateOwn
					r.own = append(r.own, f)
				}
			}
		}
	}
}

func (col *column) isUsual(u unit, kind *step.FaultKind) bool {
	draws := make(map[int]bool)
	for _, f := range col.faults {
		if f.unit == u && f.kind == kind && f.isFound() {
			draws[f.Draw] = true
		}
	}
	return isMost(len(draws), len(col.answers[u]))
}

// isFound is false for what no two agree on and no person has ruled a fault.
func (f *scoreFault) isFound() bool { return f.State != stateUndecided && f.State != stateRuledOut }

// weigh counts one item of one answer once, at its gravest fault.
func (col *column) weigh(weights map[string]int) {
	type place struct {
		unit unit
		item string
	}
	gravest := make(map[place]*scoreFault)
	for _, f := range col.faults {
		if f.State != stateCounts {
			continue
		}
		at := place{f.unit, f.item}
		before := gravest[at]
		if before != nil && before.kind.Rank() <= f.kind.Rank() {
			f.State = stateCovered
			continue
		}
		if before != nil {
			before.State = stateCovered
		}
		gravest[at] = f
	}
	for _, f := range col.faults {
		if f.State == stateCounts {
			col.counts[f.Class]++
			col.weighted += weights[f.Class]
			col.gravest = max(col.gravest, weights[f.Class])
		}
	}
}

// settle counts the answers owed and their API-equivalent cost and tokens: only what is compared counts.
func (r *scoreRow) settle(lineup *config.Lineup) {
	for _, col := range r.columns {
		for _, u := range r.units {
			col.owed += len(col.answers[u])
			for _, a := range col.answers[u] {
				answerCost, hasAnswerCost := 0.0, true
				for _, c := range a.calls {
					if c.Usage != nil {
						col.usage = *col.usage.Add(c.Usage)
						col.usageCalls++
					}
					if one, ok := c.estimateCostUSD(lineup); ok {
						answerCost += one
					} else {
						hasAnswerCost = false
					}
				}
				if hasAnswerCost && len(a.calls) > 0 {
					col.cost += answerCost
					col.costAnswers++
				}
			}
		}
	}
}

// estimateCostUSD goes by the rates only where the maker reports no cost: they know one price of a cache write, and a
// maker can have several.
func (c *scoredCall) estimateCostUSD(lineup *config.Lineup) (float64, bool) {
	if c.CostUSD != nil {
		return *c.CostUSD, true
	}
	rates, u := lineup.ProfileRates(c.Profile), c.Usage
	if rates == nil || u == nil {
		return 0, false
	}
	return rates.EstimateUSD(u.InputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.OutputTokens, u.ThinkingTokens), true
}

// score is 100 less the weighted faults for every 100 answers.
func (col *column) score(weighted int) float64 {
	return 100 - 100*(float64(weighted)/float64(col.owed))
}

// winner says which column did better. It must still lead when each other one is forgiven its gravest fault.
func (r *scoreRow) winner(barred map[string]bool) (best *column, said string) {
	unread := make(map[*scoredCall]bool)
	for _, col := range r.columns {
		maps.Copy(unread, col.unread)
	}
	if len(unread) > 0 {
		return nil, fmt.Sprintf("not judged yet: %d", len(unread))
	}
	var ranked []*column
	for _, col := range r.columns {
		if col.owed > 0 {
			ranked = append(ranked, col)
		}
	}
	if len(ranked) < 2 {
		return nil, "–"
	}
	slices.SortStableFunc(ranked, func(a, b *column) int {
		switch x, y := a.score(a.weighted), b.score(b.weighted); {
		case x > y:
			return -1
		case x < y:
			return 1
		}
		return 0
	})
	first, second := ranked[0], ranked[1]
	ahead := first.score(first.weighted) - second.score(second.weighted)
	isClear := !slices.ContainsFunc(ranked[1:], func(col *column) bool {
		return first.score(first.weighted) <= col.score(col.weighted-col.gravest)
	})
	switch {
	case ahead == 0:
		return nil, "level"
	case !isClear:
		return nil, fmt.Sprintf("level, %s ahead by %.1f", r.label(first), ahead)
	case barred[first.lineup]:
		return nil, fmt.Sprintf("none: %s is ahead by %.1f and did not finish every run", r.label(first), ahead)
	}
	return first, r.label(first)
}

func (r *scoreRow) name() string {
	if r.form == "" {
		return r.prompt
	}
	return r.prompt + ", form " + r.form
}

// label names a column by its line-up, and by the version when the prompt was asked in two.
func (r *scoreRow) label(col *column) string {
	if len(r.wordings) < 2 {
		return col.lineup
	}
	return fmt.Sprintf("%s, %s", col.lineup, r.versionOf(col.wording))
}

func (r *scoreRow) versionOf(w *wording) string {
	version := fmt.Sprintf("version %d", w.number)
	isAlone := !slices.ContainsFunc(r.wordings, func(other *wording) bool { return other != w && other.number == w.number })
	if isAlone {
		return version
	}
	var texts []string
	for _, form := range slices.Sorted(maps.Keys(w.texts)) {
		texts = append(texts, form+" "+w.texts[form][:min(8, len(w.texts[form]))])
	}
	return version + " (" + strings.Join(texts, ", ") + ")"
}

// WriteFaults writes a line for each fault, whatever its state, anew.
func (s *Scores) WriteFaults(path string) error {
	var out bytes.Buffer
	for _, b := range []*board{s.cases, s.runs} {
		var all []*scoreFault
		for _, r := range b.rows {
			for _, col := range r.columns {
				all = append(all, col.faults...)
			}
		}
		for _, f := range append(all, b.notOurs...) {
			line, err := json.Marshal(f)
			if err != nil {
				return err
			}
			out.Write(append(line, '\n'))
		}
	}
	return os.WriteFile(path, out.Bytes(), 0o600)
}
