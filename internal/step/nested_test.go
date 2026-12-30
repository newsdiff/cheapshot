package step

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nestedProject copies the project and, into its folder public, the project once more.
func nestedProject(t *testing.T) string {
	t.Helper()
	dir := changedProject(t, "lineup.yaml", "default", "default")
	if err := os.CopyFS(filepath.Join(dir, "public"), os.DirFS(project)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestTest_AProjectInsideAnotherIsItsOwn(t *testing.T) {
	alone, err := testProject(t, project, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := nestedProject(t)
	for _, at := range []string{dir, filepath.Join(dir, "public"), filepath.Join(dir, "public", "garden", "2-advice")} {
		if out, err := testProject(t, at, ""); err != nil || out != alone {
			t.Errorf("%s: got %v\n%s", at, err, out)
		}
	}

	changeFile(t, filepath.Join(dir, "public", "tests", "runs", "advice-first.json"), `"prompt": "advise"`, `"prompt": "look"`)
	if out, err := testProject(t, dir, ""); err != nil || out != alone {
		t.Errorf("a failing run of the project inside: got %v\n%s", err, out)
	}
	if out, err := testProject(t, filepath.Join(dir, "public"), ""); err == nil || !strings.Contains(out, "FAILS whole runs: tests/runs/advice-first.json: ") {
		t.Errorf("in the project inside: got %v\n%s", err, out)
	}

	page := filepath.Join(dir, "public", "garden", "2-advice", "README.md")
	changeFile(t, page, "advice", "tampered")
	before, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	if err := Test(t.Context(), dir, "", true, &said); err != nil {
		t.Errorf("got %v\n%s", err, said.String())
	}
	if after, err := os.ReadFile(page); err != nil || !bytes.Equal(after, before) {
		t.Errorf("a page of the project inside was written: %v", err)
	}

	if err := os.Remove(filepath.Join(dir, "public", "pipeline.yaml")); err != nil {
		t.Fatal(err)
	}
	if out, err := testProject(t, dir, ""); err == nil || strings.Count(out, "FAILS workflow files: public/") != 3 {
		t.Errorf("without a pipeline.yaml of its own the folder is a part of the project, got %v\n%s", err, out)
	}
}

func TestProject_NamesNothingOfAnotherInsideIt(t *testing.T) {
	const want = "does not lie in the same project as "
	dir := nestedProject(t)
	changeFile(t, filepath.Join(dir, "pipeline.yaml"), "- workflow: afterwards/", "- workflow: public/afterwards/")
	if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, want) {
		t.Errorf("a workflow, tested: got %v\n%s", err, out)
	}
	if _, err := Prompts(dir); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a workflow, ranked: got %v", err)
	}

	dir = nestedProject(t)
	changeFile(t, filepath.Join(dir, "garden", "2-advice", "workflow.yaml"), "prompt: advise", "prompt: public/garden/2-advice/advise")
	if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, want) {
		t.Errorf("a prompt, tested: got %v\n%s", err, out)
	}
	if _, err := Prompts(dir); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a prompt, ranked: got %v", err)
	}
}

func TestPrompts_TwoOfOneNameWouldShareTheirTestCases(t *testing.T) {
	dir := changedProject(t, "afterwards/3-second-look/workflow.yaml", "prompt: look", "prompt: advise")
	if _, err := Prompts(dir); err == nil || !strings.Contains(err.Error(), `two prompts are named "advise", and tests/prompts/advise cannot hold the test cases of both`) {
		t.Errorf("got %v", err)
	}
}

func TestLoadLineup_WhatIsTakenOverMayNamePromptsOfItsProject(t *testing.T) {
	const taken = "default: main\nlineups: {main: {extraction: p, judgement: p, NAME: p}}\nprofiles: {p: {model: m, call: claude-command}}\n"
	for name, tt := range map[string]struct {
		pipeline, named, own, want string
	}{
		"a prompt of the other project":              {"[]", "elsewhere", "main: {look: p}", ""},
		"a prompt of both":                           {"[]", "look", "", `another of that name`},
		"the other's prompt, named here":             {"[]", "elsewhere", "more: {extraction: p, judgement: p, elsewhere: p}", `"elsewhere", which is no tier and no prompt of the project`},
		"a file of the same project":                 {"", "look", "", ""},
		"a form of the other project":                {"[]", "elsewhere.new", "main: {read-bed.new: p}", ""},
		"a form of both":                             {"[]", "read-bed.new", "", `another of that name`},
		"the other's form, named here":               {"[]", "elsewhere.new", "more: {extraction: p, judgement: p, elsewhere.new: p}", `"elsewhere.new", which is no tier and no prompt of the project`},
		"a prompt there, a form of it here":          {"", "read-bed", "main: {read-bed.new: p}", ""},
		"a file of the same project, unknown prompt": {"", "elsewhere", "", `"elsewhere", which is no tier and no prompt of the project`},
	} {
		dir := changedProject(t, "lineup.yaml", "default", "default")
		other := filepath.Join(dir, "other")
		put := func(path, text string) error { return os.WriteFile(path, []byte(text), 0o600) }
		err := errors.Join(os.Mkdir(other, 0o700), put(filepath.Join(other, "lineup.yaml"), strings.Replace(taken, "NAME", tt.named, 1)),
			put(filepath.Join(dir, "lineup.yaml"), "from: other/lineup.yaml\nlineups: {"+tt.own+"}\n"))
		if tt.pipeline != "" {
			err = errors.Join(err, put(filepath.Join(other, "pipeline.yaml"), tt.pipeline))
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := LoadLineup(dir, ""); (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}
}

func TestLoadLineup_AFormIsOneOfItsPrompt(t *testing.T) {
	for name, tt := range map[string]struct{ served, want string }{
		"forms":                    {"read-bed.new: big, read-bed.update: small, look.only: big", ""},
		"a form the prompt lacks":  {"read-bed.late: big", `"read-bed.late", which is no tier and no prompt of the project or form of one (it has: advise, look, read-bed, read-bed.new, read-bed.update)`},
		"a form of no prompt":      {"dig.new: big", `"dig.new", which is no tier and no prompt of the project or form of one (it has: advise, look, read-bed)`},
		"a form of a tier":         {"extraction.new: big", `"extraction.new", which is no tier and no prompt`},
		"a prompt without a form":  {"read-bed.: big", `"read-bed.", which is no tier and no prompt`},
		"a form of another prompt": {"advise.new: big", `"advise.new", which is no tier and no prompt`},
	} {
		dir := changedProject(t, "lineup.yaml", "look: big", tt.served)
		if _, err := LoadLineup(dir, ""); (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}

	dir := changedProject(t, "lineup.yaml", "look: big", "read-bed.new: big")
	review := filepath.Join(dir, "afterwards", "3-second-look")
	if err := os.Rename(filepath.Join(review, "look"), filepath.Join(review, "read-bed.new")); err != nil {
		t.Fatal(err)
	}
	changeFile(t, filepath.Join(review, "workflow.yaml"), "prompt: look", "prompt: read-bed.new")
	if _, err := LoadLineup(dir, ""); err == nil || !strings.Contains(err.Error(), `"read-bed.new", which names two of the project's prompts and forms: rename one`) {
		t.Errorf("a name that says two things: got %v", err)
	}
}
