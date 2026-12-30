package step

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testProject(t *testing.T, dir, only string) (out string, err error) {
	t.Helper()
	var said strings.Builder
	err = Test(t.Context(), dir, only, false, &said)
	return said.String(), err
}

func TestTest_EveryTestOfTheProjectHolds(t *testing.T) {
	const want = "workflow files: 4 of 4\nwhole runs: 7 of 7\nsecond runs: 4 of 4\nwritten pages: 4 of 4\ntest cases: 1 of 1\nline-up file: 1 of 1\ntable of faults: 0 of 0\nreferee: 0 of 0\n"
	if out, err := testProject(t, project, ""); err != nil || out != want {
		t.Errorf("got %v\n%s", err, out)
	}
	const alone = "workflow files: 1 of 1\nwhole runs: 1 of 1\nsecond runs: 1 of 1\nwritten pages: 1 of 1\ntest cases: 1 of 1\nline-up file: 0 of 0\ntable of faults: 0 of 0\nreferee: 0 of 0\n"
	if out, err := testProject(t, project, filepath.Join(project, "garden", "2-advice")); err != nil || out != alone {
		t.Errorf("one workflow alone: got %v\n%s", err, out)
	}
	const own = "workflow files: 1 of 1\nwhole runs: 1 of 1\nsecond runs: 0 of 0\nwritten pages: 1 of 1\ntest cases: 0 of 0\nline-up file: 0 of 0\ntable of faults: 0 of 0\nreferee: 0 of 0\n"
	if out, err := testProject(t, project, filepath.Join(project, "afterwards", "3-second-look")); err != nil || out != own {
		t.Errorf("a workflow with a records.json of its own: got %v\n%s", err, out)
	}
	if out, err := testProject(t, filepath.Join(project, "garden", "2-advice"), ""); err != nil || out != want {
		t.Errorf("from a folder inside the project: got %v\n%s", err, out)
	}
	if _, err := testProject(t, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "no pipeline.yaml") {
		t.Errorf("a folder in no project should be refused, got %v", err)
	}
}

func TestTest_AWorkflowInNoProjectHoldsItsOwnTests(t *testing.T) {
	const run = "tests/runs/advice-first.json"
	folder := filepath.Join(t.TempDir(), "2-advice")
	copyTo := func(at, from string) {
		if err := os.CopyFS(filepath.Join(folder, at), os.DirFS(filepath.Join(project, from))); err != nil {
			t.Fatal(err)
		}
	}
	copyTo(".", "garden/2-advice")
	copyTo("tests/prompts", "tests/prompts")
	for to, from := range map[string]string{"records.json": "garden/records.json", "shared/retry.md": "shared/retry.md", "rules/advice.py": "rules/advice.py", run: run} {
		text, err := os.ReadFile(filepath.Join(project, from))
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(filepath.Join(folder, to)), 0o700), os.WriteFile(filepath.Join(folder, to), text, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testProject(t, ".", folder); err == nil || !strings.Contains(out, "retry is missing: state it here") {
		t.Errorf("no project states a retry for it: got %v\n%s", err, out)
	}
	changeFile(t, filepath.Join(folder, "advise", "step.yaml"), "checks:", "retry: {text: shared/retry.md, times: 1}\nchecks:")
	if out, err := testProject(t, ".", folder); err == nil || !strings.Contains(out, "FAILS whole runs: 2-advice/"+run+`: of: there is no workflow and no chain "garden/2-advice"`) {
		t.Errorf("a run of another name than the folder's: got %v\n%s", err, out)
	}
	changeFile(t, filepath.Join(folder, run), `"garden/2-advice"`, `"2-advice"`)
	if out, err := testProject(t, ".", folder); err != nil || !strings.Contains(out, "whole runs: 1 of 1\nsecond runs: 1 of 1\n") || !strings.Contains(out, "test cases: 1 of 1\n") {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestTest_NothingIsLeftOutInSilence(t *testing.T) {
	const advice = "garden/2-advice"
	dir := changedProject(t, "pipeline.yaml", "- workflow: afterwards/3-second-look\n  only_when: there is advice\n", "")
	if err := os.Mkdir(filepath.Join(dir, "tests", "prompts", "advice"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"garden/old/2-advice", ".hidden/2-advice"} {
		if err := os.CopyFS(filepath.Join(dir, at), os.DirFS(filepath.Join(project, advice))); err != nil {
			t.Fatal(err)
		}
	}
	const notNamed = "/workflow.yaml: pipeline.yaml does not name this workflow\n"
	out, err := testProject(t, dir, "")
	for _, want := range []string{
		"FAILS workflow files: afterwards/3-second-look" + notNamed,
		"FAILS workflow files: garden/old/2-advice" + notNamed,
		"FAILS whole runs: tests/runs/second-look-first.json: of: there is no workflow and no chain \"afterwards/3-second-look\"\n",
		"FAILS test cases: tests/prompts/advice: the project has no prompt of this name\n",
	} {
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("want %q, got %v\n%s", want, err, out)
		}
	}
	if strings.Contains(out, "hidden") {
		t.Errorf("a hidden folder is no part of the project, got\n%s", out)
	}
	if out, err := testProject(t, dir, filepath.Join(dir, "garden", "old", "2-advice")); err == nil || !strings.Contains(out, "garden/old/2-advice"+notNamed) {
		t.Errorf("one workflow alone: got %v\n%s", err, out)
	}
}

func TestTest_EachWorkflowAndChainHasAWholeRun(t *testing.T) {
	for of, run := range map[string]string{"afterwards/3-second-look": "second-look-first", "garden": "garden-*"} {
		dir := changedProject(t, "lineup.yaml", "default", "default")
		files, _ := filepath.Glob(filepath.Join(dir, "tests", "runs", run+".json"))
		for _, file := range files {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, "FAILS whole runs: tests/runs: "+of+" has no whole run\n") || strings.Count(out, "FAILS ") != 1 {
			t.Errorf("%s: got %v\n%s", of, err, out)
		}
	}
}

func TestTest_AWorkflowThatDoesNotLoadIsOneFailureAndNotItsRunsToo(t *testing.T) {
	dir := changedProject(t, "afterwards/3-second-look/workflow.yaml", "takes:", "take:")
	if out, err := testProject(t, dir, ""); err == nil || strings.Contains(out, "FAILS whole runs") {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestTest_AWrittenPageIsWhatTheFilesSay(t *testing.T) {
	const page, front = "garden/1-bed-log/README.md", "README.md"
	for name, tt := range map[string]struct {
		file, old, changed string
		stale              []string
	}{
		"a page changed by hand":      {page, "What grows", "What grew", []string{page}},
		"a rule that says other":      {"rules/bed_log.py", "A log leaves with its bed.", "A log goes with its bed.", []string{page}},
		"a rule that a check names":   {"rules/advice.py", "The advice is one sentence.", "One sentence is enough.", []string{"garden/2-advice/README.md"}},
		"a model's title, on both":    {"garden/1-bed-log/workflow.yaml", "Read each bed", "Study each bed", []string{page, front}},
		"a fixed rule's title":        {"garden/1-bed-log/workflow.yaml", "Keep the sheet", "Hold the sheet", []string{page}},
		"a word of the front page":    {front, "A garden", "The garden", nil},
		"private work in other words": {"pipeline.yaml", "Walking the garden", "A \"walk\"", []string{front}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := changedProject(t, tt.file, tt.old, tt.changed)
			out, _ := testProject(t, dir, "")
			for _, file := range tt.stale {
				if !strings.Contains(out, "FAILS written pages: "+file+": ") {
					t.Errorf("%s should be stale, got\n%s", file, out)
				}
			}
			if strings.Count(out, "FAILS ") != len(tt.stale) {
				t.Errorf("got\n%s", out)
			}
		})
	}

	dir := changedProject(t, "garden/1-bed-log/workflow.yaml", "Read each bed", "Study each bed")
	if err := os.Remove(filepath.Join(dir, "garden", "2-advice", "README.md")); err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	if err := Test(t.Context(), dir, "", true, &said); err != nil {
		t.Errorf("writing: %v\n%s", err, said.String())
	}
	if out, err := testProject(t, dir, ""); err != nil {
		t.Errorf("after writing: %v\n%s", err, out)
	}

	dir = changedProject(t, front, "<!-- diagram: end -->", "")
	if out, _ := testProject(t, dir, ""); !strings.Contains(out, "README.md: it has no lines <!-- diagram: start -->") {
		t.Errorf("a front page without a place for the diagram: got\n%s", out)
	}
}

func TestTest_NamesAFailureAndGoesOn(t *testing.T) {
	const (
		first, dryBed = "tests/runs/bed-log-first.json", "tests/prompts/advise/only/a-dry-bed"
		advice, walk  = "tests/runs/advice-first.json", "tests/runs/garden-first.json"
	)
	for name, tt := range map[string]struct{ file, old, changed, want string }{
		"a rule without a sentence":          {"rules/advice.py", "    \"\"\"The advice is one sentence.\"\"\"\n", "", "advice_is_short has no docstring"},
		"no pipeline that can be read":       {"pipeline.yaml", "gives:", "hands:", "no workflow was tested"},
		"a call that is not listed":          {first, `"form": "new"`, `"form": "update"`, "a call the run does not list next: read-bed, form new, item"},
		"a listed call not made":             {advice, `"answers": [`, `"answers": [{"prompt": "advise", "form": "only", "answer": {"advice": "Water the leeks."}}, `, "a call the run lists was not made: advise, form only"},
		"a stored answer sent back":          {first, `"state": "growing"`, `"state": "dead"`, "a plant grows or wilts"},
		"a stored answer's shape":            {first, `"state": "growing",`, "", "`state` is missing"},
		"another record handed back":         {first, `"quote": "the leeks are`, `"quote": "leeks are`, `handed_back.logs[1].plants[0].quote is "the leeks are wilting", not "leeks are wilting"`},
		"an unknown record handed in":        {"tests/runs/garden-next-walk.json", `"beds"`, `"verdict": 1, "beds"`, `"verdict" is not asked for`},
		"a call of the second run":           {walk, `"notes[].unread": false`, `"notes[].unread": true`, "second runs: "},
		"a setting of nothing":               {walk, "notes[].unread", "notes[].read", "notes[].read: there is no such field"},
		"a setting with a filter":            {walk, "notes[].unread", "notes[bed=1].unread", "without a filter"},
		"a run carried on from none":         {"tests/runs/garden-next-walk.json", `"garden-first"`, `"garden-last"`, "garden-next-walk.json: carried_from: open "},
		"a key no run has":                   {walk, `"of"`, `"by": "", "of"`, "tests/runs/garden-first.json: "},
		"another shape than takes names":     {"tests/runs/second-look-first.json", `"name": "North wall"`, `"name": 1`, "beds[0].name: 1 is not of type string"},
		"a workflow the chain lacks":         {"afterwards/3-second-look/workflow.yaml", "takes:", "take:", "pipeline.yaml: entry 3: "},
		"an entry that is not there":         {"pipeline.yaml", "3-second-look", "3-third-look", "pipeline.yaml: entry 3: "},
		"a check by no rule of its file":     {"garden/2-advice/advise/step.yaml", "rule: advice_is_short", "rule: advice_is_long", `rules/advice.py has no function "advice_is_long"`},
		"a workflow file":                    {"afterwards/3-second-look/workflow.yaml", "takes:", "take:", "workflow files: "},
		"a test case":                        {dryBed + "/case.yaml", "fault:", "note:", "FAILS test cases: " + dryBed + ": case.yaml: "},
		"the input of a test case":           {dryBed + "/input.json", "}", "", dryBed + ": input.json: the input did not have the described shape: $: not JSON"},
		"a right answer":                     {dryBed + "/right-answer.json", "Water", "Weed", dryBed + ": right-answer.json: it fails the case's key: the leeks are watered\n"},
		"a right answer of two sentences":    {dryBed + "/right-answer.json", "leeks.", "leeks. Dig.", dryBed + ": right-answer.json: it fails the step's own checks: the advice is short (1)\n"},
		"a key that reads what is not there": {dryBed + "/case.yaml", "expect:", "expect:\n  - {name: beds, count: 'input.beds[]', is: 0}", `expect: "beds": the input of form only has no input.beds`},
		"a wrong answer":                     {dryBed + "/wrong-answer.json", "Leave", "Water", dryBed + ": wrong-answer.json: it passes the case's key\n"},
		"a wrong answer's shape":             {dryBed + "/wrong-answer.json", "advice", "advise", "wrong-answer.json: $: `advice` is missing"},
		"a form the step lacks":              {"garden/2-advice/advise/step.yaml", "  only:", "  all:", `FAILS test cases: tests/prompts/advise/only: `},
		"a line-up file":                     {"lineup.yaml", "default:", "defaults:", "FAILS line-up file: lineup.yaml: "},
		"a line-up of no prompt":             {"lineup.yaml", "look:", "lock:", `lineup.yaml: a line-up gives a profile to "lock"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := changedProject(t, tt.file, tt.old, tt.changed)
			out, err := testProject(t, dir, "")
			if err == nil || !strings.Contains(out, tt.want) || strings.Count(out, "FAILS ") == 0 || !strings.Contains(out, "\nsecond runs: ") {
				t.Errorf("want a failure with %q, got %v\n%s", tt.want, err, out)
			}
		})
	}
}

func TestTest_ARankingPageBehindItsPromptIsANotice(t *testing.T) {
	const prompt = "garden/2-advice/advise"
	dir := changedProject(t, "lineup.yaml", "default", "default")
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, prompt, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seal := func() *Step {
		if _, err := Seal(t.Context(), filepath.Join(dir, prompt)); err != nil {
			t.Fatal(err)
		}
		s, err := Load(t.Context(), filepath.Join(dir, prompt), "only")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	heading := seal().Heading()
	packs, err := LoadPacks(t.Context(), filepath.Join(dir, prompt), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	put("ranking.md", "## "+heading+", invented pack of 1 case "+packs[0].Mark()+"\n")
	if out, err := testProject(t, dir, ""); err != nil || strings.Contains(out, "NOTICE") {
		t.Errorf("a page of the present version: got %v\n%s", err, out)
	}

	changeFile(t, filepath.Join(dir, prompt, "step.yaml"), "version: 1", "version: 2")
	put("prompt.md", "Say what to do today.")
	want := "NOTICE " + prompt + "/ranking.md is behind its prompt: it has no figures for " + seal().Heading() + "."
	if out, err := testProject(t, dir, ""); err != nil || !strings.Contains(out, want) || !strings.Contains(want, "Form: only — prompt version 2 (`") {
		t.Errorf("want %q and no failure, got %v\n%s", want, err, out)
	}
}

func TestTest_AFileThatCasesRestOnIsLookedOverWhenItChanges(t *testing.T) {
	const prompt, sheet = "garden/2-advice/advise", "garden/1-bed-log/sheet.yaml"
	const notice = "NOTICE " + sheet + " is not as it was when " + prompt + " was sealed"
	dir := changedProject(t, prompt+"/step.yaml", "version: 1\n", "version: 1\ncases_rest_on: [garden/1-bed-log/sheet.yaml]\n")
	at := filepath.Join(dir, prompt)
	seal := func() {
		if _, err := Seal(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		what      string
		do        func()
		isNoticed bool
	}{
		{"never sealed", func() {}, false},
		{"sealed", seal, false},
		{"the file has changed", func() { changeFile(t, filepath.Join(dir, sheet), "statements:", "statements: # by kind") }, true},
		{"sealed again under the same version", seal, false},
	} {
		tt.do()
		out, err := testProject(t, dir, "")
		if err != nil || strings.Contains(out, notice) != tt.isNoticed || strings.Contains(out, "NOTICE") != tt.isNoticed {
			t.Errorf("%s: got %v\n%s", tt.what, err, out)
		}
		if s, err := Load(t.Context(), at, "only"); err != nil || s.Draft != nil {
			t.Errorf("%s: the prompt itself is as it was, got %+v, %v", tt.what, s, err)
		}
	}
	changeFile(t, filepath.Join(at, "step.yaml"), "sheet.yaml", "sheets.yaml")
	if _, err := Load(t.Context(), at, "only"); err == nil || !strings.Contains(err.Error(), "cases_rest_on: open ") {
		t.Errorf("a file that is not there: got %v", err)
	}
}

func TestTest_AChangedWordThatARuleSendsBreaksTheSeal(t *testing.T) {
	const prompt = "garden/2-advice/advise"
	dir := changedProject(t, prompt+"/step.yaml", "version: 1\n", "version: 1\nsealed_with: [words.md]\n")
	words := filepath.Join(dir, prompt, "words.md")
	if err := os.WriteFile(words, []byte("Say it in one sentence."), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Seal(t.Context(), filepath.Join(dir, prompt)); err != nil {
		t.Fatal(err)
	}
	if out, err := testProject(t, dir, ""); err != nil {
		t.Fatalf("sealed: got %v\n%s", err, out)
	}
	changeFile(t, words, "one", "1")
	const want = "form only: a text, the answer's description or a check's name is not the one sealed as version 1: raise the version"
	if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, want) || strings.Contains(out, "NOTICE") {
		t.Errorf("want %q and no notice, got %v\n%s", want, err, out)
	}
}

func TestTest_NoWordOfARealCaseIsShown(t *testing.T) {
	const dryBed = "tests/prompts/advise/only/a-dry-bed"
	for name, tt := range map[string]struct{ file, old, changed, want string }{
		"an input of another shape":   {dryBed + "/input.json", "{", `{"Quillhaven": 1, `, "input.json: the input did not have the described shape\n"},
		"an answer of another shape":  {dryBed + "/right-answer.json", `"Water the leeks."`, `["Quillhaven"]`, "right-answer.json: the answer did not have the agreed shape\n"},
		"a rule that quotes it":       {"rules/advice.py", `if answer["advice"].count(".") > 1`, `if answer["advice"].count(answer) > 1`, "right-answer.json: a rule gave no verdict\n"},
		"an answer against the check": {dryBed + "/right-answer.json", "leeks.", "leeks. Quillhaven.", "right-answer.json: it fails the step's own checks: the advice is short (1)\n"},
	} {
		dir := changedProject(t, tt.file, tt.old, tt.changed)
		changeFile(t, filepath.Join(dir, dryBed, "case.yaml"), "data: invented", "data: real")
		out, err := testProject(t, dir, "")
		if err == nil || !strings.Contains(out, "FAILS test cases: "+dryBed+": "+tt.want) || strings.Contains(out, "Quillhaven") {
			t.Errorf("%s: want %q, got %v\n%s", name, tt.want, err, out)
		}
	}
}

func TestTest_AStoppedTestCountsNothing(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	stop()
	var said strings.Builder
	if err := Test(ctx, project, "", false, &said); !errors.Is(err, context.Canceled) || said.Len() > 0 {
		t.Errorf("got %v\n%s", err, said.String())
	}
}

func TestDrawPipeline_LeadsOnlyWhereTheFileJoins(t *testing.T) {
	alone := func(dir, onlyWhen string) entry {
		steps := []workStep{{Title: "Work of " + dir, Prompt: "look"}}
		return entry{Workflow: dir, OnlyWhen: onlyWhen, joined: &Chain{workflows: []*workflow{{dir: "/project/" + dir, set: workflowSettings{Steps: steps}}}}}
	}
	entries := []entry{alone("texts/review", ""), alone("notes/review", ""), alone("texts/check", "there is one"), {Private: "Reading"}, alone("texts/print", "")}
	const want = `  N1(["<b>look</b><br/>Work of texts/review"]):::model
  N2(["<b>look</b><br/>Work of notes/review"]):::model
  N3(["<b>look</b><br/>Work of texts/check"]):::model
  N4["Reading"]:::private
  N5(["<b>look</b><br/>Work of texts/print"]):::model

  N2 -->|"only when there is one"| N3
  N3 --> N4
  N2 -->|"otherwise"| N4
  N4 --> N5
`
	testDrawn(t, entries, want)
}

func TestDrawPipeline_ShowsTheWorkOfModelsAndPrivateWork(t *testing.T) {
	works := func(dir string, steps ...workStep) *workflow {
		return &workflow{dir: "/project/" + dir, set: workflowSettings{Steps: steps}}
	}
	ask := func(title, prompt string) workStep {
		return workStep{Title: title, Prompt: prompt, Each: "beds", OnlyWhen: "it is unread"}
	}
	sort, printed := workStep{Title: "Sort", Rule: "sort"}, workStep{Title: "Print", Layout: "sheet.yaml"}
	testDrawn(t, []entry{
		{Private: "Walking"},
		{Chain: "garden", Workflows: []string{"garden/1-log", "garden/2-sheet", "garden/3-advice"}, joined: &Chain{workflows: []*workflow{
			works("garden/1-log", sort, ask("Read", "read-bed"), sort, ask("Compare", "compare-beds"), printed),
			works("garden/2-sheet", sort, printed),
			works("garden/3-advice", ask("Advise", "advise"), sort),
		}}},
		{Workflow: "4-look", OnlyWhen: "there is advice", joined: &Chain{workflows: []*workflow{works("4-look", sort, ask("Look", "look"))}}},
		{Private: "Working"},
	}, `  N1["Walking"]:::private
  N2(["<b>read-bed</b><br/>Read"]):::model
  N3(["<b>compare-beds</b><br/>Compare"]):::model
  N4["2-sheet<br/><i>no work of a model</i>"]
  N5(["<b>advise</b><br/>Advise"]):::model
  N6(["<b>look</b><br/>Look"]):::model
  N7["Working"]:::private

  N1 --> N2
  N2 --> N3
  N3 --> N4
  N4 --> N5
  N5 -->|"only when there is advice"| N6
  N6 --> N7
  N5 -->|"otherwise"| N7
`)
}

func testDrawn(t *testing.T, entries []entry, want string) {
	t.Helper()
	_, drawn, _ := strings.Cut(drawPipeline(entries), "flowchart TB\n")
	drawn, _, _ = strings.Cut(drawn, "\n  classDef")
	if drawn != want {
		t.Errorf("got\n%s\nwant\n%s", drawn, want)
	}
}
