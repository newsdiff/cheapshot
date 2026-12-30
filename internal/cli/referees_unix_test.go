//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newsdiff/cheapshot/internal/step"
)

const (
	rightAdvice, wrongAdvice = "Water the leeks.", "Leave the bed alone."
	passedOver               = `[{"item":"advice","kind":"dry-bed-passed-over","rule":{"first_words":"say what","last_words":""},"about":[],"reason":"The leeks are dry."}]`
)

// inRefereedProject makes a project with two referees, whom a script stands in for, the folder a command is run in.
func inRefereedProject(t *testing.T, data string) (root, calls, home string) {
	t.Helper()
	internal, err := filepath.Abs("..") // before the folder changes
	if err != nil {
		t.Fatal(err)
	}
	standIn, refereed := filepath.Join(internal, "runner", "testdata", "referee"), filepath.Join(internal, "step", "testdata", "refereed", "scoring")
	root, calls = inScoredProject(t, "")
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", standIn+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.CopyFS(filepath.Join(root, "scoring", "referee"), os.DirFS(filepath.Join(refereed, "referee"))); err != nil {
		t.Fatal(err)
	}
	advise := filepath.Join(root, "garden", "2-advice", "advise")
	s, err := step.Load(t.Context(), advise, "")
	if err != nil {
		t.Fatal(err)
	}
	table, err := os.ReadFile(filepath.Join(refereed, "faults.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	packed := filepath.Join(root, "tests", "prompts", "advise", "only", "a-dry-bed", "case.yaml")
	set, err := os.ReadFile(packed)
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		filepath.Join(root, "scoring", "faults.yaml"): string(table),
		packed: strings.Replace(string(set), "fault:", "kind: dry-bed-passed-over\nfault:", 1),
		filepath.Join(root, "lineup.yaml"): "default: main\nlineups: {main: {extraction: small, judgement: small}}\nprofiles:\n" +
			"  small: {maker: a, model: m-small, runs: maker, call: claude-command}\n  reader: {maker: a, model: m-reader, runs: maker, call: claude-command}\n" +
			"  critic: {maker: a, model: m-critic, runs: maker, call: claude-command}\nreferees: [reader, critic]\n" +
			"makers: {a: {country: xx}}\nraw_articles: {refuse: [{maker_country: yy, runs: [maker]}]}\n",
		calls: strings.NewReplacer("11111111aa", s.Fingerprint(), `"data":"invented"`, `"data":"`+data+`"`).Replace(scoredLine),
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, calls, home
}

func refereesSay(t *testing.T, home, faults string) {
	t.Helper()
	const both = `[["` + wrongAdvice + `",FAULTS],["",[]]]`
	text := strings.ReplaceAll(`{"m-reader":`+both+`,"m-critic":`+both+`}`, "FAULTS", faults)
	if err := os.WriteFile(filepath.Join(home, "says.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func refereesAsked(home string) int {
	text, _ := os.ReadFile(filepath.Join(home, "asked.jsonl")) // not there when nobody was asked
	return strings.Count(string(text), "\n")
}

func TestScore_NoPageBeforeTheRefereesAreProved(t *testing.T) {
	root, calls, home := inRefereedProject(t, "invented")
	page, store := filepath.Join(root, "scoring", "results.md"), t.TempDir()
	refereesSay(t, home, "[]")
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"never proved":          {[]string{calls, "--store", store, "--write"}, "no page is written: the referees are not proved: 0 missed, 4 not judged yet"},
		"another page":          {[]string{calls, "--store", store, "--page", filepath.Join(home, "page.md")}, "not proved"},
		"asking, still not":     {[]string{calls, "--store", store, "--write", "--ask"}, "not proved"},
		"proof without ask":     {[]string{"--prove", "--store", store}, "0 missed, 4 not judged yet"},
		"ask without a store":   {[]string{calls, "--ask"}, "--ask needs --store"},
		"a proof of two":        {[]string{"--prove", "garden", "afterwards"}, "--prove takes one folder"},
		"no lines":              {nil, "score needs a file"},
		"a folder with no case": {[]string{"--prove", filepath.Join(root, "afterwards")}, "has a test case with a right and a wrong answer"},
	} {
		if _, err := runCommand(t, NewScoreCmd(), tt.args...); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}
	if n := refereesAsked(home); n != 0 {
		t.Fatalf("no referee was to be asked, and %d were", n)
	}

	out, err := runCommand(t, NewScoreCmd(), calls, "--store", store)
	if err != nil || !strings.Contains(out, "| advise | -900.0 | not judged yet: 1 |") || refereesAsked(home) != 0 {
		t.Errorf("without ask: got %v\n%s", err, out)
	}
	if out, err = runCommand(t, NewScoreCmd(), "--prove", "2-advice", "--store", store, "--ask"); err == nil || strings.Count(out, "MISSED ") != 2 {
		t.Errorf("blind referees: got %v\n%s", err, out)
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--store", store, "--write"); err == nil || !strings.Contains(err.Error(), "2 missed, 0 not judged yet") {
		t.Errorf("a proof that failed: got %v", err)
	}

	// The prompt of the referees is changed, and with it every question.
	prompt := filepath.Join(root, "scoring", "referee", "prompt.md")
	if err := os.WriteFile(prompt, []byte("Name each fault you find.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refereesSay(t, home, passedOver)
	if out, err = runCommand(t, NewScoreCmd(), "--prove", "--store", store, "--ask"); err != nil || strings.Contains(out, "MISSED") {
		t.Errorf("got %v\n%s", err, out)
	}
	if out, err = runCommand(t, NewScoreCmd(), calls, "--store", store, "--ask", "--write"); err != nil || !strings.Contains(out, "| advise | -900.0 | – |") {
		t.Errorf("got %v\n%s", err, out)
	}
	if text, err := os.ReadFile(page); err != nil || !strings.HasSuffix(string(text), out) || strings.Contains(string(text), "reader") {
		t.Errorf("want the page that was printed, with no referee's name: got %v\n%s", err, text)
	}
}

func TestScore_OnRealDataNothingOfARefereeLiesInARepository(t *testing.T) {
	root, calls, home := inRefereedProject(t, "real")
	refereesSay(t, home, "[]")
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--ask", "--store", filepath.Join(root, "store")); err == nil || !strings.Contains(err.Error(), "git work tree") || refereesAsked(home) != 0 {
		t.Errorf("got %v", err)
	}
	// A person's word lies beside the lines, not in the project.
	if err := os.WriteFile(filepath.Join(filepath.Dir(calls), "rulings.yaml"), []byte("- {finding: x}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewScoreCmd(), calls, "--store", t.TempDir()); err == nil || !strings.Contains(err.Error(), "ruling 1") {
		t.Errorf("got %v", err)
	}
}
