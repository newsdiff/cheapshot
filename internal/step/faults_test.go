package step

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const gardenFaults = `
weights: {heavy: 10, medium: 3, light: 1}
kinds:
  dry-bed-passed-over: {class: heavy, charged_to: [advise], found_by: [key, referee], what: A dry bed is passed over.}
  no-answer: {class: medium, charged_to: all, found_by: [runner], shown_by: {count: call, where: {missing: not_empty}}, what: No answer was kept.}
  plant-doubted: {class: light, charged_to: [advise], found_by: [review], shown_by: {step: read-bed, count: 'plants[state=wilting]', where: {plant: not_empty}}, what: A plant wilts all the same.}
  planted-elsewhere: {class: none, charged_to: nobody, found_by: [review], shown_by: {step: read-bed, count: 'plants[]'}, listed: true, what: The bed was planted by another.}
`

// withFaults copies the project, its one test case with a kind, and gives it the table.
func withFaults(t *testing.T, table string) string {
	t.Helper()
	dir := changedProject(t, "tests/prompts/advise/only/a-dry-bed/case.yaml", "fault:", "kind: dry-bed-passed-over\nfault:")
	path := filepath.Join(dir, FaultsFile)
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(table), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestTest_ReadsTheTableOfFaults(t *testing.T) {
	out, err := testProject(t, withFaults(t, gardenFaults), "")
	if err != nil || !strings.Contains(out, "test cases: 1 of 1\n") || !strings.HasSuffix(out, "table of faults: 1 of 1\nreferee: 0 of 0\n") || strings.Contains(out, "NOTICE") {
		t.Errorf("got %v\n%s", err, out)
	}
	unseen := strings.Replace(gardenFaults, "shown_by: {count: call, where: {missing: not_empty}}, ", "", 1)
	out, err = testProject(t, withFaults(t, unseen), "")
	if err != nil || !strings.Contains(out, "NOTICE scoring/faults.yaml: no shown_by says what on the line of a call shows no-answer, so score counts none of it\n") {
		t.Errorf("a kind that nothing finds: got %v\n%s", err, out)
	}
}

func TestTest_AFaultyTableOfFaultsIsRefusedByWhatIsWrong(t *testing.T) {
	const table = "FAILS table of faults: scoring/faults.yaml: "
	for name, tt := range map[string]struct{ old, changed, want string }{
		"no light weight":            {", light: 1}", "}", table + "weights has one whole number for each of heavy, medium, light"},
		"a light above a medium":     {"light: 1}", "light: 4}", table + "weights: light weighs more than medium"},
		"a weight below 0":           {"light: 1}", "light: -1}", table + "weights: light is below 0"},
		"an unknown key":             {"listed: true", "list: true", "field list not found"},
		"another class":              {"class: heavy", "class: grave", `kind dry-bed-passed-over: class must be heavy, medium, light or none, not "grave"`},
		"a weight for nobody":        {"class: none", "class: light", "kind planted-elsewhere: class none goes with charged_to nobody"},
		"a prompt that is not there": {"charged_to: [advise], found_by: [key", "charged_to: [advice], found_by: [key", `kind dry-bed-passed-over: charged_to: "advice" is no prompt of the project (its prompts: read-bed, advise, look)`},
		"one prompt without a list":  {"charged_to: all", "charged_to: advise", "kind no-answer: charged_to is all, nobody or a list of prompts, not advise"},
		"nobody finds it":            {"found_by: [runner]", "found_by: []", "kind no-answer: found_by is missing or empty"},
		"an unknown finder":          {"[key, referee]", "[key, reader]", `found_by lists each of runner, key, review, referee at most once, not "reader"`},
		"no sentence":                {"what: No answer was kept.", "what: ''", "kind no-answer: what is missing or empty"},
		"a form of no referee":       {"found_by: [runner]", "found_by: [runner], form: missed", "kind no-answer: form is of the prompt of a referee"},
		"listed with a weight":       {"found_by: [runner]", "found_by: [runner], listed: true", "kind no-answer: listed goes with charged_to nobody"},
		"a review that shows none":   {"shown_by: {step: read-bed, count: 'plants[]'}, ", "", "kind planted-elsewhere: shown_by is missing"},
		"shown to a key":             {"found_by: [runner]", "found_by: [key]", "kind no-answer: shown_by goes with one of runner and review in found_by"},
		"a step for the runner":      {"shown_by: {count: call", "shown_by: {step: look, count: call", "kind no-answer: shown_by: runner reads the line of a call"},
		"a review for all":           {"class: light, charged_to: [advise]", "class: light, charged_to: all", "kind plant-doubted: charged_to must be one prompt, or nobody"},
		"a step that is not there":   {"step: read-bed, count: 'plants[state", "step: read-beds, count: 'plants[state", `kind plant-doubted: shown_by: step: "read-beds" is no prompt`},
		"a path not in the answer":   {"plants[state=wilting]", "shrubs[]", `kind plant-doubted: shown_by: shrubs[]: the answer has no "shrubs" there`},
		"a filter not in the answer": {"state=wilting", "mood=wilting", `the answer has no "mood" there`},
		"a field of where":           {"{plant: not_empty}", "{shrub: not_empty}", `kind plant-doubted: shown_by: where: "shrub" is not a field of the item checked`},
		"a path into the input":      {"{plant: not_empty}", "{plant: {in: 'input.names[]'}}", "where: input.names[]: it reads what was answered, not the input"},
		"what is no object":          {"plants[state=wilting]", "plants[].state", "it counts objects, and these are of type string"},
		"not on the line of a call":  {"{missing: not_empty}", "{lost: not_empty}", `kind no-answer: shown_by: where: "lost" is not a field`},
		"a key that finds none":      {"[key, referee]", "[referee]", "a-dry-bed: case.yaml: kind dry-bed-passed-over is not one a key finds"},
		"a kind of another prompt":   {"charged_to: [advise], found_by: [key", "charged_to: [look], found_by: [key", "a-dry-bed: case.yaml: kind dry-bed-passed-over is not charged to advise"},
		"a kind the table lacks":     {"dry-bed-passed-over", "wet-bed-passed-over", "a-dry-bed: case.yaml: kind dry-bed-passed-over is not in scoring/faults.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(gardenFaults, tt.old) {
				t.Fatalf("the table has no %q", tt.old)
			}
			dir := withFaults(t, strings.Replace(gardenFaults, tt.old, tt.changed, 1))
			out, err := testProject(t, dir, filepath.Join(dir, "garden", "2-advice"))
			if err == nil || !strings.Contains(out, tt.want) || strings.Count(out, "FAILS ") != 1 {
				t.Errorf("want one failure with %q, got %v\n%s", tt.want, err, out)
			}
		})
	}

	dir := withFaults(t, gardenFaults)
	changeFile(t, filepath.Join(dir, "tests", "prompts", "advise", "only", "a-dry-bed", "case.yaml"), "kind: dry-bed-passed-over\n", "")
	if out, err := testProject(t, dir, filepath.Join(dir, "garden", "2-advice")); err == nil || !strings.Contains(out, "a-dry-bed: case.yaml: kind is missing") {
		t.Errorf("a case with a key and no kind: got %v\n%s", err, out)
	}
}

func TestFaultKind_FindsWhereTheFaultStands(t *testing.T) {
	table, err := LoadFaults(withFaults(t, gardenFaults))
	if err != nil {
		t.Fatal(err)
	}
	kinds := make(map[string]*FaultKind)
	for _, k := range table.Kinds {
		kinds[k.Name] = k
	}
	const answer = `{"plants":[{"plant":"beans","state":"growing","first_words":"","last_words":"","quote":""},{"plant":"leeks","state":"wilting","first_words":"","last_words":"","quote":"x"}]}`
	found, err := kinds["plant-doubted"].InAnswer("read-bed", json.RawMessage(answer))
	if err != nil || len(found) != 1 || found[0].Item != "plants[1]" || !strings.Contains(found[0].Evidence, `"plant":"leeks"`) {
		t.Errorf("got %+v, %v", found, err)
	}
	if found, err := kinds["plant-doubted"].InAnswer("advise", json.RawMessage(`{"advice":""}`)); err != nil || found != nil {
		t.Errorf("the answer of another prompt: got %+v, %v", found, err)
	}
	if _, err := kinds["plant-doubted"].InAnswer("read-bed", json.RawMessage(`{"plants":["Quillhaven"]}`)); err == nil || strings.Contains(err.Error(), "Quillhaven") {
		t.Errorf("an answer of another shape should be refused without a word of it, got %v", err)
	}
	found, err = kinds["no-answer"].OnCall(json.RawMessage(`{"step":"look","error":"too late","missing":"late"}`))
	if err != nil || len(found) != 1 || found[0] != (ShownFault{"", "late"}) {
		t.Errorf("got %+v, %v", found, err)
	}
}
