package step

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const project = "testdata/project"

// changedProject copies the project with one text of one file changed.
func changedProject(t *testing.T, file, old, changed string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(project)); err != nil {
		t.Fatal(err)
	}
	changeFile(t, filepath.Join(dir, file), old, changed)
	return dir
}

func changeFile(t *testing.T, path, old, changed string) {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(text), old) {
		t.Fatalf("%s should hold %q: %v", path, old, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), old, changed, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func noCall(context.Context, []Call) ([]Answered, error) { return nil, errors.New("a call") }

func TestLoadWorkflow_Refusals(t *testing.T) {
	const file = "garden/1-bed-log/workflow.yaml"
	const readings = "    writes: readings\n"
	for name, tt := range map[string]struct{ file, old, changed, want string }{
		"an unknown key":                        {file, "steps:", "also_uses: ../shared\nsteps:", "also_uses"},
		"an unknown key of a step":              {file, "    each: beds\n", "    every: beds\n", "every"},
		"takes a record nobody describes":       {file, "notes, logs,", "notes, weeds, logs,", `records.json does not describe "weeds"`},
		"gives a record nobody describes":       {file, "gives: [logs,", "gives: [readings, logs,", `records.json does not describe "readings"`},
		"a function that is not there":          {file, "rule: keep_sheet", "rule: keep_all", `bed_log.py has no function "keep_all"`},
		"an input function that is not there":   {file, "input: sheet_input", "input: all_input", `bed_log.py has no function "all_input"`},
		"reads what nobody wrote":               {file, "takes: [beds, notes, logs, last_sheet]", "takes: [beds, logs, last_sheet]", `reads "notes", which is neither taken nor written above it`},
		"each of what nobody wrote":             {file, "each: beds", "each: weeds", `reads "weeds"`},
		"item without each":                     {file, "    each: beds\n", "", `reads "item"`},
		"a skipped rule writes a new record":    {file, "rule: enter_readings\n    writes: logs", "rule: enter_readings\n    writes: entered", `may be skipped and writes "entered"`},
		"a record named item":                   {file, readings, "    writes: item\n", `may not be named "item"`},
		"no title":                              {file, "title: Keep the sheet for the next walk\n    rule", "rule", "title is missing"},
		"two kinds in one step":                 {file, "    layout: sheet.yaml\n", "    layout: sheet.yaml\n    prompt: read-bed\n", "exactly one of rule, prompt and layout"},
		"a prompt that writes two records":      {file, readings, "    writes: [readings, more]\n", "with rule also a list"},
		"a rule with an input":                  {file, "    rule: keep_sheet\n", "    rule: keep_sheet\n    input: sheet_input\n", "input goes with prompt and layout"},
		"a layout without an input":             {file, "    input: sheet_input\n", "", "a prompt and a layout need input"},
		"only_when at a rule":                   {file, "    rule: keep_sheet\n", "    rule: keep_sheet\n    only_when: always\n", "go with prompt"},
		"a prompt without an input":             {file, "    input: read_bed_input\n", "", "need input"},
		"a prompt that is not there":            {file, "prompt: read-bed", "prompt: read-row", "read-row"},
		"a layout that sends what is no text":   {"garden/1-bed-log/sheet.yaml", "send: kinds", "send: names", `sends "names"`},
		"a layout that reads its own name":      {"garden/1-bed-log/sheet.yaml", "state, quote]", "state, quote, name]", "statements of healthy: reads has name or list"},
		"a layout's slots that no part defines": {"garden/1-bed-log/sheet.yaml", "slots: moods", "slots: mood", `sheet.yaml: texts: sheet: slots names "mood", which parts does not have (it has: moods)`},
		"a layout's sets in a circle":           {"garden/1-bed-log/sheet.yaml", "  healthy: plants[state=growing]", "  healthy: fresh[state=growing]\n  fresh: healthy[quote=not_empty]", "sheet.yaml: sets: fresh leads in a circle: fresh, healthy, fresh"},
		"a layout's slot that names itself":     {"garden/1-bed-log/sheet.yaml", `- text: "{entry.state}"`, `- text: "{mood|none}"`, "sheet.yaml: parts: moods: mood leads in a circle: mood, mood"},
		"a layout's slots in a circle":          {"garden/1-bed-log/sheet.yaml", `- text: "{entry.state}"`, `- text: "{tone}"` + "\n    tone:\n      - text: \"{voice}\"\n    voice:\n      - text: \"so {mood}\"", "sheet.yaml: parts: moods: mood leads in a circle: mood, tone, voice, mood"},
		"a layout's slot in its own test":       {"garden/1-bed-log/sheet.yaml", `- text: "{entry.state}"`, `- when: {has_none: "healthy[quote={mood}]"}` + "\n        text: x", "sheet.yaml: parts: moods: mood leads in a circle: mood, mood"},
		"a layout's set that is no path":        {"garden/1-bed-log/sheet.yaml", "healthy: plants[", "healthy: [", "sheet.yaml: "},
		"a second document":                     {file, "steps:\n", "---\nsteps:\n", "workflow.yaml: line 7: a second document"},
		"a second document of a layout":         {"garden/1-bed-log/sheet.yaml", "statements:\n", "---\nstatements:\n", "sheet.yaml: line 7: a second document"},
		"an empty step":                         {file, "steps:\n", "steps:\n  -\n", "line 8: an item of a list is empty"},
		"an unknown key of a layout":            {"garden/1-bed-log/sheet.yaml", "once_per", "once", "once"},
		"takes a path":                          {"afterwards/3-second-look/workflow.yaml", "[beds, advice]", "[look/input.json]", `records.json does not describe "look/input.json"`},
		"gives what its own records.json lacks": {"afterwards/3-second-look/workflow.yaml", "gives: [verdict]", "gives: [logs]", `records.json does not describe "logs"`},
		"rules that cannot be read":             {"rules/bed_log.py", "from beds", "from bed", "rules/bed_log.py: exit status 1"},
		"no rules file":                         {file, "rules: rules/bed_log.py\n", "", "rules is missing: name the file of the workflow's rules, as rules/NAME.py"},
		"rules out of the folder rules":         {file, "rules/bed_log.py", "shared/bed_log.py", "write rules/bed_log.py"},
		"a layout by a path upward":             {file, "layout: sheet.yaml", "layout: ../1-bed-log/sheet.yaml", "write sheet.yaml, the name of a file in the same folder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := changedProject(t, tt.file, tt.old, tt.changed)
			folder := filepath.Dir(tt.file)
			if folder == "rules" {
				folder = "garden/1-bed-log"
			}
			if _, err := LoadWorkflow(t.Context(), filepath.Join(dir, folder)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error with %q, got %v", tt.want, err)
			}
		})
	}

	const advice = "garden/2-advice/workflow.yaml"
	dir := changedProject(t, advice, "gives: [advice]", "gives: [logs]")
	changeFile(t, filepath.Join(dir, advice), "writes: answer", "writes: logs")
	changeFile(t, filepath.Join(dir, advice), "  - title: Tidy the advice\n    rule: tidy_advice\n    writes: advice\n", "")
	if _, err := LoadWorkflow(t.Context(), filepath.Join(dir, "garden", "2-advice")); err == nil || !strings.Contains(err.Error(), `gives has "logs", which may not be there at the end`) {
		t.Errorf("gives what may not be there: got %v", err)
	}
}

func TestLoadChain_Refusals(t *testing.T) {
	const file = "pipeline.yaml"
	for name, tt := range map[string]struct{ old, changed, want string }{
		"an unknown key":               {"  gives:", "  hands: x\n  gives:", "hands"},
		"two kinds in one entry":       {"- chain: garden", "- chain: garden\n  private: x", "exactly one of private, chain, workflow and retry"},
		"a chain that gives nothing":   {"  gives: [logs, last_sheet, advice]\n", "", "a chain has workflows and gives"},
		"only_when at a chain":         {"- chain: garden", "- chain: garden\n  only_when: x", "only_when goes with workflow"},
		"another name":                 {"chain: garden", "chain: gardens", `no chain "garden" (it has: gardens)`},
		"two chains of one name":       {"- workflow: afterwards/3-second-look\n  only_when: there is advice\n", "- chain: garden\n  workflows: [afterwards/3-second-look]\n  gives: [verdict]\n", "two chains"},
		"gives what no workflow gives": {"gives: [logs,", "gives: [verdict, logs,", `gives has "verdict"`},
		"a workflow that is not there": {"garden/2-advice", "garden/2-advise", "2-advise"},
		"a workflow of its name":       {"chain: garden", "chain: garden/2-advice", `a chain and a workflow are both named "garden/2-advice"`},
		"an empty item":                {"- workflow: a", "-\n- workflow: a", "line 6: an item of a list is empty"},
		"a retry beside a chain":       {"- chain: garden", "- chain: garden\n  retry: {times: 0}", "retry stands in an entry of its own"},
		"two retries":                  {"- private: Walking", "- retry: {times: 0}\n- private: Walking", "entry 2: retry is stated twice"},
		"a retry without its text":     {"text: shared/retry.md, ", "", "entry 1: retry.text is missing"},
		"a workflow by a path upward":  {"garden/2-advice]", "garden/../garden/2-advice]", "write garden/2-advice, the path from the top folder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := LoadChain(t.Context(), changedProject(t, file, tt.old, tt.changed), "garden"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error with %q, got %v", tt.want, err)
			}
		})
	}
}

func TestLoadChain_LoadsItsOwnWorkflowsAlone(t *testing.T) {
	dir := changedProject(t, "afterwards/3-second-look/workflow.yaml", "takes:", "take:")
	if _, err := LoadChain(t.Context(), dir, "garden"); err != nil {
		t.Error(err)
	}
}

const taken = `{"beds":[{"id":1,"name":"North wall"}],"notes":[],"logs":[],"last_sheet":[],"advice":""}`

func TestRun_RefusesTheRecordsHandedIn(t *testing.T) {
	c, err := LoadChain(t.Context(), project, "garden")
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct{ old, changed, want string }{
		"a record nobody gives": {`"beds":[{"id":1,"name":"North wall"}],`, "", `"beds" is missing`},
		"a record nobody takes": {`"notes"`, `"verdict":{},"notes"`, `"verdict" is not asked for`},
		// The second workflow takes it: it is refused before the first one runs.
		"another shape": {`"advice":""`, `"advice":3`, "advice: 3 is not of type string"},
		"no object":     {taken, "[]", "the records handed in"},
	} {
		if _, _, err := c.Run(t.Context(), []byte(strings.Replace(taken, tt.old, tt.changed, 1)), noCall); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
}

func TestRun_StopsOnWhatARuleMayNotAnswer(t *testing.T) {
	const rules = "rules/bed_log.py"
	for name, tt := range map[string]struct{ file, old, changed, want string }{
		"no call without only_when":  {"garden/1-bed-log/workflow.yaml", "    only_when: the bed has an unread note\n", "", "the step has no only_when"},
		"another record than writes": {rules, `return {"logs": [log`, `return {"log": [log`, `"logs" is missing`},
		"a form that is not there":   {rules, "        return {}\n", `        return {"form": "old", "input": {}}` + "\n", `has no form "old"`},
		"a form without an input":    {rules, "        return {}\n", `        return {"form": "new"}` + "\n", "the output is neither"},
		"an input that does not fit": {rules, "        return {}\n", `        return {"form": "new", "input": {}}` + "\n", "read-bed, form new: the input did not have the described shape: $: `bed` is missing (and 1 more)"},
		"a layout without before":    {rules, `, "before": last_sheet`, "", "before, a list"},
		"a list the layout lacks":    {rules, `{"now": {`, `{"now": {"weeds": [], `, `"weeds" is not asked for`},
		"a shape records.json lacks": {rules, `sheet["statements"]`, `[{}]`, "1-bed-log gives: last_sheet[0]: `bed` is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, err := LoadChain(t.Context(), changedProject(t, tt.file, tt.old, tt.changed), "garden")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := c.Run(t.Context(), []byte(taken), noCall); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error with %q, got %v", tt.want, err)
			}
		})
	}
}

// A plant that is healthy and wilting to the layout has two names. Its own statements hold it twice.
func TestLayout_TheSameInputWithItsOwnStatementsChangesNothing(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(project, "garden", "1-bed-log", "sheet.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := readLayout([]byte(strings.Replace(string(raw), "plants[state=wilting]", "plants[quote=not_empty]", 1)))
	if err != nil {
		t.Fatal(err)
	}
	now := json.RawMessage(`{"beds":[{"id":1,"name":"Gate"}],"plants":[{"bed":1,"plant":"beans","state":"growing","quote":"up"}]}`)
	first, err := l.fill(now, json.RawMessage("[]"))
	if err != nil || strings.Join(first.New, " ") != "1.beans 1.beans!" {
		t.Fatalf("got %+v, %v", first, err)
	}
	again, err := l.fill(now, encode(first.Statements))
	if err != nil || len(again.New)+len(again.Changed)+len(again.Gone) != 0 {
		t.Errorf("got new %v, changed %v, gone %v, %v", again.New, again.Changed, again.Gone, err)
	}
	gone, err := l.fill(json.RawMessage(`{"beds":[],"plants":[]}`), encode(first.Statements))
	if err != nil || strings.Join(gone.Gone, " ") != "1.beans 1.beans!" {
		t.Errorf("got gone %v, %v", gone.Gone, err)
	}
}

func TestLayout_AStatementOfLastTimeThatNoKindTakesIsNamed(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(project, "garden", "1-bed-log", "sheet.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := readLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	const last = `{"bed":1,"plant":"beans","state":"growing","quote":"up","list":"plants","name":"1.beans"}`
	for name, changed := range map[string]string{
		"another name":        strings.Replace(last, "1.beans", "1.bean", 1),
		"a state no kind has": strings.Replace(last, "growing", "dead", 1),
	} {
		var one struct{ Name string }
		if err := json.Unmarshal([]byte(changed), &one); err != nil {
			t.Fatal(err)
		}
		// The statement beside it is taken, and in the second case under the same name.
		_, err := l.fill(json.RawMessage(`{"beds":[],"plants":[]}`), json.RawMessage("["+last+","+changed+"]"))
		if err == nil || !strings.Contains(err.Error(), `before: no kind of statement gives "`+one.Name+`" of plants that name now`) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestRun_AnEmptyListUnderEachWithoutOnlyWhenIsAnEmptyList(t *testing.T) {
	c, err := LoadWorkflow(t.Context(), filepath.Join(changedProject(t, "garden/1-bed-log/workflow.yaml", "    only_when: the bed has an unread note\n", ""), "garden", "1-bed-log"))
	if err != nil {
		t.Fatal(err)
	}
	_, did, err := c.Run(t.Context(), []byte(`{"beds":[],"notes":[],"logs":[],"last_sheet":[]}`), noCall)
	if err != nil || did[0].Steps[2].Did != "ran" {
		t.Errorf("the rule that reads the list should run, got %+v, %v", did, err)
	}
}

func TestShape_TrimKeepsWhatIsDescribedInTheDescribedOrder(t *testing.T) {
	var s *shape
	if err := json.Unmarshal([]byte(`{"type":"object","required":["b","a"],"properties":{"a":{"type":"array","items":{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}},"b":{"type":"string"}}}`), &s); err != nil {
		t.Fatal(err)
	}
	if got := s.trim(json.RawMessage(`{"a":[{"n":1,"x":2}],"c":3,"b":"<é>"}`)); string(got) != `{"b":"<é>","a":[{"n":1}]}` {
		t.Errorf("got %s", got)
	}
}

func TestLoadWorkflow_InAProjectOneThatItNames(t *testing.T) {
	dir := changedProject(t, "pipeline.yaml", "- workflow: afterwards/3-second-look\n  only_when: there is advice\n", "")
	folder := filepath.Join(dir, "afterwards", "3-second-look")
	if _, err := LoadWorkflow(t.Context(), folder); err == nil || !strings.HasSuffix(err.Error(), folder+": pipeline.yaml does not name this workflow") {
		t.Errorf("got %v", err)
	}
}

// Found before the first workflow's calls are paid for.
func TestLoadChain_TwoWorkflowsWhoseRecordsDisagree(t *testing.T) {
	const own = "garden/2-advice/records.json"
	load := func(dir string) error {
		_, err := LoadChain(t.Context(), dir, "garden")
		return err
	}
	dir := changedProject(t, "garden/records.json", "{", "{")
	text, err := os.ReadFile(filepath.Join(dir, "garden", "records.json"))
	if err != nil {
		t.Fatal(err)
	}
	put := func(old, changed string) {
		if !strings.Contains(string(text), old) {
			t.Fatalf("records.json should hold %q", old)
		}
		if err := os.WriteFile(filepath.Join(dir, own), []byte(strings.Replace(string(text), old, changed, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("{", "{")
	if err := load(dir); err != nil {
		t.Errorf("the same description in two files: %v", err)
	}
	const changed = "\"changed\": {\n     \"type\": \"array\",\n     \"items\": {\n      \"type\": \"string\""
	for want, tt := range map[string][2]string{
		"2-advice takes another sheet than 1-bed-log gives: sheet.changed[] is of type string, not integer": {changed, strings.Replace(changed, "string", "integer", 1)},
		"sheet.changed[] may hold a word that is not one of [\"beans\"]":                                    {changed, changed + `, "enum": ["beans"]`},
		"gives: sheet: \"altered\" is missing":                                                              {"\"changed\": {", "\"altered\": {"},
	} {
		put(tt[0], tt[1])
		if want[:5] == "gives" {
			changeFile(t, filepath.Join(dir, own), "\"changed\",", "\"altered\",")
		}
		if err := load(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	// A record that only the later workflow is handed may be described as it likes.
	put("\"advice\": {\n   \"type\": \"string\"", "\"advice\": {\n   \"type\": \"integer\"")
	if err := load(dir); err != nil {
		t.Errorf("a record from outside: %v", err)
	}
}

func TestLoadWorkflow_ADraftIsRefused(t *testing.T) {
	const prompt = "garden/2-advice/advise"
	dir := changedProject(t, "lineup.yaml", "default", "default")
	if _, err := Seal(t.Context(), filepath.Join(dir, prompt)); err != nil {
		t.Fatal(err)
	}
	changeFile(t, filepath.Join(dir, prompt, "prompt.md"), "Say", "Tell me")
	const want = "raise the version and run cheapshot seal"
	if _, err := LoadWorkflow(t.Context(), filepath.Join(dir, "garden", "2-advice")); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a workflow: got %v", err)
	}
	if _, err := LoadChain(t.Context(), dir, "garden"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a chain: got %v", err)
	}
}

func TestReads_AListUnderEachThatTheRuleTakesTooIsReadOnce(t *testing.T) {
	dir := changedProject(t, "rules/bed_log.py", "def read_bed_input(item, notes, logs)", "def read_bed_input(item, notes, beds, logs)")
	w, err := loadWorkflow(t.Context(), filepath.Join(dir, "garden", "1-bed-log"))
	if err != nil {
		t.Fatal(err)
	}
	if reads := strings.Join(w.reads(&w.set.Steps[1]), " "); reads != "notes beds logs" {
		t.Errorf("got %q", reads)
	}
}

func TestLayout_WhatStopsAFill(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(project, "garden", "1-bed-log", "sheet.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	const (
		now   = `{"beds":[{"id":1,"name":"Gate"}],"plants":[{"bed":1,"plant":"beans","state":"growing","quote":"up"}]}`
		where = `where: {has_none: "plants[bed={bed.id}]"}`
	)
	for name, tt := range map[string]struct{ old, changed, now, before, want string }{
		"as it should be":                    {"", "", now, `[]`, ""},
		"what is no list":                    {"", "", `{"beds":[],"plants":{}}`, `[]`, "plants is not a list"},
		"a list that is not there":           {"", "", `{"beds":[]}`, `[]`, `the lists under reads: "plants" is missing`},
		"a field that is not there":          {"", "", strings.Replace(now, `,"quote":"up"`, "", 1), `[]`, `has no "quote"`},
		"a statement of another list":        {"", "", now, `[{"list":"weeds","name":"1.beans"}]`, `before: a statement came from the list "weeds", and none does now`},
		"a statement without a field":        {"", "", now, `[{"list":"plants","name":"1.beans"}]`, `before: `},
		"a slot of which no choice holds":    {`- text: "{entry.state}"`, `- when: {state: empty}` + "\n        text: x", strings.Replace(now, "growing", "dead", 1), `[]`, "mood: no choice holds"},
		"a test nobody knows, under where":   {where, "where: {name: full}", now, `[]`, "name: a test is empty, not_empty, {equals: VALUE} or has_none: PATH"},
		"a test nobody knows, under when":    {"{equals: growing}", "{is: growing}", now, `[]`, "state: a test is empty, not_empty"},
		"a field that is not there, in when": {"quote: not_empty}", "quotes: not_empty}", now, `[]`, `has no "quotes"`},
	} {
		l, err := readLayout([]byte(strings.Replace(string(raw), tt.old, tt.changed, 1)))
		if err != nil || (tt.old != "" && !strings.Contains(string(raw), tt.old)) {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := l.fill(json.RawMessage(tt.now), json.RawMessage(tt.before)); (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}
}
