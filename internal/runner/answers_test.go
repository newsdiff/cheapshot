package runner

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

func openTestAnswers(t *testing.T) *Answers {
	t.Helper()
	answers, err := OpenAnswers(t.TempDir(), &step.Step{Name: "delivery-note", Form: "new"}, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	return answers
}

func storedFiles(t *testing.T, answers *Answers) (paths []string) {
	t.Helper()
	err := filepath.WalkDir(answers.dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	return paths
}

// exampleFolder copies the example step with one text of one file changed. The folder has the name step.yaml then gives.
func exampleFolder(t *testing.T, file, old, changed string) string {
	t.Helper()
	name := "delivery-note"
	if other, isRenamed := strings.CutPrefix(changed, "step: "); isRenamed {
		name = other
	}
	dir := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(dir, os.DirFS("../../examples/delivery-note")); err != nil {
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

func TestAnswers_EachIsOnDiskBeforeTheNextCall(t *testing.T) {
	answers := openTestAnswers(t)
	wrong := "<think>hm</think>" + strings.Replace(exampleAnswer, "o1", "o7", 1)
	var atCall []int
	target, _ := stepServer(t, "openai")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atCall = append(atCall, len(storedFiles(t, answers)))
		text := wrong
		if len(atCall) == 2 {
			text = exampleAnswer
		}
		_, _ = w.Write([]byte(openAIAnswer("stop", text)))
	}))
	defer srv.Close()
	target.BaseURL = srv.URL

	runStoredStep(t, target, "../../examples/delivery-note", answers, 3, exampleInput)
	paths := storedFiles(t, answers)
	if len(atCall) != 2 || atCall[0] != 0 || atCall[1] != 1 || len(paths) != 2 {
		t.Fatalf("answers on disk at each call: %v, at the end: %v", atCall, paths)
	}

	s, err := step.Load(t.Context(), "../../examples/delivery-note", "new")
	if err != nil {
		t.Fatal(err)
	}
	prompt, input := s.Texts(json.RawMessage(exampleInput))
	const settings = `{"output_config":{"effort":"low"}}`
	key := answerKey{"delivery-note", "new", step.Fingerprint(prompt, string(s.Answer)), step.Fingerprint(input), "test", "m", settings, 3}
	data, err := os.ReadFile(filepath.Join(answers.dir, "delivery-note", "new", key.Prompt, key.Input, "test."+step.Fingerprint("m", settings)[:12]+".3.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored storedAnswer
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.answerKey != key || stored.Text != wrong || stored.Usage == nil || time.Since(stored.ArrivedAt) > time.Minute || !strings.Contains(string(data), `"latency_ms":`) {
		t.Errorf("got %s", data)
	}
}

func TestAnswers_ASecondRunMakesNoCall(t *testing.T) {
	wrong := strings.Replace(exampleAnswer, "o1", "o7", 1)
	for name, given := range map[string][]string{
		"kept":                     {openAIAnswer("stop", exampleAnswer)},
		"kept after a retry":       {openAIAnswer("stop", "<think>hm</think>"+wrong), openAIAnswer("stop", exampleAnswer)},
		"cut, then refused":        {openAIAnswer("length", exampleAnswer), openAIAnswer("content_filter", "")},
		"refused, then not a JSON": {openAIAnswer("content_filter", ""), openAIAnswer("stop", "Sure!")},
	} {
		answers := openTestAnswers(t)
		target, bodies := stepServer(t, "openai", given...)
		_, first := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput)
		_, second := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput)
		if strings.Contains(first, "from_store") || strings.Count(second, `"from_store":true`) != len(given) {
			t.Errorf("%s: got\n%s%s", name, first, second)
		}
		if len(*bodies) != len(given) || strings.ReplaceAll(second, `,"from_store":true`, "") != first {
			t.Errorf("%s: after %d calls got\n%s, want\n%s", name, len(*bodies), second, first)
		}
	}
}

func TestAnswers_AChangedCheckJudgesAStoredAnswerAgain(t *testing.T) {
	answers := openTestAnswers(t)
	target, bodies := stepServer(t, "openai", openAIAnswer("stop", strings.Replace(exampleAnswer, `"One lamp"`, `"Two lamps"`, 1)))
	if line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); len(line.RecordedFaults) != 1 {
		t.Fatalf("got %s", raw)
	}
	changed := exampleFolder(t, "step.yaml", "each: lines[first_words=not_empty]", "each: lines[first_words=empty]")
	line, raw := runStoredStep(t, target, changed, answers, 1, exampleInput)
	if len(*bodies) != 1 || !line.FromStore || line.RecordedFaults == nil || len(line.RecordedFaults) != 0 {
		t.Errorf("after %d calls got %s", len(*bodies), raw)
	}
}

func TestAnswers_EveryPartOfTheKeyCounts(t *testing.T) {
	good := openAIAnswer("stop", exampleAnswer)
	answers := openTestAnswers(t)
	target, bodies := stepServer(t, "openai", good, good, good, good, good, good, good, good)
	const example = "../../examples/delivery-note"
	runStoredStep(t, target, example, answers, 1, exampleInput)
	runStoredStep(t, target, example, answers, 2, exampleInput)
	runStoredStep(t, target, example, answers, 1, strings.Replace(exampleInput, "lamps", "vases", 1))

	otherText := exampleFolder(t, "new.md", "first", "only")
	sealAsVersion2(t, otherText)
	runStoredStep(t, target, otherText, answers, 1, exampleInput)

	// The same texts under another step's name, and under another form's.
	runStoredStep(t, target, exampleFolder(t, "step.yaml", "step: delivery-note", "step: other-note"), answers, 1, exampleInput)
	otherForm := exampleFolder(t, "step.yaml", "forms:\n", "forms:\n  again: {prompt: [prompt.md, new.md], input: input.new.json}\n")
	sealAsVersion2(t, otherForm)
	runForm(t, target, otherForm, "again", answers, 1, exampleInput)

	target.Name = "other"
	runStoredStep(t, target, example, answers, 1, exampleInput)
	target.Settings = map[string]any{"output_config": map[string]any{"effort": "high"}}
	runStoredStep(t, target, example, answers, 1, exampleInput)
	if files := storedFiles(t, answers); len(*bodies) != 8 || len(files) != 8 {
		t.Errorf("want eight calls and eight answers, got %d and %v", len(*bodies), files)
	}
}

// The answers stored before a profile could have settings are found by this name and this start of the line.
func TestAnswers_AProfileWithoutSettingsKeepsTheKeyItHad(t *testing.T) {
	answers := openTestAnswers(t)
	target, _ := stepServer(t, "openai", openAIAnswer("stop", exampleAnswer))
	target.Settings = nil
	runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput)
	files := storedFiles(t, answers)
	const name = "test.62c66a7a5dd7.1.json"
	if len(files) != 1 || filepath.Base(files[0]) != name {
		t.Fatalf("got %v, want %s", files, name)
	}
	if text, err := os.ReadFile(files[0]); err != nil || !strings.Contains(string(text), `"profile":"test","model":"m","draw":1,"text":`) {
		t.Errorf("got %s, %v", text, err)
	}
}

func sealAsVersion2(t *testing.T, stepDir string) {
	t.Helper()
	path := filepath.Join(stepDir, "step.yaml")
	settings, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(settings), "version: 1", "version: 2", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := step.Seal(t.Context(), stepDir); err != nil {
		t.Fatal(err)
	}
}

func TestAnswers_AnotherModelOfTheSameProfileIsAsked(t *testing.T) {
	answers := openTestAnswers(t)
	good := openAIAnswer("stop", exampleAnswer)
	target, bodies := stepServer(t, "openai", good, good)
	for i, model := range []string{"maker/model:8b", "maker/model:9b"} {
		target.Model = model
		line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput)
		if len(*bodies) != i+1 || line.FromStore {
			t.Errorf("%s: after %d calls got %s", model, len(*bodies), raw)
		}
		if line, raw = runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); len(*bodies) != i+1 || !line.FromStore {
			t.Errorf("%s again: after %d calls got %s", model, len(*bodies), raw)
		}
	}
}

func TestAnswers_AChangedDescriptionIsAskedAgain(t *testing.T) {
	answers := openTestAnswers(t)
	good := openAIAnswer("stop", exampleAnswer)
	target, bodies := stepServer(t, "openai", good, good)
	runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput)
	changed := exampleFolder(t, "output.json", `{`, `{"description": "What arrived.",`)
	sealAsVersion2(t, changed)
	if line, raw := runStoredStep(t, target, changed, answers, 1, exampleInput); len(*bodies) != 2 || line.FromStore {
		t.Errorf("after %d calls got %s", len(*bodies), raw)
	}
}

func TestAnswers_TheSameInputTwiceInOneRunIsAskedOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(openAIAnswer("stop", exampleAnswer)))
	}))
	defer srv.Close()
	target, _ := stepServer(t, "openai")
	target.BaseURL, target.Concurrency = srv.URL, 2
	s, err := step.Load(t.Context(), "../../examples/delivery-note", "new")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.WriteFile(in, []byte(`{"id":"a","input":`+exampleInput+"}\n"+`{"id":"b","input":`+exampleInput+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RunStep(t.Context(), target, s, openTestAnswers(t), 1, in, filepath.Join(dir, "out"))
	if err != nil || result.Succeeded != 2 || calls.Load() != 1 {
		t.Errorf("got %+v, %v after %d calls", result, err, calls.Load())
	}
}

func TestAnswers_TwoRunsAtOnceAgreeOnTheFirstAnswer(t *testing.T) {
	answers := openTestAnswers(t)
	first, _ := stepServer(t, "openai", openAIAnswer("stop", exampleAnswer))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runStoredStep(t, first, "../../examples/delivery-note", &Answers{dir: answers.dir}, 1, exampleInput)
		_, _ = io.WriteString(w, openAIAnswer("stop", strings.Replace(exampleAnswer, "o1", "o7", 1)))
	}))
	defer srv.Close()
	second, _ := stepServer(t, "openai")
	second.BaseURL = srv.URL
	said, err := os.Create(filepath.Join(t.TempDir(), "said"))
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = said
	line, raw := runStoredStep(t, second, "../../examples/delivery-note", answers, 1, exampleInput)
	os.Stderr = stderr
	if text, _ := os.ReadFile(said.Name()); strings.Count(string(text), "the second one was not kept") != 1 {
		t.Errorf("want one line on the answer that was not kept, got\n%s", text)
	}
	if line.Text != exampleAnswer || !line.FromStore || line.Tries != nil {
		t.Errorf("want the answer of the run that was first, got %s", raw)
	}
	if files := storedFiles(t, answers); len(files) != 1 {
		t.Errorf("want one file, got %v", files)
	}
}

func TestAnswers_FailuresEndTheLine(t *testing.T) {
	answers := openTestAnswers(t)
	target, bodies := stepServer(t, "openai", `{"error":"overloaded"}`, openAIAnswer("stop", exampleAnswer))
	runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput)
	if files := storedFiles(t, answers); len(files) != 0 {
		t.Errorf("a failed call is no answer, got %v", files)
	}
	if line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); len(*bodies) != 2 || line.Error != "" {
		t.Errorf("after %d calls got %s", len(*bodies), raw)
	}

	path := storedFiles(t, answers)[0]
	for want, text := range map[string]string{"another key": `{"text":"{}"}`, "unexpected end": `{`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); len(*bodies) != 2 || !strings.Contains(line.Error, want) {
			t.Errorf("after %d calls got %s", len(*bodies), raw)
		}
	}

	answers = openTestAnswers(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_ = os.WriteFile(filepath.Join(answers.dir, "delivery-note"), nil, 0o600) // in the way of the folder
		_, _ = w.Write([]byte(openAIAnswer("length", exampleAnswer)))
	}))
	defer srv.Close()
	target.BaseURL = srv.URL
	if line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); calls != 1 || line.Text != exampleAnswer || !strings.Contains(line.Error, "could not be stored") {
		t.Errorf("after %d calls got %s", calls, raw)
	}
}

func TestOpenAnswers_KeepsAnAbsolutePath(t *testing.T) {
	t.Chdir(t.TempDir())
	answers, err := OpenAnswers("answers", &step.Step{Name: "weigh", Form: "new"}, "p", true)
	if err != nil || !filepath.IsAbs(answers.dir) {
		t.Errorf("got %+v, %v", answers, err)
	}
}

func TestOpenAnswers_Refusals(t *testing.T) {
	good := &step.Step{Name: "weigh", Form: "new"}
	for _, tt := range []struct {
		dir     string
		s       *step.Step
		profile string
		want    string
	}{
		{"", good, "p", "no folder"},
		{t.TempDir(), &step.Step{Form: "new"}, "p", "step (in step.yaml)"},
		{t.TempDir(), &step.Step{Name: "weigh", Form: "../new"}, "p", "form"},
		{t.TempDir(), good, "a/b", "profile"},
	} {
		if _, err := OpenAnswers(tt.dir, tt.s, tt.profile, false); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("want an error with %q, got %v", tt.want, err)
		}
	}

	for name, makeGit := range map[string]func(path string) error{
		"a repository":       func(path string) error { return os.Mkdir(path, 0o700) },
		"a linked work tree": func(path string) error { return os.WriteFile(path, []byte("gitdir: x"), 0o600) },
	} {
		tree, outside := t.TempDir(), t.TempDir()
		if err := makeGit(filepath.Join(tree, ".git")); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(outside, "link")
		if err := os.Symlink(tree, link); err != nil {
			t.Skip(err)
		}
		for _, dir := range []string{tree, filepath.Join(tree, "a", "b"), link, filepath.Join(link, "a")} {
			if _, err := OpenAnswers(dir, good, "p", true); err == nil || !strings.Contains(err.Error(), "git work tree") {
				t.Errorf("%s: %s should be refused, got %v", name, dir, err)
			}
		}
		if _, err := os.Stat(filepath.Join(tree, "a")); err == nil {
			t.Errorf("%s: a refused folder should not be made", name)
		}
		if _, err := OpenAnswers(filepath.Join(tree, "a"), good, "p", false); err != nil {
			t.Errorf("%s: invented data may be kept there, got %v", name, err)
		}
		if _, err := OpenAnswers(filepath.Join(outside, "a", "b"), good, "p", true); err != nil {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestAnswers_OneCutAtALowerLimitIsNotTheAnswerUnderAHigherOne(t *testing.T) {
	const example = "../../examples/delivery-note"
	cut, good := openAIAnswer("length", `{"li`), openAIAnswer("stop", exampleAnswer)
	answers := openTestAnswers(t)
	target, bodies := stepServer(t, "openai", cut, cut, cut, good, good)
	run := func(what string, limit any, calls int, isKept bool) {
		t.Helper()
		target.MaxTokens = limit
		if line, raw := runStoredStep(t, target, example, answers, 1, exampleInput); len(*bodies) != calls || (line.Error == "") != isKept {
			t.Errorf("%s: want %d calls and kept %v, got %d and %s", what, calls, isKept, len(*bodies), raw)
		}
	}
	run("cut, and cut again on the retry", 100.0, 2, false)
	run("the same limit", 100.0, 2, false)
	run("a lower limit", 50.0, 2, false)
	first := storedFiles(t, answers)
	run("a higher limit, cut again and then not", 200.0, 4, true)
	run("the higher limit again", 200.0, 4, true)
	run("the first limit", 100.0, 4, false)
	run("no limit", nil, 5, true)

	var above []string
	for _, path := range storedFiles(t, answers) {
		if strings.HasSuffix(path, ".1.above-100.json") || strings.HasSuffix(path, ".1.above-200.json") {
			above = append(above, path)
		} else if !slices.Contains(first, path) {
			t.Errorf("an unexpected file: %s", path)
		}
	}
	if len(first) != 2 || len(above) != 3 {
		t.Fatalf("each cut answer keeps its file, and the later one lies beside it: got %v and %v", first, above)
	}

	s, err := step.Load(t.Context(), example, "new")
	if err != nil {
		t.Fatal(err)
	}
	item := jsonl.StepInput{ID: "a", Input: json.RawMessage(exampleInput)}
	read := &lane{step: s, target: target, stored: answers} // makes no call, and knows of no limit
	if line := read.draw(t.Context(), 1, item); line.Text != exampleAnswer {
		t.Errorf("only read: got %+v", line)
	}
	for _, path := range above {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if line := read.draw(t.Context(), 1, item); line.err != nil || len(line.Tries) != 2 {
		t.Errorf("only read, with no later answer: got %+v", line)
	}

	// Stored before the limit was: nobody can say whether the present one is higher.
	for _, path := range first {
		text, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(text), `,"max_tokens":100`) {
			t.Fatalf("got %s, %v", text, err)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(text), `,"max_tokens":100`, "", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("a stored answer without its limit", 200.0, 5, false)
}
