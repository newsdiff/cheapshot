package step

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const twoReferees = `
  reader: {maker: c, model: m-reader, call: claude-command}
  critic: {maker: d, model: m-critic, call: claude-command}
referees: [reader, critic]
`

// refereed copies the project, its one test case with a kind, and gives it a table of faults and referees.
func refereed(t *testing.T) string {
	t.Helper()
	dir := changedProject(t, "tests/prompts/advise/only/a-dry-bed/case.yaml", "fault:", "kind: dry-bed-passed-over\nfault:")
	if err := os.CopyFS(dir, os.DirFS("testdata/refereed")); err != nil {
		t.Fatal(err)
	}
	changeFile(t, filepath.Join(dir, "lineup.yaml"), "model: m-big, call: claude-command}\n", "model: m-big, call: claude-command}"+twoReferees)
	if _, err := Seal(t.Context(), filepath.Join(dir, RefereeFolder)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadedReferee(t *testing.T, dir string) *Referee {
	t.Helper()
	table, err := LoadFaults(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := LoadReferee(t.Context(), dir, table, []string{"reader", "critic"})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTest_HoldsTheRefereeToItsRules(t *testing.T) {
	const own = "scoring/referee/"
	for name, tt := range map[string]struct{ file, old, changed, want string }{
		"as it should be":            {"lineup.yaml", "referees:", "referees:", "test cases: 1 of 1\nline-up file: 1 of 1\ntable of faults: 1 of 1\nreferee: 1 of 1\n"},
		"nobody is asked":            {"lineup.yaml", "referees: [reader, critic]\n", "", "FAILS referee: scoring/referee: scoring/referee is asked of nobody"},
		"it may be given anything":   {own + "step.yaml", "reads_raw_articles: true", "reads_raw_articles: false", "reads_raw_articles must be true"},
		"an input that is too tight": {own + "input.json", `"what": {"type": "string"}`, `"what": {"type": "string", "enum": ["x"]}`, "the description of its input is not of what it is given: input.kinds[].what may hold a word"},
		"an answer that is not read": {own + "output.json", `"reason": {"type": "string"}`, `"reason": {"type": "integer"}`, "the description of its answer is not of what is read: answer.faults[].reason is of type integer, not string"},
		"a check it cannot run":      {own + "step.yaml", "stands_in: input.input", "stands_in: input.article", "input.article is in the input of no form"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := refereed(t)
			changeFile(t, filepath.Join(dir, tt.file), tt.old, tt.changed)
			out, err := testProject(t, dir, "")
			if isGood := strings.HasPrefix(tt.want, "test cases"); isGood != (err == nil) || !strings.Contains(out, tt.want) {
				t.Errorf("want %q, got %v\n%s", tt.want, err, out)
			}
		})
	}

	dir := refereed(t)
	folder := filepath.Join(dir, "scoring", "referee")
	if err := os.Remove(filepath.Join(folder, "sealed.yaml")); err != nil {
		t.Fatal(err)
	}
	if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, "FAILS referee: scoring/referee: it was never sealed: run cheapshot seal "+folder+"\n") ||
		!strings.Contains(out, "referee: 0 of 1\n") {
		t.Errorf("got %v\n%s", err, out)
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, "scoring/referee is missing: it is the prompt of the referees that the line-up file names, reader and critic") {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestLoadFaults_OnlyAFaultInAReviewMovesACharge(t *testing.T) {
	const reviewed = "kinds:\n  wilting: {class: light, charged_to: [advise], found_by: [review], shown_by: {step: read-bed, count: 'plants[]'}, what: It wilts.}\n"
	const wrong = "  wrong-word: {class: heavy, charged_to: [read-bed], found_by: [referee], moves_charge: true, what: The review is wrong.}\n"
	load := func(kinds string) error {
		dir := refereed(t)
		changeFile(t, filepath.Join(dir, FaultsFile), "kinds:\n", kinds)
		table, err := LoadFaults(dir)
		if err == nil {
			_, err = LoadReferee(t.Context(), dir, table, []string{"reader", "critic"})
		}
		return err
	}
	if err := load(reviewed + wrong); err != nil {
		t.Error(err)
	}
	for kinds, want := range map[string]string{
		reviewed: "kind wilting charges advise on the word of read-bed, and no kind that a referee finds in read-bed has moves_charge: true",
		reviewed + strings.Replace(wrong, "[read-bed]", "[read-bed, look]", 1): "kind wrong-word: moves_charge is of a fault that a referee finds in a review",
		reviewed + strings.Replace(wrong, "[referee]", "[key]", 1):             "kind wrong-word: moves_charge is of a fault that a referee finds in a review",
	} {
		if err := load(kinds); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestReferee_IsGivenTheAnswerInPartsAndNoWordOfWhoAnswered(t *testing.T) {
	r := loadedReferee(t, refereed(t))
	s, err := r.Form(t.Context(), "advise", "only")
	if err != nil {
		t.Fatal(err)
	}
	const answer = `{"title":"T","notes":{"open":true,"beds":[{"bed":1},{"bed":2}]},"none":[],"words":["a"]}`
	given, err := r.Given(s, json.RawMessage(`{"sheet": "<leeks>", "gone": []}`), json.RawMessage(answer))
	const want = `{"instructions":"Say what to do.","kinds":[{"name":"dry-bed-passed-over","class":"heavy","what":"A dry bed is passed over."},` +
		`{"name":"left-out","class":"medium","what":"Something the sheet says is left out."},{"name":"too-long","class":"light","what":"The advice is too long."}],` +
		`"input":{"sheet":"<leeks>","gone":[]},"items":[{"item":"notes.beds[0]","content":{"bed":1}},{"item":"notes.beds[1]","content":{"bed":2}},` +
		`{"item":"notes.open","content":true},{"item":"title","content":"T"},{"item":"words[0]","content":"a"}]}`
	if err != nil || string(given) != want {
		t.Errorf("got %v\n%s\nwant\n%s", err, given, want)
	}
	if err := r.Step.CheckInput(given); err != nil {
		t.Error(err)
	}
}

func TestReferee_WhatIsNotGivenIsSentBack(t *testing.T) {
	r := loadedReferee(t, refereed(t))
	s, err := r.Form(t.Context(), "advise", "only")
	if err != nil {
		t.Fatal(err)
	}
	given, err := r.Given(s, json.RawMessage(`{"sheet":"The leeks of Edda Varn are dry","gone":["a.7", "x"],"bed":12}`), json.RawMessage(`{"advice":"Dig."}`))
	if err != nil {
		t.Fatal(err)
	}
	const good = `{"faults":[{"item":"advice","kind":"too-long","rule":{"first_words":"say what","last_words":"do"},"about":["Edda Varn","a.7","12"],"reason":"r"}]}`
	const item, kind, rule, about = "every item is one that was given, or empty", "every kind is one that was given",
		"the rule quoted stands in the instructions", "every name in about stands in the input"
	for name, tt := range map[string]struct {
		old, changed string
		want         []string
	}{
		"as it should be":           {"r", "r", nil},
		"nothing found":             {good, `{"faults":[]}`, nil},
		"what is left out":          {`"item":"advice"`, `"item":""`, nil},
		"an item that is not there": {`"item":"advice"`, `"item":"advice[0]"`, []string{item}},
		"a kind that is not there":  {"too-long", "too-short", []string{kind}},
		"a kind of another form":    {"too-long", "not-named", []string{kind}},
		"a rule nobody wrote":       {"say what", "never say", []string{rule}},
		"an end that nobody wrote":  {`"do"`, `"dig"`, []string{rule}},
		"no rule":                   {"say what", "", []string{rule}},
		"a name that is not there":  {"Edda Varn", "Edda Var", []string{about}},
		"a name in another order":   {"Edda Varn", "Varn Edda", []string{about}},
		"no name":                   {"Edda Varn", " - ", []string{about}},
	} {
		answer := strings.Replace(good, tt.old, tt.changed, 1)
		judged, err := r.Step.Judge(t.Context(), given, answer)
		if err != nil || !slices.Equal(judged.Faults, tt.want) {
			t.Errorf("%s: want %q, got %q, %v", name, tt.want, judged.Faults, err)
		}
		// Accepted all the same, by a step.yaml that lacks the check, it is no finding.
		_, err = r.Findings(given, answer)
		isRefused := len(tt.want) > 0 && tt.want[0] != about
		if isRefused != (err != nil) {
			t.Errorf("%s: read as a finding: got %v", name, err)
		}
	}
}
