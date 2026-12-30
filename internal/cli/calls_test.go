package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// callLines runs rank with --calls and returns the lines by case, with every fingerprint as FP.
func (b *rankBench) callLines(t *testing.T, args ...string) (lines map[string]string, stdout string, err error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	stdout, err = b.run(t, append([]string{"--calls", path, "--profile", "small"}, args...)...)
	text, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("%v, after the run ended with: %v", readErr, err)
	}
	lines = make(map[string]string)
	for line := range strings.Lines(regexp.MustCompile(`"[0-9a-f]{64}"`).ReplaceAllString(string(text), `"FP"`)) {
		var c struct{ Case string }
		if err := json.Unmarshal([]byte(line), &c); err != nil || lines[c.Case] != "" {
			t.Errorf("want one line for each case, %v:\n%s", err, text)
		}
		lines[c.Case] = strings.TrimSpace(line)
	}
	return lines, stdout, err
}

const corrected, notNamed = "corrected-at-the-end", "line-not-named"

func TestRankCalls_AnAnswerSentBackAndThenTheStore(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		switch {
		case !strings.Contains(input, "Counted again"):
			return strings.Replace(chairsDamaged, `"damaged"`, `"complete"`, 1) // fails a row of the key
		case !strings.Contains(input, "faults_in_last_answer"):
			return "Sure!"
		}
		return rightAnswer(model, input)
	})
	const shared = `","profile":"small","model":"m-small","maker":"a","call":"openai-compatible","lineup":["main"],"draw":1,"version":1,"prompt":"FP","data":"invented","cheapshot_version":"","from_store":false,"input":{"order":[`
	b.change(t, casesDir+"/new/line-not-named/case.yaml", "data: invented", "data: invented\nkind: silence-read-as-absence")
	first, _, err := b.callLines(t)
	if err != nil {
		t.Fatal(err)
	}
	ofKind := map[string]string{notNamed: `","kind":"silence-read-as-absence`}
	for name, end := range map[string]string{
		corrected: `"answer":` + shelvesShort + `,"sent_back":[["the answer was not readable JSON"]],"recorded_faults":[],"failed_rows":[]}`,
		notNamed:  `"failed_rows":["the chairs are damaged"]}`,
	} {
		if !strings.HasPrefix(first[name], `{"step":"delivery-note","form":"new","case":"`+name+ofKind[name]+shared) || !strings.HasSuffix(first[name], end) {
			t.Errorf("got\n%s\nwant one that ends with\n%s", first[name], end)
		}
	}

	stored, err := filepath.Glob(filepath.Join(b.store, "*", "*", "*", "*", "small.*"))
	if err != nil || len(stored) != 3 {
		t.Fatalf("got %v, %v", stored, err)
	}
	for _, path := range stored { // as one stored before the maker and the call were kept
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(text), `,"maker":"a","call":"openai-compatible"`, "", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	second, _, err := b.callLines(t)
	if err != nil || b.calls.Load() != 3 {
		t.Fatalf("got %v after %d calls", err, b.calls.Load())
	}
	for name, line := range first {
		want := strings.NewReplacer(`"from_store":false`, `"from_store":true`, `"maker":"a","call":"openai-compatible",`, "").Replace(line)
		if second[name] != want {
			t.Errorf("from the store: got\n%s\nwant\n%s", second[name], want)
		}
	}
}

func TestRankCalls_AFailedCallAndATimeOut(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		if strings.Contains(input, "Counted again") {
			time.Sleep(3 * time.Second)
			return rightAnswer(model, input)
		}
		return ""
	})
	lines, _, err := b.callLines(t, "--timeout", "1s")
	if err == nil {
		t.Error("the run should fail")
	}
	for name, want := range map[string]string{corrected: `","missing":"late"}`, notNamed: `"error":"HTTP 418: "}`} {
		if _, end, ok := strings.Cut(lines[name], `"sent_back":[],"error":`); !ok || !strings.Contains(`"error":`+end, want) || strings.Contains(lines[name], `"failed_rows"`) || strings.Contains(lines[name], `"answer"`) {
			t.Errorf("%s: want an error with %q, got\n%s", name, want, lines[name])
		}
	}
}

func TestRankCalls_AStoppedRunLeavesThoseThatEnded(t *testing.T) {
	var interrupt sync.Once
	b := newRankBench(t, func(model, input string) string {
		interrupt.Do(func() {
			if self, err := os.FindProcess(os.Getpid()); err != nil || self.Signal(os.Interrupt) != nil {
				t.Error("could not send the interrupt")
			}
		})
		time.Sleep(200 * time.Millisecond)
		return rightAnswer(model, input)
	})
	lines, _, err := b.callLines(t, "-c", "1")
	if err == nil || len(lines) != 1 || !strings.Contains(lines[corrected], `"answer":{"lines":[`) {
		t.Errorf("want the line of the one call made, got %v and\n%v", err, lines)
	}
}

func TestRankCalls_RealDataStaysOutOfARepository(t *testing.T) {
	workTree := t.TempDir()
	if err := os.Mkdir(filepath.Join(workTree, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(workTree, "calls.jsonl")
	link := filepath.Join(t.TempDir(), "link.jsonl")
	if err := os.Symlink(inside, link); err != nil {
		t.Skip(err)
	}
	b := newRankBench(t, rightAnswer)
	if _, err := b.run(t, "--calls", ""); err == nil || !strings.Contains(err.Error(), "--calls names no file") {
		t.Errorf("no file: got %v", err)
	}
	b.change(t, casesDir+"/new/line-not-named/case.yaml", "data: invented", "data: real")
	for _, path := range []string{inside, link} {
		out, err := b.run(t, "--calls", path)
		if err == nil || !strings.Contains(err.Error(), "--calls: ") || !strings.Contains(err.Error(), "git work tree") || out != "" || b.calls.Load() != 0 {
			t.Errorf("%s: want a refusal and no call, got %v after %d calls", path, err, b.calls.Load())
		}
	}
	lines, stdout, err := b.callLines(t)
	if err != nil || !strings.Contains(lines[notNamed], `"data":"real"`) || !strings.Contains(lines[notNamed], "cracked leg") || !strings.Contains(lines[corrected], `"data":"invented"`) || strings.Contains(stdout, "cracked") {
		t.Errorf("elsewhere the line holds the words, and standard output none: got %v\n%v\n%s", err, lines, stdout)
	}
	if _, err := os.Stat(inside); err == nil {
		t.Error("a file was written in the work tree")
	}
}

func TestCallWorkflow_RealLinesStayOutOfARepository(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"is_sound\":true}"}}]}`)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	lineup := writeFile(t, "default: l\nlineups: {l: {extraction: p, judgement: p}}\nprofiles: {p: {model: m, call: openai-compatible, connection: my-server}}\n")
	project, workTree, dir := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.CopyFS(project, os.DirFS("../step/testdata/project")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workTree, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(workTree, "calls.jsonl"), filepath.Join(dir, "out.calls.jsonl")); err != nil {
		t.Skip(err)
	}
	t.Chdir(project)
	run := func(data string) error {
		_, err := runCommand(t, NewCallCmd(), "--workflow", "afterwards/3-second-look", "--lineup", lineup, "--store", filepath.Join(dir, "store"),
			"-i", writeFile(t, `{"beds":[],"advice":"Dig."}`), "-o", filepath.Join(dir, "out.json"), "--data", data)
		return err
	}
	if err := run("real"); err == nil || !strings.Contains(err.Error(), "git work tree") {
		t.Errorf("real data: got %v", err)
	}
	if err := run("invented"); err != nil {
		t.Errorf("invented data: got %v", err)
	}
	if text, err := os.ReadFile(filepath.Join(workTree, "calls.jsonl")); err != nil || !strings.Contains(string(text), `"answer":{"is_sound":true}`) {
		t.Errorf("got %v, %s", err, text)
	}
}

func TestRank_ARealCaseWithoutAKeyIsJudgedByTheChecksAlone(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		return strings.Replace(rightAnswer(model, input), `"One of"`, `"None of"`, 1)
	})
	path := filepath.Join(b.stepDir, casesDir, "new", notNamed, "case.yaml")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(strings.Replace(string(text), "data: invented", "data: real", 1), "fault:")
	if err := os.WriteFile(path, []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, out, err := b.callLines(t, "--case", notNamed)
	if err != nil || !strings.Contains(out, `"sealed":true,"no_key":true,"recorded_faults":[{"check":"the words quoted are in the note","items":1}]`) || strings.Contains(out, `"passed"`) || strings.Contains(out, `"failed_rows"`) {
		t.Errorf("got %v\n%s", err, out)
	}
	if line := lines[notNamed]; !strings.Contains(line, `"recorded_faults":[{`) || strings.Contains(line, `"failed_rows"`) {
		t.Errorf("got\n%s", line)
	}
	if _, err := b.run(t, "--ranking", b.ranking); err == nil || !strings.Contains(err.Error(), "case line-not-named of delivery-note has no key") {
		t.Errorf("a page: got %v", err)
	}
}
