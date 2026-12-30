package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	scoredTable = `
weights: {heavy: 10, medium: 3, light: 1}
kinds:
  dry-bed-passed-over: {class: heavy, charged_to: [advise], found_by: [key], what: A dry bed is passed over.}
`
	scoredLine = `{"step":"advise","form":"only","case":"a-dry-bed","kind":"dry-bed-passed-over","profile":"small","model":"m-small","lineup":["main"],"draw":1,"version":1,` +
		`"prompt":"11111111aa","data":"invented","from_store":false,"input":{"sheet":"Quillhaven"},"answer":{"advice":"Dig."},"sent_back":[],"failed_rows":["the leeks are watered"]}` + "\n"
)

// inScoredProject makes a copy of a project with a table of faults the folder a command is run in, and returns a file of
// lines that lies elsewhere.
func inScoredProject(t *testing.T, line string) (root, calls string) {
	t.Helper()
	root, calls = t.TempDir(), filepath.Join(t.TempDir(), "walk.calls.jsonl")
	if err := os.CopyFS(root, os.DirFS("../step/testdata/project")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "scoring"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{filepath.Join(root, "scoring", "faults.yaml"): scoredTable, calls: line} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join(root, "garden"))
	return root, calls
}

func TestScore_PrintsAndWritesThePage(t *testing.T) {
	root, calls := inScoredProject(t, scoredLine)
	page, faults := filepath.Join(root, "scoring", "results.md"), filepath.Join(filepath.Dir(calls), "faults.jsonl")
	out, err := runCommand(t, NewScoreCmd(), calls)
	if err != nil || !strings.Contains(out, "| advise | -900.0 | – |\n") {
		t.Errorf("got %v\n%s", err, out)
	}
	if text, err := os.ReadFile(faults); err != nil || strings.Count(string(text), "\n") != 1 || !strings.Contains(string(text), `"state":"counts"`) {
		t.Errorf("got %v\n%s", err, text)
	}
	if _, err := os.Stat(page); err == nil {
		t.Error("a page was written without --write")
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--write"); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(page); err != nil || !strings.HasSuffix(string(text), "\n\n"+out) || strings.Contains(string(text), "small") {
		t.Errorf("want the page that was printed, with no profile: got %v\n%s", err, text)
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--faults", calls); err == nil || !strings.Contains(err.Error(), "holds lines that are read") {
		t.Errorf("faults over the lines: got %v", err)
	}

	table := filepath.Join(root, "scoring", "faults.yaml")
	if err := os.WriteFile(table, []byte(scoredTable+"  late: {class: medium, charged_to: all, found_by: [runner], what: Too late.}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--write"); err == nil || !strings.Contains(err.Error(), "shows late, so score counts none of it") {
		t.Errorf("a page of a count that is not whole: got %v", err)
	}
	t.Chdir(t.TempDir())
	if _, err := runCommand(t, NewScoreCmd(), calls); err == nil || !strings.Contains(err.Error(), "run it in one") {
		t.Errorf("in no project: got %v", err)
	}
}

func TestScore_TheVersionOfCheapshotIsNotCompared(t *testing.T) {
	inVersion := func(version string) string {
		return strings.Replace(scoredLine, `"from_store"`, `"cheapshot_version":"`+version+`","from_store"`, 1)
	}
	_, calls := inScoredProject(t, scoredLine)
	want, err := runCommand(t, NewScoreCmd(), calls)
	if err != nil {
		t.Fatal(err)
	}
	second := strings.Replace(inVersion("v2"), `"draw":1`, `"draw":2`, 1)
	for name, lines := range map[string]string{"of one version": inVersion("v1"), "of none and of another": scoredLine + second, "of two": inVersion("v1") + second} {
		if err := os.WriteFile(calls, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := runCommand(t, NewScoreCmd(), calls); err != nil || !strings.Contains(out, "| advise | -900.0 | – |\n") || (name == "of one version" && out != want) {
			t.Errorf("%s: got %v\n%s\nwant\n%s", name, err, out, want)
		}
	}
}

func TestScore_ARunHasTheNameGivenOrTheFiles(t *testing.T) {
	line := strings.NewReplacer(`"case":"a-dry-bed","kind":"dry-bed-passed-over",`, "", `,"failed_rows":["the leeks are watered"]`, "").Replace(scoredLine)
	_, calls := inScoredProject(t, line)
	other := writeFile(t, strings.Replace(line, `["main"]`, `["second"]`, 1))
	if out, err := runCommand(t, NewScoreCmd(), calls, "walk="+other); err != nil || strings.Contains(out, "Left out") || !strings.Contains(out, "| advise | 100.0 | 100.0 | level |") {
		t.Errorf("one run of two line-ups: got %v\n%s", err, out)
	}
	if out, err := runCommand(t, NewScoreCmd(), calls, other); err != nil || !strings.Contains(out, "- walk: second has no such run.\n- file: main has no such run.\n") {
		t.Errorf("two runs: got %v\n%s", err, out)
	}
}

func TestScore_NothingOfRealDataIsWrittenInARepository(t *testing.T) {
	root, calls := inScoredProject(t, strings.Replace(scoredLine, `"data":"invented"`, `"data":"real"`, 1))
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	inside, outside := filepath.Join(root, "f.jsonl"), filepath.Join(t.TempDir(), "page.md")
	beside := filepath.Join(filepath.Dir(calls), "faults.jsonl")
	for _, args := range [][]string{{"--write"}, {"--page", inside}, {"--faults", inside}} {
		if out, err := runCommand(t, NewScoreCmd(), append([]string{calls}, args...)...); err == nil || !strings.Contains(err.Error(), "git work tree") || out != "" {
			t.Errorf("%v: got %v\n%s", args, err, out)
		}
		for _, path := range []string{inside, beside, filepath.Join(root, "scoring", "results.md")} {
			if _, err := os.Stat(path); err == nil {
				t.Errorf("%v: %s was written", args, path)
			}
		}
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--page", outside); err != nil {
		t.Errorf("elsewhere: got %v", err)
	}
	if text, err := os.ReadFile(outside); err != nil || strings.Contains(string(text), "Quillhaven") {
		t.Errorf("got %v\n%s", err, text)
	}
}
