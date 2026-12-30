package step

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const ruled = "testdata/ruled"

func TestRule_FaultsAreSentBackOrRecordedLikeAFailedRow(t *testing.T) {
	want := []string{"«shelf» is wider than 4", "«table» is wider than 4"}
	for form, faults := range map[string][]string{"strict": want, "noted": nil} {
		s, err := Load(t.Context(), ruled, form)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Judge(t.Context(), json.RawMessage(`{"width":4}`), `{"labels":["shelf","cup","table"]}`)
		if err != nil || !slices.Equal(got.Faults, faults) {
			t.Errorf("%s: got %+v, %v", form, got, err)
		}
		if form == "noted" && !reflect.DeepEqual(got.Recorded, []RecordedFault{{"labels fit", 2, want}}) {
			t.Errorf("%s: got %+v", form, got)
		}
		if got, err = s.Judge(t.Context(), json.RawMessage(`{"width":9}`), `{"labels":["shelf"]}`); err != nil || got.Faults != nil || got.Text == "" || len(got.Recorded) != 0 {
			t.Errorf("%s, an answer without a fault: got %+v, %v", form, got, err)
		}
	}
}

func TestRule_WhatIsNoVerdictIsAnError(t *testing.T) {
	t.Setenv("CHEAPSHOT_TEST_KEY", "k")
	script, err := loadScript(t.Context(), filepath.Join(ruled, "rules", "ruled.py"))
	if err != nil {
		t.Fatal(err)
	}
	for function, want := range map[string]string{
		"sees_a_key":              "",
		"warns":                   "something is odd",
		"fails":                   "exit status 3",
		"says_more":               "the output is not",
		"says_nothing_of_faults":  "the output is not",
		"says_another_key":        "the output is not",
		"gives_an_empty_sentence": "the output is not",
	} {
		r, err := script.rule(function)
		if err != nil {
			t.Fatal(err)
		}
		faults, err := r.faults(t.Context(), json.RawMessage(`{}`), json.RawMessage(`{}`))
		if want == "" {
			if err != nil || len(faults) > 0 {
				t.Errorf("%s: got %v, %v", function, faults, err)
			}
		} else if !errors.Is(err, ErrRule) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), function) {
			t.Errorf("%s: want an error with %q, got %v", function, want, err)
		}
	}
}

func TestLoad_ARuleIsReadBeforeItIsNeeded(t *testing.T) {
	const rule = "def labels_fit(input, answer):\n    \"\"\"No label is wider than its box.\"\"\"\n    return {'faults': []}\n"
	for name, tt := range map[string]struct{ old, changed, want string }{
		"as it should be":      {"", "", ""},
		"in the other order":   {"input, answer", "answer, input", ""},
		"a function not there": {"labels_fit", "labels_fits", `ruled.py has no function "labels_fit" (it has: labels_fits)`},
		"no docstring":         {`"""No label is wider than its box."""`, "", "labels_fit has no docstring"},
		"other parameters":     {"input, answer", "labels, answer", "labels_fit takes labels, answer: a check gives it input and answer"},
		"one parameter":        {"input, answer", "answer", "labels_fit takes answer: a check"},
		"one more":             {"input, answer", "input, answer, width=1", "labels_fit takes input, answer, width: a check"},
		"a script in error":    {"def", "import no_such_module\ndef", "No module named 'no_such_module'"},
		"a script of no code":  {"def", "deff", "SyntaxError"},
	} {
		dir := filepath.Join(t.TempDir(), "ruled")
		if err := os.CopyFS(dir, os.DirFS(ruled)); err != nil {
			t.Fatal(err)
		}
		settings, _ := os.ReadFile(filepath.Join(dir, "step.yaml"))
		one := strings.Replace(string(settings), "rule: warns", "rule: labels_fit", 1)
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "step.yaml"), []byte(one), 0o600),
			os.WriteFile(filepath.Join(dir, "rules", "ruled.py"), []byte(strings.Replace(rule, tt.old, tt.changed, 1)), 0o600)); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(t.Context(), dir, "strict"); (err == nil) != (tt.want == "") || (err != nil && (!strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), `check "labels fit"`))) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}
}

func TestLoad_RefusesARuleCheck(t *testing.T) {
	const rule = "rule: labels_fit"
	for name, tt := range map[string]struct{ file, old, changed, want string }{
		"a rule beside a test":       {"step.yaml", rule, rule + ", count: 'labels[]', is: 1", "no test of its own"},
		"a rule that writes a field": {"step.yaml", rule, rule + ", write_into: x", "no test of its own"},
		"a rules file not there":     {"workflow.yaml", "ruled.py", "other.py", "other.py: no such file"},
		"no rules named":             {"workflow.yaml", "rules: rules/ruled.py", "decides: x", "rules is missing"},
	} {
		dir := filepath.Join(t.TempDir(), "ruled")
		if err := os.CopyFS(dir, os.DirFS(ruled)); err != nil {
			t.Fatal(err)
		}
		changeFile(t, filepath.Join(dir, tt.file), tt.old, tt.changed)
		if _, err := Load(t.Context(), dir, "strict"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}

	alone := stepFolder(t, map[string]string{"step.yaml": testStep + "  - {name: ripe, on_fail: record, rule: is_ripe}\n"})
	if _, err := Load(t.Context(), alone, "new"); err == nil || !strings.Contains(err.Error(), "this step lies in the folder of none") {
		t.Errorf("a step in no workflow: got %v", err)
	}
}

func TestLoad_RulesLieInTheTopFolder(t *testing.T) {
	const advice = "garden/2-advice"
	dir := changedProject(t, "rules/advice.py", "def advise_input", "from beds import of_bed\n\n\ndef advise_input")
	if _, err := LoadWorkflow(t.Context(), filepath.Join(dir, advice)); err != nil {
		t.Errorf("a file beside the rules is there to import: got %v", err)
	}
	inside := filepath.Join(dir, advice, "rules")
	if err := errors.Join(os.Mkdir(inside, 0o700), os.WriteFile(filepath.Join(inside, "rules.py"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	const want = "2-advice/rules/rules.py: a workflow's folder holds no rules: move the file to rules/NAME.py in "
	if _, err := LoadWorkflow(t.Context(), filepath.Join(dir, advice)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("want %q, got %v", want, err)
	}
	if _, err := Load(t.Context(), filepath.Join(dir, advice, "advise"), ""); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the step alone: want %q, got %v", want, err)
	}
}

func ruleOfScript(t *testing.T, path, text string) (*rule, error) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
	script, err := loadScript(t.Context(), path)
	if err != nil {
		return nil, err
	}
	return script.rule("one")
}

func TestRule_OneThatDoesNotEndIsStopped(t *testing.T) {
	t.Parallel()
	r, err := ruleOfScript(t, filepath.Join(t.TempDir(), "rules.py"), "def one(input, answer):\n    \"\"\"It never ends.\"\"\"\n    while True:\n        pass\n")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = r.faults(t.Context(), json.RawMessage(`{}`), json.RawMessage(`{}`))
	if !errors.Is(err, ErrRule) || !strings.Contains(err.Error(), "rules.py one: no end within 5s") || time.Since(start) > 4*scriptTimeout {
		t.Errorf("after %s got %v", time.Since(start), err)
	}
}

const meanRule = "%s\n\ndef one(input, answer):\n    \"\"\"A mean.\"\"\"\n    return {'faults': [str(%s([1, 3]))]}\n"

// A file named as one of the library's lies in the folder cheapshot is started in, in the script's own, and
// is the script itself.
func TestRule_NoFileStandsInForTheLibrary(t *testing.T) {
	const broken = "raise SystemExit('not the library')\n"
	root := t.TempDir()
	put := func(path, text string) {
		path = filepath.Join(root, path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	put("start/json.py", broken)
	put("rules/statistics.py", broken)
	put("rules/means.py", "import statistics\n\n\ndef mean(numbers):\n    return statistics.mean(numbers)\n")
	t.Chdir(filepath.Join(root, "start"))
	for name, text := range map[string]string{
		"rules/rules.py":      fmt.Sprintf(meanRule, "from statistics import mean", "mean"),
		"rules/other.py":      fmt.Sprintf(meanRule, "from means import mean", "mean"),
		"rules/statistics.py": fmt.Sprintf(meanRule, "import statistics", "statistics.mean"),
	} {
		r, err := ruleOfScript(t, filepath.Join(root, name), text)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got, err := r.faults(t.Context(), json.RawMessage(`{}`), json.RawMessage(`{}`)); err != nil || !slices.Equal(got, []string{"2"}) {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}
