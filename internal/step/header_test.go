package step

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const header = "---\nname: tone\ndescription: >\n  Use it: always.\n---\n"

func TestHeader_IsNoTextForTheModel(t *testing.T) {
	const rule = "---\n\nBe brief: say it once.\n\n---\n\nEnd."
	for name, tt := range map[string]struct{ text, want string }{
		"a header":                         {header + "\n# Tone\n\nBe brief.\n", "# Tone\n\nBe brief."},
		"no empty line under it":           {header + "Be brief.", "Be brief."},
		"line ends of another kind":        {strings.ReplaceAll(header+"\nBe brief.\n\nEnd.\n", "\n", "\r\n"), "Be brief.\r\n\r\nEnd."},
		"blanks after the hyphens":         {"--- \nname: tone\n---\t\nBe brief.", "Be brief."},
		"a rule further down":              {header + "Be brief.\n\n---\n\nEnd.", "Be brief.\n\n---\n\nEnd."},
		"a horizontal rule at the top":     {rule, rule},
		"a rule right above a sentence":    {"---\nBe brief: say it once.\n---\nEnd.", "---\nBe brief: say it once.\n---\nEnd."},
		"a horizontal rule and no other":   {"---\n\nBe brief.", "---\n\nBe brief."},
		"more hyphens":                     {"----\nname: tone\n----\nEnd.", "----\nname: tone\n----\nEnd."},
		"a header that is not at the top":  {"\n" + header + "End.", "\n" + header + "End."},
		"no header, kept as it is written": {" Be  brief.\t\r\n\n\nname: tone\n--- \n", " Be  brief.\t\r\n\n\nname: tone\n--- "},
	} {
		listed := stepFolder(t, map[string]string{"rules.md": tt.text})
		included := stepFolder(t, map[string]string{"rules.md": "{{include sub/tone.md}}", "sub/tone.md": tt.text})
		for way, dir := range map[string]string{"listed": listed, "included": included} {
			s, err := Load(t.Context(), dir, "new")
			if err != nil {
				t.Errorf("%s, %s: %v", name, way, err)
				continue
			}
			if prompt, _ := s.Texts([]byte(`{"fruits":[]}`)); prompt != tt.want+"\n\nFirst time." {
				t.Errorf("%s, %s: got %q, want %q", name, way, prompt, tt.want)
			}
		}
	}

	s, err := Load(t.Context(), stepFolder(t, map[string]string{"retry.md": header + "Look again."}), "update")
	if err != nil {
		t.Fatal(err)
	}
	if prompt, _ := s.RetryTexts([]byte(`{"fruits":[]}`), nil, "{}"); prompt != "Rules.\n\nLook again." {
		t.Errorf("in the retry text: got %q", prompt)
	}
}

func TestHeader_Refusals(t *testing.T) {
	const hint = "if the first line is a horizontal rule, put an empty line under it"
	for name, tt := range map[string]struct{ text, want string }{
		"no closing line": {"---\nname: tone\n\nBe brief.\n", "the header block has no closing line ---; " + hint},
		"no YAML":         {"---\nNote: be brief.\n\nSay it once.\n\n---\nEnd.", "the header block is no YAML of keys and values: "},
	} {
		for way, files := range map[string]map[string]string{
			"listed":   {"rules.md": tt.text},
			"included": {"rules.md": "{{include tone.md}}", "tone.md": tt.text},
		} {
			_, err := Load(t.Context(), stepFolder(t, files), "new")
			if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.HasSuffix(err.Error(), hint) {
				t.Errorf("%s, %s: want an error with %q, got %v", name, way, tt.want, err)
			}
		}
	}

	dir := stepFolder(t, map[string]string{"rules.md": header + "\nRules.\n{{include none.md}}"})
	if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), "rules.md, line 8: ") {
		t.Errorf("a line is counted from the top of the file, got %v", err)
	}
}

func TestHeader_IsUnderNoSeal(t *testing.T) {
	dir := stepFolder(t, map[string]string{"rules.md": header + "\n{{include tone.md}}", "tone.md": header + "\nBe brief."})
	if _, err := Seal(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	sealed, err := Load(t.Context(), dir, "new")
	if err != nil || !sealed.IsSealed {
		t.Fatalf("got %+v, %v", sealed, err)
	}
	for _, file := range []string{"rules.md", "tone.md"} {
		changeFile(t, filepath.Join(dir, file), "Use it: always.", "Another use.\nversion: 2")
	}
	if s, err := Load(t.Context(), dir, "new"); err != nil || !s.IsSealed || s.Fingerprint() != sealed.Fingerprint() {
		t.Errorf("a changed header should leave the seal whole, got %v", err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "sealed.yaml"))
	if _, err := Seal(t.Context(), dir); err != nil {
		t.Errorf("sealing again under the same version: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "sealed.yaml")); !bytes.Equal(after, before) {
		t.Errorf("the seal was changed to\n%s", after)
	}

	changeFile(t, filepath.Join(dir, "tone.md"), "Be brief", "Be kind")
	if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), "is not the one sealed as version 1") {
		t.Errorf("a changed text should break the seal, got %v", err)
	}
}
