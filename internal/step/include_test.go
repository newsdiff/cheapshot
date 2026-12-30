package step

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInclude_StandsInThePlaceOfItsLine(t *testing.T) {
	for name, tt := range map[string]struct{ rules, block, want string }{
		"between two lines":         {"Rules.\n{{include sub/block.md}}\nEnd.\n", "One.\n\nTwo.\n\n", "Rules.\nOne.\n\nTwo.\nEnd."},
		"the whole file":            {"{{include sub/block.md}}\n", "One.\n", "One."},
		"twice":                     {"{{include sub/block.md}}\n\n{{include sub/block.md}}", "One.", "One.\n\nOne."},
		"line ends of another kind": {"Rules.\r\n{{include sub/block.md}}\r\nEnd.", "One.\r\n", "Rules.\r\nOne.\nEnd."},
		"a word that only looks so": {"{{included}} and {{ fruit }}", "", "{{included}} and {{ fruit }}"},
	} {
		dir := stepFolder(t, map[string]string{"rules.md": tt.rules, "sub/block.md": tt.block})
		s, err := Load(t.Context(), dir, "update")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if prompt, _ := s.Texts([]byte(`{"fruits":[]}`)); prompt != tt.want {
			t.Errorf("%s: got %q, want %q", name, prompt, tt.want)
		}
	}

	s, err := Load(t.Context(), stepFolder(t, map[string]string{"retry.md": "{{include sub/block.md}}", "sub/block.md": "Look again."}), "update")
	if err != nil {
		t.Fatal(err)
	}
	if prompt, _ := s.RetryTexts([]byte(`{"fruits":[]}`), nil, "{}"); prompt != "Rules.\n\nLook again." {
		t.Errorf("in the retry text: got %q", prompt)
	}
}

func TestInclude_Refusals(t *testing.T) {
	const alone = "rules.md, line 2: {{include FILE}} must be the whole line"
	for name, tt := range map[string]struct{ line, block, want string }{
		"a missing file":         {"{{include none.md}}", "", "rules.md, line 2: {{include none.md}}: open "},
		"one that includes":      {"{{include block.md}}", "A.\n{{include new.md}}\n", "{{include block.md}}: the file has an {{include}} itself"},
		"itself":                 {"{{include rules.md}}", "", "{{include rules.md}}: the file has an {{include}} itself"},
		"out of the folder":      {"{{include ../out.md}}", "", "{{include ../out.md}}: \"../out.md\" is no path of a project file: it leads out of "},
		"a way round":            {"{{include sub/../block.md}}", "", "write block.md, the name of a file in the same folder"},
		"words before it":        {"See {{include block.md}}", "A.", alone},
		"words after it":         {"{{include block.md}}.", "A.", alone},
		"a space before it":      {" {{include block.md}}", "A.", alone},
		"two on a line":          {"{{include block.md}}{{include block.md}}", "A.", alone},
		"spaces inside":          {"{{ include block.md }}", "A.", alone},
		"no file":                {"{{include}}", "A.", alone},
		"one that is not closed": {"{{include block.md", "A.", alone},
	} {
		dir := stepFolder(t, map[string]string{"rules.md": "Rules.\n" + tt.line + "\n", "block.md": tt.block, "../out.md": "Out."})
		if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
}

func TestInclude_ReachesIntoAProjectInsideAndNotOutOfIt(t *testing.T) {
	dir := nestedProject(t)
	advise := filepath.Join("garden", "2-advice", "advise")
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("public/shared/block.md", "Of the project inside.")
	put("shared/block.md", "Of the project around it.")
	put(filepath.Join(advise, "prompt.md"), "{{include public/shared/block.md}}")
	s, err := Load(t.Context(), filepath.Join(dir, advise), "")
	if err != nil || s.prompt != "Of the project inside." {
		t.Errorf("got %+v, %v", s, err)
	}
	put(filepath.Join("public", advise, "prompt.md"), "{{include ../../../../shared/block.md}}")
	if _, err := Load(t.Context(), filepath.Join(dir, "public", advise), ""); err == nil || !strings.Contains(err.Error(), "it leads out of "+filepath.Join(dir, "public")) {
		t.Errorf("got %v", err)
	}
}

func TestInclude_IsSealedAndReadByARefereeAsTheModelGotIt(t *testing.T) {
	dir := refereed(t)
	advise := filepath.Join(dir, "garden", "2-advice", "advise")
	shared := filepath.Join(dir, "shared", "tone.md")
	if err := os.WriteFile(shared, []byte("Be brief.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(advise, "prompt.md"), []byte("Say what to do.\n{{include shared/tone.md}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Seal(t.Context(), advise); err != nil {
		t.Fatal(err)
	}
	if out, err := testProject(t, dir, ""); err != nil {
		t.Fatalf("got %v\n%s", err, out)
	}

	r := loadedReferee(t, dir)
	s, err := r.Form(t.Context(), "advise", "only")
	if err != nil {
		t.Fatal(err)
	}
	given, err := r.Given(s, json.RawMessage(`{"sheet":"","gone":[]}`), json.RawMessage(`{"advice":"Dig."}`))
	if err != nil || !strings.HasPrefix(string(given), `{"instructions":"Say what to do.\nBe brief.",`) {
		t.Errorf("got %s, %v", given, err)
	}

	changeFile(t, shared, "brief", "kind")
	if out, err := testProject(t, dir, ""); err == nil || !strings.Contains(out, "form only: a text, the answer's description or a check's name is not the one sealed as version 1: raise the version") {
		t.Errorf("got %v\n%s", err, out)
	}
	if _, err := Seal(t.Context(), advise); err == nil || !strings.Contains(err.Error(), "raise the version") {
		t.Errorf("got %v", err)
	}
	if now, err := loadDraft(t.Context(), advise); err != nil || now["only"].Fingerprint() == s.Fingerprint() {
		t.Errorf("the fingerprint should be another, got %v", err)
	}
}
