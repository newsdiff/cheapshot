package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/step"
)

// The garden's own kinds: what a key finds in the answers of advise, what the runner finds on any line, and what look, as
// a review, finds in the answers of the two others.
const scoreTable = `
weights: {heavy: 10, medium: 3, light: 1}
kinds:
  dry-bed-passed-over: {class: heavy, charged_to: [advise], found_by: [key], what: A dry bed is passed over.}
  too-long: {class: light, charged_to: [advise], found_by: [key], what: The advice is too long.}
  no-answer: {class: medium, charged_to: all, found_by: [runner], shown_by: {count: call, where: {missing: {in: [refused, late]}}}, what: No answer was kept.}
  sent-back: {class: light, charged_to: all, found_by: [runner], shown_by: {count: call, where: {sent_back: not_empty, error: empty}}, what: An answer was sent back.}
  recorded: {class: light, charged_to: all, found_by: [runner], shown_by: {count: call, where: {recorded_faults: not_empty}}, what: A check that records failed.}
  struck: {class: medium, charged_to: [advise], found_by: [review], shown_by: {step: look, count: 'remarks[of=advice]'}, what: The review strikes a piece of advice.}
  reworded: {class: light, charged_to: [advise], found_by: [review], shown_by: {step: look, count: 'remarks[]', where: {of: {equals: advice}, words: not_empty}}, what: The review rewords a piece of advice.}
  misread: {class: medium, charged_to: [read-bed], found_by: [review], shown_by: {step: look, count: 'remarks[of=notes]'}, what: The review finds a note misread.}
  planted-elsewhere: {class: none, charged_to: nobody, found_by: [review], shown_by: {step: look, count: 'remarks[of=beds]'}, listed: true, what: Another planted the bed.}
  nothing-wrong: {class: none, charged_to: nobody, found_by: [review], shown_by: {step: look, count: 'remarks[of=none]'}, what: The review notes that nothing is wrong.}
`

const reviewAnswer = `{"type":"object","required":["remarks"],"additionalProperties":false,"properties":{"remarks":{"type":"array","items":
{"type":"object","required":["of","words"],"additionalProperties":false,"properties":{"of":{"type":"string"},"words":{"type":"string"}}}}}}`

func scoredGarden(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	if err := os.CopyFS(root, os.DirFS(project)); err != nil {
		t.Fatal(err)
	}
	err := errors.Join(os.Mkdir(filepath.Join(root, "scoring"), 0o700),
		os.WriteFile(filepath.Join(root, step.FaultsFile), []byte(scoreTable), 0o600),
		os.WriteFile(filepath.Join(root, "afterwards", "3-second-look", "look", "output.json"), []byte(reviewAnswer), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// scoredLine is a clean line of advise in the first draw of a case, changed.
func scoredLine(lineup string, change func(c *stepCall)) stepCall {
	c := stepCall{
		Step: "advise", Form: "only", Case: "a-dry-bed", Kind: "dry-bed-passed-over", Asked: step.Asked{Profile: "for-" + lineup, Model: "m-" + lineup},
		Lineup: []string{lineup}, Draw: 1, Version: 1, Prompt: "11111111aa", Data: "invented",
		Input: json.RawMessage(`{"sheet":""}`), Answer: json.RawMessage(`{"advice":"Water them."}`), SentBack: [][]string{},
	}
	if change != nil {
		change(&c)
	}
	return c
}

func dry(c *stepCall)      { c.FailedRows = []string{"the leeks are watered"} }
func sentBack(c *stepCall) { c.SentBack = [][]string{{"the advice is short"}} }
func late(c *stepCall)     { c.Answer, c.Error, c.Missing = nil, "no answer within 3s", step.MissingLate }
func broken(c *stepCall)   { c.Answer, c.Error = nil, "the note is gone" }
func limited(c *stepCall) {
	c.Answer, c.Error, c.Missing = nil, "a limit of use was reached", step.MissingUnserved
}

type draws []func(c *stepCall)

// drawn is one line for each change, each in the next draw of the case.
func drawn(lineup, name string, changes draws) (lines []stepCall) {
	for i, change := range changes {
		c := scoredLine(lineup, change)
		c.Case, c.Draw = name, i+1
		lines = append(lines, c)
	}
	return lines
}

func callsOf(t *testing.T, run string, lines ...stepCall) CallsFile {
	t.Helper()
	var text strings.Builder
	for i := range lines {
		line, err := json.Marshal(&lines[i])
		if err != nil {
			t.Fatal(err)
		}
		text.WriteString(string(line) + "\n")
	}
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	if err := os.WriteFile(path, []byte(text.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return CallsFile{path, run}
}

// score scores the lines in the project, without a referee.
func score(t *testing.T, root string, files []CallsFile) (*Scores, error) {
	t.Helper()
	table, err := LoadTable(root)
	if err != nil {
		return nil, err
	}
	s, err := ReadCalls(table, files)
	if err != nil {
		return nil, err
	}
	err = s.Score(t.Context(), nil, "", false)
	return s, err
}

func scoresOf(t *testing.T, files ...CallsFile) *Scores {
	t.Helper()
	s, err := score(t, scoredGarden(t), files)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func holdPage(t *testing.T, s *Scores, wanted ...string) {
	t.Helper()
	page := s.Page()
	for _, want := range wanted {
		if !strings.Contains(page, want) {
			t.Errorf("want %q in\n%s", want, page)
		}
	}
}

// faultLines returns the lines of the file of faults, by state.
func faultLines(t *testing.T, s *Scores) map[string][]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "faults.jsonl")
	if err := s.WriteFaults(path); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := make(map[string][]string)
	for line := range strings.Lines(string(text)) {
		var f struct{ State string }
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatal(err)
		}
		lines[f.State] = append(lines[f.State], strings.TrimSpace(line))
	}
	return lines
}

// packOf is 18 cases in 3 draws, clean but for the changes, each in the first draw of a case of its own from the one
// numbered first.
func packOf(lineup string, first int, changes draws) (lines []stepCall) {
	for i := range 18 {
		in := draws{nil, nil, nil}
		if n := i - first; n >= 0 && n < len(changes) {
			in[0] = changes[n]
		}
		lines = append(lines, drawn(lineup, fmt.Sprintf("case-%02d", i+1), in)...)
	}
	return lines
}

func TestScore_TheExampleOfTheMethodToTheDecimal(t *testing.T) {
	a := callsOf(t, "", packOf("a", 0, draws{dry, late, late, sentBack, sentBack, sentBack})...)
	b := callsOf(t, "", packOf("b", 10, draws{dry, dry, dry, late})...)
	holdPage(t, scoresOf(t, a, b),
		"| Prompt | a | b | Winner |\n|---|---|---|---|\n| advise | **64.8** | 38.9 | a |\n",
		"| a | 54 | 1 | 2 | 3 | 19 | 64.8 |\n| b | 54 | 3 | 1 | 0 | 33 | 38.9 |\n",
		"| `dry-bed-passed-over`: A dry bed is passed over. | heavy | 1 | 3 | case-01 (only), case-11 (only), case-12 (only), case-13 (only) |\n",
	)
}

func TestScore_ALeadOfOneGraveFaultIsNone(t *testing.T) {
	a := callsOf(t, "", packOf("a", 0, draws{late})...)
	b := callsOf(t, "", packOf("b", 10, draws{dry})...)
	holdPage(t, scoresOf(t, a, b), "| advise | 94.4 | 81.5 | level, a ahead by 13.0 |\n")
	holdPage(t, scoresOf(t, a), "| Prompt | a | Winner |\n|---|---|---|\n| advise | 94.4 | – |\n")
	clean := callsOf(t, "", packOf("b", 0, nil)...)
	holdPage(t, scoresOf(t, clean, callsOf(t, "", packOf("c", 0, nil)...)), "| advise | 100.0 | 100.0 | level |\n", "No fault is charged to a line-up.\n")
}

func TestScore_WhatALineShowsAndWhatTheKeyFinds(t *testing.T) {
	recorded := func(c *stepCall) {
		c.RecordedFaults = []step.RecordedFault{{Check: "the words are plain", Items: 2}, {Check: "a second check", Items: 1}}
	}
	dryAndSentBack := func(c *stepCall) { dry(c); sentBack(c) }
	refusedTwice := func(c *stepCall) { // rank says of every row that it does not hold
		dry(c)
		sentBack(c)
		c.Answer, c.Error, c.Missing = nil, "no answer accepted, tries: 2", step.MissingRefused
	}
	s := scoresOf(t, callsOf(t, "", drawn("a", "a-dry-bed", draws{nil, dryAndSentBack, recorded, late, refusedTwice})...))
	holdPage(t, s, "| a | 5 | 1 | 2 | 1 | 17 | -240.0 |\n", "| `sent-back`: An answer was sent back. | light | 0, and 1 beside a fault as grave or graver | a-dry-bed (only) |\n")
	lines := faultLines(t, s)
	if len(lines["counts"]) != 4 || len(lines["covered"]) != 1 {
		t.Fatalf("got %v", lines)
	}
	const want = `{"charged_to":"advise","profile":"for-a","lineup":"a","version":1,"prompt":"11111111aa","case":"a-dry-bed","step":"advise","form":"only","draw":2,"item":"",` +
		`"kind":"dry-bed-passed-over","class":"heavy","source":"key","rule":"","about":[],"evidence":"the leeks are watered","state":"counts"}`
	if got := strings.Join(lines["counts"], "\n"); !strings.Contains(got, want) || !strings.Contains(got, `"evidence":"the words are plain; a second check"`) {
		t.Errorf("want\n%s in\n%s", want, got)
	}
}

func TestScore_AFaultOfEveryLineupIsThePromptsOwn(t *testing.T) {
	a := drawn("a", "a-dry-bed", draws{dry, dry, nil})
	b := drawn("b", "a-dry-bed", draws{dry, nil, dry})
	s := scoresOf(t, callsOf(t, "", a...), callsOf(t, "", b...))
	holdPage(t, s, "| advise | 100.0 | 100.0 | level |\n", "and none is charged:\n\n- `dry-bed-passed-over`: A dry bed is passed over. In a-dry-bed (only).\n")
	if lines := faultLines(t, s); len(lines["prompt's own"]) != 4 || len(lines["counts"]) != 0 {
		t.Errorf("got %v", lines)
	}

	b = drawn("b", "a-dry-bed", draws{dry, nil, nil})
	holdPage(t, scoresOf(t, callsOf(t, "", a...), callsOf(t, "", b...)), "| a | 3 | 2 | 0 | 0 | 20 | -566.7 |\n| b | 3 | 1 | 0 | 0 | 10 | -233.3 |\n")

	// One answer of one model that serves two line-ups says nothing of the prompt.
	for i := range a {
		a[i].Lineup = []string{"a", "mixed"}
	}
	holdPage(t, scoresOf(t, callsOf(t, "", a...)), "| a | 3 | 2 | 0 | 0 | 20 | -566.7 |\n| mixed | 3 | 2 | 0 | 0 | 20 | -566.7 |\n", "| level |\n")
}

func TestScore_ACaseThatOneLacksIsLeftOutForAll(t *testing.T) {
	a := append(drawn("a", "kept", draws{nil, nil}), drawn("a", "limited", draws{nil, limited})...)
	a = append(append(append(a, drawn("a", "broken", draws{nil, broken})...), drawn("a", "not-asked", draws{dry})...), drawn("a", "changed", draws{dry, dry})...)
	b := append(drawn("b", "kept", draws{late, nil}), drawn("b", "limited", draws{dry, dry})...)
	b = append(append(append(b, drawn("b", "broken", draws{dry, dry})...), drawn("b", "not-asked", draws{dry, dry})...), drawn("b", "changed", draws{nil, nil})...)
	b[len(b)-1].Input = json.RawMessage(`{"sheet":"another"}`)
	s := scoresOf(t, callsOf(t, "", a...), callsOf(t, "", b...))
	holdPage(t, s,
		"| a | 2 | 0 | 0 | 0 | 0 | 100.0 |\n| b | 2 | 0 | 1 | 0 | 3 | -50.0 |\n",
		"**Left out for every line-up:**\n\n- limited (only): a has no answer in draw 2, and not by a fault of the model.\n"+
			"- broken (only): a has no answer in draw 2, and not by a fault of the model.\n"+
			"- not-asked (only): a was not asked it in 1 draw of 2.\n- changed (only): it was not given with the same input each time.\n",
	)

	// The next run asked for what the limit had stopped.
	again := callsOf(t, "", drawn("a", "limited", draws{nil, nil})...)
	holdPage(t, scoresOf(t, callsOf(t, "", a...), again, callsOf(t, "", b...)), "| a | 4 | 0 | 0 | 0 | 0 | 100.0 |\n| b | 4 | 2 | 1 | 0 | 23 | -475.0 |\n")
}

func TestScore_TwoVersionsOfAPromptAreTwoColumns(t *testing.T) {
	version := func(lines []stepCall, number int, text string) []stepCall {
		for i := range lines {
			lines[i].Version, lines[i].Prompt = number, text
		}
		return lines
	}
	sealed := callsOf(t, "", drawn("a", "a-dry-bed", draws{dry, nil})...)
	next := callsOf(t, "", version(drawn("a", "a-dry-bed", draws{nil, nil}), 2, "22222222bb")...)
	draft := callsOf(t, "", version(drawn("a", "a-dry-bed", draws{nil, dry}), 1, "33333333cc")...)
	holdPage(t, scoresOf(t, next, sealed), "| Prompt | a, version 1 | a, version 2 | Winner |\n|---|---|---|---|\n| advise | -400.0 | 100.0 | level, a, version 2 ahead by 500.0 |\n", "### advise\n")
	holdPage(t, scoresOf(t, sealed, draft), "| Prompt | a, version 1 (only 11111111) | a, version 1 (only 33333333) | Winner |\n", "| level |\n")

	both := callsOf(t, "", append(drawn("a", "a-dry-bed", draws{nil}), version(drawn("a", "another", draws{nil}), 1, "33333333cc")...)...)
	if _, err := score(t, scoredGarden(t), []CallsFile{both}); err == nil || !strings.Contains(err.Error(), "line 2: the file holds two texts of advise, form only, under version 1") {
		t.Errorf("two texts in one file: got %v", err)
	}
}

// inRun makes the line of a whole run.
func inRun(lineup, prompt, answer string) stepCall {
	return scoredLine(lineup, func(c *stepCall) {
		c.Case, c.Kind, c.Step, c.Answer = "", "", prompt, json.RawMessage(answer)
		c.Input = json.RawMessage(`{"of":"` + lineup + prompt + `"}`)
	})
}

func TestScore_AReviewIsChargedToThePromptItWasOfInWholeRunsAlone(t *testing.T) {
	const remarks = `{"remarks":[{"of":"none","words":""},{"of":"advice","words":""},{"of":"advice","words":"Weed."},{"of":"beds","words":""}]}`
	const good = `{"advice":"Water them."}`
	a := []CallsFile{callsOf(t, "walk", inRun("a", "advise", good)), callsOf(t, "walk", inRun("a", "look", remarks))}
	b := callsOf(t, "walk", inRun("b", "advise", good), inRun("b", "look", `{"remarks":[]}`))
	s := scoresOf(t, append(a, b)...)
	holdPage(t, s, "## Whole runs\n", "| advise | -500.0 | **100.0** | b |\n| look | 100.0 | 100.0 | level |\n", "| a | 1 | 0 | 2 | 0 | 6 | -500.0 |\n",
		"listed and charged to none:\n\n- `planted-elsewhere`: Another planted the bed. In walk.\n")
	if page := s.Page(); strings.Contains(page, "nothing-wrong") || strings.Contains(page, "test cases\n\nEvery") {
		t.Errorf("got\n%s", page)
	}
	lines := faultLines(t, s)
	if len(lines["counts"]) != 2 || len(lines["covered"]) != 1 || len(lines["not ours"]) != 1 ||
		!strings.Contains(lines["counts"][1], `"run":"walk","step":"look","form":"only","draw":1,"item":"remarks[2]","kind":"struck","class":"medium","source":"review"`) {
		t.Errorf("got %v", lines)
	}

	misread := callsOf(t, "walk", inRun("a", "look", `{"remarks":[{"of":"notes","words":""}]}`))
	if lines := faultLines(t, scoresOf(t, misread)); len(lines["not ours"]) != 1 || !strings.Contains(lines["not ours"][0], `"charged_to":"read-bed"`) {
		t.Errorf("a review of an answer that is not among the lines: got %v", lines)
	}

	onACase := scoredLine("a", func(c *stepCall) { c.Step, c.Kind, c.Answer = "look", "", json.RawMessage(remarks) })
	if lines := faultLines(t, scoresOf(t, callsOf(t, "", onACase, scoredLine("a", nil)))); len(lines) != 0 {
		t.Errorf("on a test case no answer was reviewed: got %v", lines)
	}
}

func TestScore_ARunThatOneDidNotFinishIsLeftOutAndItCannotWin(t *testing.T) {
	const good = `{"advice":"Water them."}`
	refused := inRun("a", "advise", good)
	refused.Answer, refused.Error, refused.Missing = nil, "no answer accepted, tries: 2", step.MissingRefused
	accepted := inRun("a", "advise", good)
	accepted.Draw = 2
	wrong := inRun("b", "look", `{"remarks":[{"of":"advice","words":""},{"of":"advice","words":""}]}`)

	first := []CallsFile{callsOf(t, "first", inRun("a", "advise", good)), callsOf(t, "first", inRun("b", "advise", good), wrong)}
	holdPage(t, scoresOf(t, append(first, callsOf(t, "second", refused), callsOf(t, "second", inRun("b", "advise", good)))...),
		"| advise | 100.0 | -500.0 | none: a is ahead by 600.0 and did not finish every run |\n", "- second: a did not finish it.\n")
	holdPage(t, scoresOf(t, append(first, callsOf(t, "second", inRun("b", "advise", good)))...), "- second: a has no such run.\n", "none: a is ahead")
	// Asked once more, the run went on: one answer was owed, and that it took a second draw is one fault.
	holdPage(t, scoresOf(t, callsOf(t, "first", refused, accepted), first[1]), "| advise | -200.0 | -500.0 | level, a ahead by 300.0 |\n", "| a | 1 | 0 | 1 | 0 | 3 | -200.0 |\n")
}

func TestScore_WhatCannotBeScoredIsRefused(t *testing.T) {
	root := scoredGarden(t)
	for name, tt := range map[string]struct {
		change func(c *stepCall)
		want   string
	}{
		"a prompt of another project": {func(c *stepCall) { c.Step = "prune" }, `line 1: "prune" is no prompt of the project`},
		"a profile of no line-up":     {func(c *stepCall) { c.Lineup = nil }, "no line-up gives advise the profile for-a"},
		"a failed case of no kind":    {func(c *stepCall) { dry(c); c.Kind = "" }, "case a-dry-bed failed its key: kind is missing"},
		"a kind that no key finds":    {func(c *stepCall) { dry(c); c.Kind = "struck" }, "kind struck is not one a key finds"},
		"no draw":                     {func(c *stepCall) { c.Draw = 0 }, "it is no line of a call"},
	} {
		if _, err := score(t, root, []CallsFile{callsOf(t, "", scoredLine("a", tt.change))}); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}
	other := scoredLine("a", func(c *stepCall) { c.Draw, c.Settings = 2, json.RawMessage(`{"effort":"low"}`) })
	if _, err := score(t, root, []CallsFile{callsOf(t, "", scoredLine("a", nil), other)}); err == nil || !strings.Contains(err.Error(), "a score is of one of them") {
		t.Errorf("two settings in one column: got %v", err)
	}
	if _, err := score(t, project, nil); err == nil || !strings.Contains(err.Error(), "scoring/faults.yaml: the project has none") {
		t.Errorf("a project without a table: got %v", err)
	}
}

// ofForm makes a line of read-bed, a prompt with two forms, answered by the model named.
func ofForm(lineup, form, model string, change func(c *stepCall)) stepCall {
	return scoredLine(lineup, func(c *stepCall) {
		c.Step, c.Form, c.Kind, c.Case, c.Prompt = "read-bed", form, "", "a-bed", "print-of-"+form
		c.Profile, c.Model = "for-"+model, model
		if change != nil {
			change(c)
		}
	})
}

func TestScore_FormsOfTwoModelsAreComparedFormByForm(t *testing.T) {
	apart := callsOf(t, "", ofForm("a", "new", "m-1", nil), ofForm("a", "update", "m-2", late))
	one := callsOf(t, "", ofForm("b", "new", "m-3", sentBack), ofForm("b", "update", "m-3", nil))
	s := scoresOf(t, apart, one)
	holdPage(t, s, "| read-bed, form new | 100.0 | 0.0 | level, a ahead by 100.0 |\n| read-bed, form update | -200.0 | 100.0 | level, b ahead by 300.0 |\n",
		"A prompt whose forms one line-up has answered by different models has a row for each form.\n", "### read-bed, form new, version 1\n", "| a | 1 | 0 | 0 | 0 | 0 | 100.0 |\n")
	if lines := strings.Join(faultLines(t, s)["counts"], "\n"); !strings.Contains(lines, `"profile":"for-m-2","lineup":"a","version":1,"prompt":"print-of-update"`) || !strings.Contains(lines, `"profile":"for-m-3","lineup":"b","version":1,"prompt":"print-of-new"`) {
		t.Errorf("got %s", lines)
	}

	// Without such a line-up the forms stay together.
	together := scoresOf(t, one)
	holdPage(t, together, "| read-bed | 50.0 | – |\n", "Every line-up is given the same inputs.\n")

	// A changed text of one form is a version of that form alone.
	draft := callsOf(t, "", ofForm("a", "update", "m-2", func(c *stepCall) { c.Prompt = "another-print" }))
	holdPage(t, scoresOf(t, apart, draft), "| read-bed, form new | 100.0 | – | – | – |\n", "| read-bed, form update | – | -200.0 | 100.0 | level, a, version 1 (update another-) ahead by 300.0 |\n")

	low := ofForm("a", "update", "m-1", func(c *stepCall) { c.Draw = 2 })
	if _, err := score(t, scoredGarden(t), []CallsFile{apart, callsOf(t, "", low)}); err == nil || !strings.Contains(err.Error(), "line-up a answers read-bed, form update, by for-m-1 (m-1)  here and by for-m-2 (m-2)  in ") {
		t.Errorf("one form under two models: got %v", err)
	}
}

func TestScore_AWholeRunHoldsTheFormsOfTwoModelsInOneRow(t *testing.T) {
	inWalk := func(form, model string) stepCall {
		return ofForm("a", form, model, func(c *stepCall) { c.Case, c.Input = "", json.RawMessage(`{"of":"`+form+`"}`) })
	}
	review := inRun("a", "look", `{"remarks":[{"of":"notes","words":""}]}`)
	s := scoresOf(t, callsOf(t, "walk", inWalk("new", "m-1"), inWalk("update", "m-2"), review))
	holdPage(t, s, "| read-bed | -50.0 | – |\n", "| a | 2 | 0 | 1 | 0 | 3 | -50.0 |\n")
	if lines := faultLines(t, s)["counts"]; len(lines) != 1 || !strings.Contains(lines[0], `{"charged_to":"read-bed","profile":"","lineup":"a"`) {
		t.Errorf("the review does not say which form it read: got %v", lines)
	}
	s = scoresOf(t, callsOf(t, "walk", inWalk("new", "m-1"), review))
	if lines := faultLines(t, s)["counts"]; len(lines) != 1 || !strings.Contains(lines[0], `"profile":"for-m-1"`) {
		t.Errorf("one form alone was read: got %v", lines)
	}
}

func TestScore_APIEquivalentCostAndTokenBreakdown(t *testing.T) {
	root := scoredGarden(t)
	lineupPath := filepath.Join(t.TempDir(), "lineup.yaml")
	const lineupYAML = `
default: claude
lineups:
  claude: {extraction: for-claude, judgement: for-claude}
  agy:    {extraction: for-agy,    judgement: for-agy}
  local:  {extraction: for-local,  judgement: for-local}
profiles:
  for-claude:
    model: m-claude
    call: claude-command
    rates: {input: 4.0, cache_read: 0.2, cache_write: 5.0, output: 20.0}
  for-agy:
    model: m-agy
    call: agy-command
    rates: {input: 3.0, cache_read: 0.15, output: 15.0, thinking: 15.0}
  for-local:
    model: m-local
    call: openai-compatible
    connection: c
`
	if err := os.WriteFile(lineupPath, []byte(lineupYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	lu, err := config.LoadLineup(lineupPath)
	if err != nil {
		t.Fatal(err)
	}
	// claude: 1,000 uncached in ($0.004) + 10,000 cached ($0.002) + 500 out ($0.010) = $0.0160/ans
	claudeLine := scoredLine("claude", func(c *stepCall) {
		c.Usage = &step.Usage{InputTokens: 11000, CacheReadTokens: 10000, OutputTokens: 500}
	})
	// agy: 1,000 uncached in ($0.003) + 10,000 cached ($0.0015) + 500 visible out + 9,500 thinking (10,000 * $15/1M = $0.150) = $0.1545/ans (9.7x)
	agyLine := scoredLine("agy", func(c *stepCall) {
		c.Usage = &step.Usage{InputTokens: 11000, CacheReadTokens: 10000, OutputTokens: 10000, ThinkingTokens: 9500}
	})
	// local: tokens recorded, no API rates -> "–" in cost, tokens shown
	localLine := scoredLine("local", func(c *stepCall) {
		c.Usage = &step.Usage{InputTokens: 11000, OutputTokens: 500}
	})
	table, err := LoadTable(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ReadCalls(table, []CallsFile{
		callsOf(t, "", claudeLine),
		callsOf(t, "", agyLine),
		callsOf(t, "", localLine),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.SetLineup(lu)
	if err := s.Score(t.Context(), nil, "", false); err != nil {
		t.Fatal(err)
	}
	holdPage(t, s,
		"**API-equivalent cost (per answer owed, retries included):**\n\n| Prompt | claude | agy | local | Cheapest |\n|---|---|---|---|---|\n| advise | **$0.016** | $0.154 (9.7×) | – | claude |\n",
		"| Line-up | Answers owed | Heavy | Medium | Light | Weighted | Score | API-eq. cost | Tokens/answer (in / cached / out / think) |\n",
		"| claude | 1 | 0 | 0 | 0 | 0 | 100.0 | $0.016/ans ($0.016 total) | 11,000 / 10,000 / 500 / 0 |\n",
		"| agy | 1 | 0 | 0 | 0 | 0 | 100.0 | $0.154/ans ($0.154 total, 9.7×) | 11,000 / 10,000 / 10,000 / 9,500 |\n",
		"| local | 1 | 0 | 0 | 0 | 0 | 100.0 | – | 11,000 / 0 / 500 / 0 |\n",
	)
}

func TestScore_TheRatesPriceOnlyWhatTheMakerDoesNot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lineup.yaml")
	const text = "default: l\nlineups: {l: {extraction: priced, judgement: free}}\nprofiles:\n" +
		"  priced: {model: m, call: claude-command, rates: {input: 4, cache_read: 0.2, cache_write: 5, output: 20}}\n" +
		"  free: {model: m, call: claude-command}\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	lineup, err := config.LoadLineup(path)
	if err != nil {
		t.Fatal(err)
	}
	usage := &step.Usage{InputTokens: 13000, CacheReadTokens: 10000, CacheWriteTokens: 2000, OutputTokens: 1000, ThinkingTokens: 500}
	for name, tt := range map[string]struct {
		profile string
		usage   *step.Usage
		own     *float64
		want    float64
		isKnown bool
	}{
		"the maker's own, with every count":  {"priced", usage, new(0.05), 0.05, true},
		"the maker's own, with no count":     {"priced", nil, new(0.05), 0.05, true},
		"the maker's own, which is nothing":  {"priced", usage, new(0.0), 0, true},
		"none from the maker":                {"priced", usage, nil, 0.036, true},
		"none from the maker, and no rates":  {"free", usage, nil, 0, false},
		"none from the maker, and no counts": {"priced", nil, nil, 0, false},
	} {
		c := &scoredCall{stepCall: stepCall{Asked: step.Asked{Profile: tt.profile}, Usage: tt.usage, CostUSD: tt.own}}
		if got, isKnown := c.estimateCostUSD(lineup); isKnown != tt.isKnown || math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("%s: got %v, %t", name, got, isKnown)
		}
	}
}
