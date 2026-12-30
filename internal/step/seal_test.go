package step

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sentNames = `["the fruit was given","one at least"]` // of the form update

var (
	printNew    = Fingerprint("Rules.\n\nFirst time.", testShape, "Again.", `["the fruit was given"]`)
	printUpdate = Fingerprint("Rules.", testShape, "Again.", sentNames)
	goodSeal    = "version: 1\nforms:\n    new: " + printNew + "\n    update: " + printUpdate + "\n"
)

func TestSeal_WritesAFileOfItsOwn(t *testing.T) {
	for name, before := range map[string]string{
		"never sealed":                        "",
		"sealed already":                      goodSeal,
		"a form added under the same version": "version: 1\nforms: {new: " + printNew + "}",
		"a form taken out of the step":        goodSeal + "    old: abc\n",
		"an older version of another text":    "version: 1\nforms: {new: abc, old: def}",
	} {
		settings, want := testStep, goodSeal
		if strings.HasPrefix(name, "an older") {
			settings = strings.Replace(testStep, "version: 1", "version: 2", 1)
			want = strings.Replace(goodSeal, "version: 1", "version: 2", 1)
		}
		dir := stepFolder(t, map[string]string{"step.yaml": settings, "sealed.yaml": before})
		if _, err := Seal(t.Context(), dir); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "sealed.yaml")); string(got) != "# Written by cheapshot seal, never by hand.\n"+want {
			t.Errorf("%s: got\n%s", name, got)
		}
		if info, err := os.Stat(filepath.Join(dir, "sealed.yaml")); before == "" && (err != nil || info.Mode().Perm()&0o044 != 0o044) {
			t.Errorf("%s: the seal is for every reader of the project, got %v, %v", name, info, err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "step.yaml")); string(got) != settings {
			t.Errorf("%s: step.yaml was changed to\n%s", name, got)
		}
		if s, err := Load(t.Context(), dir, "new"); err != nil || !s.IsSealed {
			t.Errorf("%s: the sealed step should load as sealed, got %v", name, err)
		}
	}
}

func TestSeal_Refusals(t *testing.T) {
	for name, tt := range map[string]struct{ version, sealed, want string }{
		"a change under the same version": {"version: 1", "version: 1\nforms: {new: abc}", "form new: a text, the answer's description or a check's name changed: raise the version"},
		"a lower version":                 {"version: 1", "version: 2\nforms: {new: abc}", "the seal is of version 2: the version cannot go down"},
		"no version":                      {"", "", "step.yaml: version is missing"},
		"a seal without a version":        {"version: 1", "forms: {new: abc}", "sealed.yaml: version is missing"},
	} {
		dir := stepFolder(t, map[string]string{"step.yaml": strings.Replace(testStep, "version: 1", tt.version, 1), "sealed.yaml": tt.sealed})
		if _, err := Seal(t.Context(), dir); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "sealed.yaml")); string(got) != tt.sealed {
			t.Errorf("%s: the seal was changed to\n%s", name, got)
		}
	}
}

func TestLoad_ComparesTheSeal(t *testing.T) {
	for name, tt := range map[string]struct{ sealed, newFile, want string }{
		"sealed":             {goodSeal, "First time.\n\n", ""},
		"never sealed":       {"", "First time.", ""},
		"a changed text":     {goodSeal, "First time!", "form new: a text, the answer's description or a check's name is not the one sealed as version 1"},
		"another version":    {strings.Replace(goodSeal, "version: 1", "version: 2", 1), "First time.", "the seal is of version 2 and step.yaml of version 1"},
		"a version below 1":  {strings.Replace(goodSeal, "version: 1", "version: 0", 1), "First time.", "below 1"},
		"a form not sealed":  {"version: 1\nforms: {new: " + printNew + "}", "First time.", "form update is not sealed"},
		"an unknown form":    {goodSeal + "    old: abc\n", "First time.", `no form "old"`},
		"an unknown key":     {goodSeal + "by: me\n", "First time.", "by"},
		"a file cut to none": {"\n", "First time.", "sealed.yaml"},
	} {
		dir := stepFolder(t, map[string]string{"sealed.yaml": tt.sealed, "new.md": tt.newFile})
		s, err := Load(t.Context(), dir, "new")
		if tt.want != "" {
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
			}
			continue
		}
		if err != nil || s.IsSealed != (tt.sealed != "") {
			t.Errorf("%s: got %+v, %v", name, s, err)
		}
	}
}

func TestSeal_CoversEveryTextOfTheStep(t *testing.T) {
	settings := testStep + "sealed_with: [words.md]\n"
	for file, changed := range map[string]string{
		"out.json": strings.Replace(testShape, `"type":"array"`, `"type":"array","description":"ripe"`, 1),
		"retry.md": "Once more.",
		"words.md": "Too ripe.\n",
	} {
		dir := stepFolder(t, map[string]string{"step.yaml": settings, "words.md": "Unripe.\n"})
		if _, err := Seal(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), "sealed as version 1") {
			t.Errorf("%s: a step with it changed should be refused, got %v", file, err)
		}
		if _, err := Seal(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "raise the version") {
			t.Errorf("%s: sealing it again under the same version should be refused, got %v", file, err)
		}
		changeFile(t, filepath.Join(dir, "step.yaml"), "version: 1", "version: 2")
		if version, err := Seal(t.Context(), dir); err != nil || version != 2 {
			t.Errorf("%s: a version above should be sealed, got %d, %v", file, version, err)
		}
	}
}

func TestSeal_WithoutARetryThereIsNoTextInIt(t *testing.T) {
	const neverBack, once = "retry: {times: 0}", "retry: {text: retry.md, times: 1}"
	dir := stepFolder(t, map[string]string{"step.yaml": strings.Replace(testStep, once, neverBack, 1), "retry.md": ""})
	if _, err := Seal(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	want := "# Written by cheapshot seal, never by hand.\nversion: 1\nforms:\n    new: " +
		Fingerprint("Rules.\n\nFirst time.", testShape) + "\n    update: " + Fingerprint("Rules.", testShape) + "\n"
	if got, _ := os.ReadFile(filepath.Join(dir, "sealed.yaml")); string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if s, err := Load(t.Context(), dir, "new"); err != nil || !s.IsSealed {
		t.Errorf("got %v", err)
	}

	changeFile(t, filepath.Join(dir, "step.yaml"), neverBack, once)
	if err := os.WriteFile(filepath.Join(dir, "retry.md"), []byte("Again."), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), "sealed as version 1") {
		t.Errorf("a retry that is added should need a new version, got %v", err)
	}
}

func TestSeal_OfAStepWithFilesOfWords(t *testing.T) {
	const never = "retry: {times: 0}\n"
	for name, tt := range map[string]struct{ retry, more, want string }{
		"none, and a retry":     {"", "", Fingerprint("Rules.", testShape, "Again.", sentNames)},
		"none, and no retry":    {never, "", Fingerprint("Rules.", testShape)},
		"two, and a retry":      {"", "sealed_with: [words.md, sub/more.md]\n", Fingerprint("Rules.", testShape, "Again.", sentNames, "Unripe.\n", "Again.")},
		"one, and no retry":     {never, "sealed_with: [sub/more.md]\n", Fingerprint("Rules.", testShape, "", "Again.")},
		"one the cases rest on": {"", "cases_rest_on: [words.md]\n", Fingerprint("Rules.", testShape, "Again.", sentNames)},
	} {
		settings := testStep + tt.more
		if tt.retry != "" {
			settings = strings.Replace(settings, "retry: {text: retry.md, times: 1}\n", tt.retry, 1)
		}
		s, err := Load(t.Context(), stepFolder(t, map[string]string{"step.yaml": settings, "words.md": "Unripe.\n", "sub/more.md": "Again."}), "update")
		if err != nil || s.Fingerprint() != tt.want {
			t.Errorf("%s: got %+v, %v", name, s, err)
		}
	}
}

func TestSeal_CoversTheNamesOfChecksThatARetrySends(t *testing.T) {
	const once, never = "retry: {text: retry.md, times: 1}", "retry: {times: 0}"
	const byRule = "  - {name: ripe, on_fail: retry, rule: is_ripe}\n"
	for name, tt := range map[string]struct {
		retry, old string
		isBroken   bool
	}{
		"one that is sent back":           {once, "the fruit was given", true},
		"one of another form":             {once, "one at least", false},
		"one that is recorded":            {once, "two at most", false},
		"one by a rule":                   {once, "ripe, on_fail", false},
		"one that would be, but no retry": {never, "the fruit was given", false},
	} {
		dir := stepFolder(t, map[string]string{
			"step.yaml":     strings.Replace(testStep, once, tt.retry, 1) + byRule,
			"workflow.yaml": "rules: rules/weigh.py", "rules/weigh.py": "def is_ripe(input, answer):\n    \"\"\"The fruit is ripe.\"\"\"\n    return {'faults': []}\n",
		})
		if _, err := Seal(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		changeFile(t, filepath.Join(dir, "step.yaml"), "name: "+tt.old, "name: now "+tt.old)
		forms, err := loadDraft(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := readSeal(dir)
		if err != nil || (sealed.Forms["new"] != forms["new"].Fingerprint()) != tt.isBroken {
			t.Errorf("%s: the seal of form new should be broken: %t, got %v", name, tt.isBroken, err)
		}
		if !tt.isBroken {
			continue
		}
		if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), "sealed as version 1: raise the version") {
			t.Errorf("%s: the step should be refused, got %v", name, err)
		}
		if _, err := Seal(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "raise the version") {
			t.Errorf("%s: sealing it again under the same version should be refused, got %v", name, err)
		}
	}
}
