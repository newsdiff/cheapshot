package step

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	example      = "../../examples/delivery-note"
	exampleCases = example + "/tests/prompts/delivery-note"
)

// examplePack copies the example's cases with one text of one file changed.
func examplePack(t *testing.T, file, old, changed string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(exampleCases)); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil || !strings.Contains(string(text), old) {
		t.Fatalf("%s should hold %q: %v", file, old, err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(strings.Replace(string(text), old, changed, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadPacks_Example(t *testing.T) {
	packs, err := LoadPacks(t.Context(), example, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) != 1 || packs[0].Step.Form != "new" || len(packs[0].Cases) != 2 || packs[0].Cases[1].Name != "line-not-named" {
		t.Fatalf("got %+v", packs)
	}
	if packs, err = LoadPacks(t.Context(), example, "", "new", "line-not-named"); err != nil || len(packs[0].Cases) != 1 {
		t.Errorf("one case: got %+v, %v", packs, err)
	}
}

func TestLoadPacks_Refusals(t *testing.T) {
	const file = "new/line-not-named/case.yaml"
	for want, change := range map[string][3]string{
		"field note not found":                                 {file, "fault: >", "note: x\nfault: >"},
		"language is missing":                                  {file, "language: en", ""},
		`of step "other", not of`:                              {file, "step: delivery-note", "step: other"},
		"do not name the folder":                               {file, "form: new", "form: old"},
		`case "another" do not name`:                           {file, "case: line-not-named", "case: another"},
		"data must be real or invented":                        {file, "data: invented", "data: fake"},
		"no-input.json":                                        {file, "input: input.json", "input: no-input.json"},
		"row 1 has no name":                                    {file, "name: the chairs are damaged", "name: ''"},
		`the chairs are damaged": unknown key`:                 {file, "is: 1", "is: 1\n    on_fail: retry"},
		`expect: "the chairs are damaged": unknown key "form"`: {file, "is: 1", "is: 1\n    form: new"},
		`the answer has no "size"`:                             {file, "state=damaged", "size=damaged"},
		"line-not-named: input.json: the input": {
			"new/line-not-named/input.json", `"note"`, `"remark"`,
		},
	} {
		if _, err := LoadPacks(t.Context(), example, examplePack(t, change[0], change[1], change[2]), "", ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}

	dir := examplePack(t, file, "expect:", "expect:")
	text, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(string(text), "expect:")
	if err := os.WriteFile(filepath.Join(dir, file), []byte(head+"expect: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPacks(t.Context(), example, dir, "", ""); err == nil || !strings.Contains(err.Error(), "expect is missing or empty") {
		t.Errorf("a case without a key: got %v", err)
	}

	dir = examplePack(t, file, "form: new", "form: old")
	if err := os.Rename(filepath.Join(dir, "new"), filepath.Join(dir, "old")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPacks(t.Context(), example, dir, "", ""); err == nil || !strings.Contains(err.Error(), `no form "old"`) {
		t.Errorf("a form the step does not have: got %v", err)
	}
	dir = examplePack(t, file, "is: 1", "is: 1")
	if err := os.Mkdir(filepath.Join(dir, "new", "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPacks(t.Context(), example, dir, "", ""); err == nil || !strings.Contains(err.Error(), filepath.Join("empty", "case.yaml")) {
		t.Errorf("a folder without a case: got %v", err)
	}
	if _, err := LoadPacks(t.Context(), example, "", "", "no-such-case"); err == nil || !strings.Contains(err.Error(), "no such case") {
		t.Errorf("got %v", err)
	}
}

func TestLoadPacks_AKindAndARealCaseWithoutAKey(t *testing.T) {
	const file = "new/line-not-named/case.yaml"
	load := func(old, changed string) error {
		_, err := LoadPacks(t.Context(), example, examplePack(t, file, old, changed), "", "")
		return err
	}
	if err := load("fault: >", "kind: a-thing-missed\nfault: >"); err != nil {
		t.Errorf("a kind: got %v", err)
	}
	for want, line := range map[string]string{
		"kind must be one name of letters": "kind: a thing missed",
		"field sort not found":             "kind: a-thing-missed\nsort: x",
	} {
		if err := load("fault: >", line+"\nfault: >"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}

	text, err := os.ReadFile(filepath.Join(exampleCases, file))
	if err != nil {
		t.Fatal(err)
	}
	_, key, _ := strings.Cut(string(text), "input: input.json\n")
	if err := load("data: invented\nlanguage: en\ninput: input.json\n"+key, "data: real\nlanguage: en\ninput: input.json\n"); err != nil {
		t.Errorf("a real case without a key: got %v", err)
	}
	if err := load(key, ""); err == nil || !strings.Contains(err.Error(), "fault is missing") {
		t.Errorf("an invented case without a key: got %v", err)
	}
}

func TestLoadPacks_PassesOverHiddenFolders(t *testing.T) {
	dir := examplePack(t, "new/line-not-named/case.yaml", "is: 1", "is: 1")
	for _, hidden := range []string{".git", "new/.cache"} {
		if err := os.Mkdir(filepath.Join(dir, hidden), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if packs, err := LoadPacks(t.Context(), example, dir, "", ""); err != nil || len(packs) != 1 || len(packs[0].Cases) != 2 {
		t.Errorf("got %+v, %v", packs, err)
	}
}

func TestPack_FingerprintFollowsEveryFile(t *testing.T) {
	seen := make(map[string]bool)
	for _, change := range [][3]string{
		{"new/line-not-named/case.yaml", "is: 1", "is: 1"},
		{"new/line-not-named/case.yaml", "is: 1", "is: 2"},
		{"new/line-not-named/input.json", "cracked", "broken"},
	} {
		packs, err := LoadPacks(t.Context(), example, examplePack(t, change[0], change[1], change[2]), "", "")
		if err != nil {
			t.Fatal(err)
		}
		seen[packs[0].Fingerprint] = true
	}
	if len(seen) != 3 {
		t.Errorf("want three fingerprints, got %v", seen)
	}
}

func TestCase_Holds(t *testing.T) {
	packs, err := LoadPacks(t.Context(), example, "", "", "line-not-named")
	if err != nil {
		t.Fatal(err)
	}
	c := packs[0].Cases[0]
	const right = `{"lines":[{"order_line":"o1","state":"damaged","remark":"leg","first_words":"One of","last_words":"it aside"},` +
		`{"order_line":"o2","state":"complete","remark":"","first_words":"","last_words":""}]}`
	for text, want := range map[string][]bool{
		right: {true, true},
		strings.Replace(right, `"complete"`, `"short"`, 1): {true, false},
		"": {false, false},
	} {
		if got := c.Holds(text); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", text, got, want)
		}
	}
}
