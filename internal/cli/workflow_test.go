package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCall_AWorkflowOnALineup(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body.Model)
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"is_sound\":true}"}}]}`)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	lineup := writeFile(t, `
default: main
lineups:
  main:  {extraction: small, judgement: small}
  spare: {extraction: far, judgement: big}
  mixed: {extraction: small, judgement: small, look: big}
  parts: {extraction: small, judgement: small, read-bed.update: far, read-bed.new: big}
profiles:
  small: {maker: a, runs: maker, model: m-small, call: openai-compatible, connection: my-server}
  big:   {maker: a, runs: maker, model: m-big, call: openai-compatible, connection: my-server}
  far:   {maker: b, runs: maker, model: m-far, call: openai-compatible, connection: my-server}
makers: {a: {country: xx}, b: {country: yy}}
raw_articles: {refuse: [{maker_country: yy, runs: [maker]}]}
`)
	project := t.TempDir()
	if err := os.CopyFS(project, os.DirFS("../step/testdata/project")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	in, out := writeFile(t, `{"beds":[],"advice":"Dig."}`), filepath.Join(t.TempDir(), "out.json")
	run := func(args ...string) error {
		_, err := runCommand(t, NewCallCmd(), append([]string{"--lineup", lineup, "-i", in, "-o", out}, args...)...)
		return err
	}

	workTree := t.TempDir()
	if err := os.Mkdir(filepath.Join(workTree, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	store := t.TempDir()
	look := []string{"--workflow", "afterwards/3-second-look", "--store", store}
	garden := []string{"--chain", "garden", "--store", store}
	for want, args := range map[string][]string{
		"need --store and -o":       look[:2],
		"-o, each with a path":      append(look, "-o", "-"),
		"--draw does not go":        append(look, "--draw", "2"),
		"--data must be":            append(look, "--data", "both"),
		`has no line-up "other"`:    append(look, "--use", "other"),
		"[profile use]":             {"--profile", "small", "--use", "spare"},
		"--form does not go":        append(look, "--form", "new"),
		"[tier step workflow chain": append(look, "--chain", "garden"),
		"git work tree":             append(look, "--store", workTree),
		"--output: ":                append(look, "-o", filepath.Join(workTree, "out.json")),
		`has no chain "yard"`:       {"--chain", "yard", "--store", store},
		`profile "far" is refused`:  append(garden, "--use", "spare"), // real data, and the first workflow reads raw notes
		`profile "far" is refused:`: append(garden, "--use", "parts"), // for one form alone
		`"last_sheet" is missing`:   garden,
	} {
		if err := run(args...); err == nil || !strings.Contains(err.Error(), want) || asked != nil {
			t.Errorf("%v: want a refusal with %q and no call, got %v after %v", args, want, err, asked)
		}
	}

	said := writeFile(t, "")
	stderr := os.Stderr
	os.Stderr, _ = os.OpenFile(said, os.O_WRONLY, 0)
	err := run(append(look, "--use", "spare", "--concurrency", "3", "--timeout", "7s")...)
	os.Stderr = stderr
	if text, _ := os.ReadFile(said); err != nil || !strings.Contains(string(text), "model=m-big, calls=1, concurrency=3, timeout=7s") {
		t.Fatalf("got %v and\n%s", err, text)
	}
	if err := run(append(look, "--use", "mixed", "--data", "invented")...); err != nil || strings.Join(asked, " ") != "m-big" {
		t.Errorf("a prompt's own profile, whose answer is stored: got %v, and the models %v", err, asked)
	}
	if record, err := os.ReadFile(strings.TrimSuffix(out, ".json") + ".run.json"); err != nil || !strings.Contains(string(record), `"lineup": "mixed"`) || !strings.Contains(string(record), `"profile": "big"`) {
		t.Errorf("got %s, %v", record, err)
	}

	// The project's own line-up file is found without being named.
	text, err := os.ReadFile(lineup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("lineup.yaml", text, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewCallCmd(), append(look, "-i", in, "-o", out)...); err != nil || strings.Join(asked, " ") != "m-big m-small" {
		t.Errorf("got %v, and the models %v", err, asked)
	}
	misspelt := writeFile(t, strings.Replace(string(text), "look: big", "lock: big", 1))
	if err := run(append(garden, "--lineup", misspelt)...); err == nil || !strings.Contains(err.Error(), `a line-up gives a profile to "lock", which is no tier and no prompt of the project or form of one (it has: advise, look, read-bed, read-bed.new, read-bed.update)`) {
		t.Errorf("got %v", err)
	}
	given, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(given), `"is_sound": true`) {
		t.Errorf("got %s, %v", given, err)
	}
	if record, err := os.ReadFile(strings.TrimSuffix(out, ".json") + ".run.json"); err != nil || !strings.Contains(string(record), `"lineup": "main"`) {
		t.Errorf("got %s, %v", record, err)
	}

	asked = nil
	ofForm := func(form string) error {
		note := writeFile(t, `{"id":"1","input":{"bed":{"id":1,"name":"Gate"},"note":"Dry."}}`)
		return run("--step", "garden/1-bed-log/read-bed", "--use", "parts", "--form", form, "-i", note)
	}
	if err := ofForm("update"); err == nil || !strings.Contains(err.Error(), `profile "far" is refused`) || asked != nil {
		t.Errorf("one step, its form of the barred profile: got %v after %v", err, asked)
	}
	if err := ofForm("new"); err == nil || strings.Join(asked, " ") != "m-big m-big" { // no answer of the shape, twice
		t.Errorf("one step, its other form: got %v after %v", err, asked)
	}
}

func TestTest_ExitsNonZeroWhenATestFails(t *testing.T) {
	project := t.TempDir()
	if err := os.CopyFS(project, os.DirFS("../step/testdata/project")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	if out, err := runCommand(t, NewTestCmd()); err != nil || !strings.Contains(out, "whole runs: 7 of 7\n") {
		t.Errorf("got %v\n%s", err, out)
	}
	if err := os.WriteFile("tests/runs/advice-first.json", []byte(`{"of": "garden/2-advice"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runCommand(t, NewTestCmd(), "garden/2-advice"); err == nil || !strings.Contains(out, "whole runs: 0 of 1\n") {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestCall_AWorkflowAndAChainFromAFolderInsideTheProject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"advice\":\"Dig.\"}"}}]}`)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	project := t.TempDir()
	if err := os.CopyFS(project, os.DirFS("../step/testdata/project")); err != nil {
		t.Fatal(err)
	}
	lineup := "default: l\nlineups: {l: {extraction: p, judgement: p}}\nprofiles: {p: {model: m, call: openai-compatible, connection: my-server}}\n"
	if err := os.WriteFile(filepath.Join(project, "lineup.yaml"), []byte(lineup), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(project, "garden", "2-advice", "advise"))
	out := filepath.Join(t.TempDir(), "out.json")
	for name, tt := range map[string]struct {
		args  []string
		given string
	}{
		"a workflow": {[]string{"--workflow", ".."}, `{"sheet":{"texts":{"sheet":"","kinds":""},"update_texts":{"sheet":"1 Gate","kinds":""},"new":["1.beans"],"changed":[],"gone":[]},"advice":""}`},
		"a chain":    {[]string{"--chain", "garden"}, `{"beds":[{"id":1,"name":"Gate"}],"notes":[],"logs":[{"bed":1,"plants":[{"plant":"beans","state":"growing","quote":"up"}]}],"last_sheet":[],"advice":""}`},
	} {
		if _, err := runCommand(t, NewCallCmd(), append(tt.args, "--data", "invented", "--store", t.TempDir(), "-i", writeFile(t, tt.given), "-o", out)...); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if given, err := os.ReadFile(out); err != nil || !strings.Contains(string(given), `"advice": "Dig."`) {
			t.Errorf("%s: got %s, %v", name, given, err)
		}
	}
}
