package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rankBench is a copy of the example step, a line-up of three models and a server that plays them.
type rankBench struct {
	stepDir, lineup, store, ranking string

	calls    atomic.Int32
	lastBody atomic.Value
	answer   func(model, input string) string // "" fails the call
	refusal  string                           // the body of a failed call
}

// casesDir holds the test cases of the example step, in its own folder.
const casesDir = "tests/prompts/delivery-note"

const (
	shelvesShort = `{"lines":[{"order_line":"o1","state":"short","remark":"two missing","first_words":"Counted again","last_words":"not there"},` +
		`{"order_line":"o2","state":"complete","remark":"","first_words":"All of","last_words":"and lamps"}]}`
	chairsDamaged = `{"lines":[{"order_line":"o1","state":"damaged","remark":"cracked leg","first_words":"One of","last_words":"it aside"},` +
		`{"order_line":"o2","state":"complete","remark":"","first_words":"","last_words":""}]}`
)

func rightAnswer(_, input string) string {
	if strings.Contains(input, "Counted again") {
		return shelvesShort
	}
	return chairsDamaged
}

// carelessModel stops at the first sentence, when it is the big one.
func carelessModel(model, input string) string {
	answer := rightAnswer(model, input)
	if model == "m-big" {
		answer = strings.Replace(answer, `"short","remark":"two missing"`, `"complete","remark":""`, 1)
	}
	return answer
}

func newRankBench(t *testing.T, answer func(model, input string) string) *rankBench {
	t.Helper()
	b := &rankBench{stepDir: filepath.Join(t.TempDir(), "delivery-note"), store: filepath.Join(t.TempDir(), "answers"), ranking: filepath.Join(t.TempDir(), "ranking.md"), answer: answer}
	if err := os.CopyFS(b.stepDir, os.DirFS("../../examples/delivery-note")); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.calls.Add(1)
		var body struct {
			Model    string
			Messages []struct{ Content string }
		}
		sent, _ := io.ReadAll(r.Body)
		b.lastBody.Store(string(sent))
		_ = json.Unmarshal(sent, &body)
		text := b.answer(body.Model, body.Messages[1].Content)
		if text == "" {
			w.WriteHeader(http.StatusTeapot)
			_, _ = io.WriteString(w, b.refusal)
			return
		}
		content, _ := json.Marshal(text)
		_, _ = io.WriteString(w, `{"model":"`+body.Model+`-dated","choices":[{"finish_reason":"stop","message":{"content":`+string(content)+`}}]}`)
	}))
	t.Cleanup(srv.Close)
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	b.lineup = writeFile(t, `
default: main
lineups:
  main:   {extraction: small, judgement: other}
  second: {extraction: big, judgement: other}
profiles:
  small:    {maker: a, runs: own, model: m-small, call: openai-compatible, connection: my-server}
  big:      {maker: b, runs: maker, model: m-big, call: openai-compatible, connection: my-server}
  other:    {maker: b, runs: maker, model: m-other, call: openai-compatible, connection: my-server}
  unlisted: {maker: b, runs: maker, model: m-unlisted, call: openai-compatible, connection: my-server}
makers: {a: {country: xx}, b: {country: yy}}
raw_articles: {refuse: [{maker_country: yy, runs: [maker]}]}
`)
	return b
}

func (b *rankBench) run(t *testing.T, more ...string) (stdout string, err error) {
	t.Helper()
	return runCommand(t, NewRankCmd(), append([]string{b.stepDir, "--lineup", b.lineup, "--store", b.store}, more...)...)
}

// change replaces a text in a file of the step's folder.
func (b *rankBench) change(t *testing.T, file, old, changed string) {
	t.Helper()
	path := filepath.Join(b.stepDir, file)
	text, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(text), old) {
		t.Fatalf("%s should hold %q: %v", file, old, err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), old, changed, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (b *rankBench) page(t *testing.T) string {
	t.Helper()
	page, err := os.ReadFile(b.ranking)
	if err != nil {
		t.Fatal(err)
	}
	return string(page)
}

func TestRank_ScoresEveryCaseProfileAndDraw(t *testing.T) {
	b := newRankBench(t, carelessModel)
	first, err := b.run(t, "--draws", "3", "--ranking", b.ranking)
	if err != nil {
		t.Fatalf("a failed case is a result, got %v", err)
	}
	lines := strings.Split(strings.TrimSpace(first), "\n")
	if len(lines) != 12 || b.calls.Load() != 12 {
		t.Fatalf("two cases, two profiles, three draws: got %d calls and\n%s", b.calls.Load(), first)
	}
	if want := `{"step":"delivery-note","case":"corrected-at-the-end","form":"new","profile":"small","model":"m-small","draw":1,"sealed":true,"passed":true,` +
		`"failed_rows":[],"recorded_faults":[],"answers":[{"reported_model":"m-small-dated","latency_ms":`; !strings.HasPrefix(lines[0], want) {
		t.Errorf("got\n%s, want\n%s", lines[0], want)
	}
	if want := `"profile":"big","model":"m-big","draw":3,"sealed":true,"passed":false,"failed_rows":["the shelves are short","the remark says how many are missing"],`; !strings.Contains(lines[8], want) || !strings.Contains(lines[8], `"answers":[{"text":"{\"lines\":[{\"order_line\":\"o1\",\"state\":\"complete\"`) {
		t.Errorf("got\n%s, want\n%s and the answer's text", lines[8], want)
	}
	page := b.page(t)
	for _, want := range []string{
		"| small | – | main | m-small | m-small-dated | a | 3 | 2 of 2 | 2–2 | the default | 6 of 6 | 0 | 6 of 6 |",
		"| big | – | second | m-big | m-big-dated | b | 3 | 1 of 2 | 1–1 | falls short | 6 of 6 | 0 | 4 of 6 |",
		"| corrected-at-the-end | big 0 of 3 |\n",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("want %q in\n%s", want, page)
		}
	}

	second, err := b.run(t, "--draws", "3", "--ranking", b.ranking)
	if err != nil || b.calls.Load() != 12 || strings.Count(second, `"from_store":true,`) != 12 ||
		strings.ReplaceAll(second, `"from_store":true,`, "") != first {
		t.Errorf("a second run: %v, %d calls, got\n%s, want\n%s", err, b.calls.Load(), second, first)
	}
	if again := b.page(t); again != page {
		t.Errorf("a second run wrote\n%s, want\n%s", again, page)
	}

	b.change(t, casesDir+"/new/corrected-at-the-end/case.yaml", "state=short]\n    is: 1", "state=short]\n    is: 0")
	third, err := b.run(t, "--draws", "3", "--ranking", b.ranking)
	if err != nil || b.calls.Load() != 12 || strings.Count(third, `"failed_rows":["the shelves are short"]`) != 3 || b.page(t) == page {
		t.Errorf("a changed row: %v, %d calls, got\n%s", err, b.calls.Load(), third)
	}
}

func TestRank_OneCaseOnOneProfile(t *testing.T) {
	b := newRankBench(t, carelessModel)
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(filepath.Join(b.stepDir, casesDir), other); err != nil {
		t.Fatal(err)
	}
	out, err := b.run(t, "--pack", other, "--profile", "unlisted", "--form", "new", "--case", "line-not-named")
	if err != nil || b.calls.Load() != 1 || !strings.HasPrefix(out, `{"step":"delivery-note","case":"line-not-named","form":"new","profile":"unlisted",`) {
		t.Errorf("got %q, %v after %d calls", out, err, b.calls.Load())
	}
}

func TestRank_ADrawWithoutAKeptAnswerFailsItsCase(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		if model == "m-small" && strings.Contains(input, "Counted again") {
			return "Sure!"
		}
		return rightAnswer(model, input)
	})
	out, err := b.run(t, "--ranking", b.ranking)
	line, _, _ := strings.Cut(out, "\n")
	if err != nil || strings.Count(line, `{"text":"Sure!",`) != 2 || strings.Count(line, `"faults":["the answer was not readable JSON"]`) != 2 ||
		!strings.Contains(line, `"passed":false,"failed_rows":["the shelves are short",`) || !strings.Contains(line, `"error":"no answer accepted`) {
		t.Errorf("got %v, %s", err, line)
	}
	if page := b.page(t); !strings.Contains(page, "| 1 of 2 | 1–1 | the default | 1 of 2 | 0 | 2 of 6 |") {
		t.Errorf("got\n%s", page)
	}
}

func TestRank_ARecordedFaultFailsNothing(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		return strings.Replace(rightAnswer(model, input), `"All of"`, `"None of"`, 1)
	})
	out, err := b.run(t, "--ranking", b.ranking)
	if err != nil || strings.Count(out, `"passed":true`) != 4 || strings.Count(out, `"recorded_faults":[{"check":"the words quoted are in the note","items":1}]`) != 2 {
		t.Errorf("got %v\n%s", err, out)
	}
	if page := b.page(t); !strings.Contains(page, "| 2 of 2 | 2–2 | the default | 2 of 2 | 1 | 6 of 6 |") {
		t.Errorf("got\n%s", page)
	}
}

func TestRank_AFailedCallExitsNonZeroAndWritesNoPage(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		if model == "m-big" && strings.Contains(input, "Counted again") {
			return ""
		}
		return rightAnswer(model, input)
	})
	out, err := b.run(t, "--ranking", b.ranking)
	if err == nil || !strings.Contains(err.Error(), "1 of 4 draws") || strings.Count(out, "\n") != 4 || strings.Count(out, `"passed":`) != 3 {
		t.Errorf("got %v\n%s", err, out)
	}
	if _, err := os.Stat(b.ranking); err == nil {
		t.Error("a page was written")
	}

	b.answer = rightAnswer
	if out, err = b.run(t, "--ranking", b.ranking); err != nil || b.calls.Load() != 5 || strings.Count(out, `"from_store":true`) != 3 {
		t.Errorf("the next run should ask for the one answer alone: %v, %d calls\n%s", err, b.calls.Load(), out)
	}
}

// makeRestricted gives the step a real case and input that the line-up refuses the big model.
func (b *rankBench) makeRestricted(t *testing.T) {
	t.Helper()
	b.change(t, casesDir+"/new/line-not-named/case.yaml", "data: invented", "data: real")
	b.change(t, "step.yaml", "step: delivery-note", "reads_raw_articles: true\nstep: delivery-note")
}

// changeLineup replaces a text of the line-up.
func (b *rankBench) changeLineup(t *testing.T, old, changed string) {
	t.Helper()
	text, err := os.ReadFile(b.lineup)
	if err != nil || !strings.Contains(string(text), old) {
		t.Fatalf("the line-up should hold %q: %v", old, err)
	}
	b.lineup = writeFile(t, strings.Replace(string(text), old, changed, 1))
}

func TestRank_APageShowsAProfileOfNoLineup(t *testing.T) {
	b := newRankBench(t, carelessModel)
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "unlisted"); err != nil || b.calls.Load() != 2 {
		t.Fatalf("got %v after %d calls", err, b.calls.Load())
	}
	const unlisted = "| unlisted | – | – | m-unlisted | m-unlisted-dated | b | 1 | 2 of 2 | 2–2 | "
	page := b.page(t)
	for _, row := range []string{"| small | – | main | m-small | – | a | – | not yet run |", bigNotYetRun, unlisted + "not known |"} {
		if !strings.Contains(page, row) {
			t.Errorf("want %q in\n%s", row, page)
		}
	}

	// Its answers are there, so it keeps its row when another is run; other has none and is on no page.
	if _, err := b.run(t, "--ranking", b.ranking, "--use", "second"); err != nil || b.calls.Load() != 4 {
		t.Fatalf("got %v after %d calls", err, b.calls.Load())
	}
	if page = b.page(t); !strings.Contains(page, unlisted) || !strings.Contains(page, "| big | – | second | m-big | m-big-dated |") || strings.Contains(page, "| other |") {
		t.Errorf("got\n%s", page)
	}
}

func TestRank_SettingsAreSentKeptApartAndShown(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	if _, err := b.run(t, "--profile", "small"); err != nil {
		t.Fatal(err)
	}
	b.changeLineup(t, "m-small, call: openai-compatible, connection: my-server", "m-small, call: openai-compatible, connection: my-server, settings: {chat: {think: false}}")
	for range 2 {
		if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err != nil || b.calls.Load() != 4 {
			t.Errorf("want the two cases asked once more under the settings, got %v after %d calls", err, b.calls.Load())
		}
	}
	if !strings.Contains(b.lastBody.Load().(string), `"chat":{"think":false}`) || !strings.Contains(b.page(t), "| small | `{\"chat\":{\"think\":false}}` | main |") {
		t.Errorf("sent %s, wrote\n%s", b.lastBody.Load(), b.page(t))
	}
}

func TestRank_ABarredProfileIsLeftOutOfARealPack(t *testing.T) {
	for name, args := range map[string][]string{
		"the whole list":                {"--ranking", "PAGE"},
		"the ones that may read, named": {"--ranking", "PAGE", "--profile", "small"},
	} {
		b := newRankBench(t, func(model, input string) string {
			if model != "m-small" {
				t.Errorf("%s: %s was called", name, model)
			}
			return rightAnswer(model, input)
		})
		b.makeRestricted(t)
		args[1] = b.ranking
		out, err := b.run(t, args...)
		if err != nil || b.calls.Load() != 2 || strings.Count(out, `"profile":"small"`) != 2 || strings.Count(out, "\n") != 2 {
			t.Errorf("%s: got %v after %d calls\n%s", name, err, b.calls.Load(), out)
			continue
		}
		page := b.page(t)
		if !strings.Contains(page, "| big | – | second | m-big | – | b | – | left out | – |") || !strings.Contains(page, "invented and real pack of 2 cases") {
			t.Errorf("%s: got\n%s", name, page)
		}
	}

	// The same step on invented cases leaves nobody out.
	b := newRankBench(t, rightAnswer)
	b.change(t, "step.yaml", "step: delivery-note", "reads_raw_articles: true\nstep: delivery-note")
	if _, err := b.run(t, "--ranking", b.ranking); err != nil || b.calls.Load() != 4 || strings.Contains(b.page(t), "| left out |") {
		t.Errorf("invented cases: got %v after %d calls\n%s", err, b.calls.Load(), b.page(t))
	}
}

func TestRank_ARuleThatCannotBeAppliedRefusesTheRun(t *testing.T) {
	for want, change := range map[string][2]string{
		"has no rule for it":              {"refuse: [{maker_country: yy, runs: [maker]}]", "refuse: []"},
		"rule 1 needs maker_country":      {"runs: [maker]}]", "runs: [makr]}]"},
		`"big": the rule raw_articles`:    {"maker: b, runs: maker, model: m-big", "maker: b, model: m-big"},
		`"small": the rule raw_articles`:  {"makers: {a: {country: xx}, ", "makers: {"},
		"refuses every line-up's profile": {"[{maker_country: yy, runs: [maker]}]", "[{maker_country: yy, runs: [maker]}, {maker_country: xx, runs: [own]}]"},
	} {
		b := newRankBench(t, rightAnswer)
		b.makeRestricted(t)
		b.changeLineup(t, change[0], change[1])
		if out, err := b.run(t, "--ranking", b.ranking); err == nil || !strings.Contains(err.Error(), want) || out != "" || b.calls.Load() != 0 {
			t.Errorf("want a refusal with %q, got %q, %v after %d calls", want, out, err, b.calls.Load())
		}
	}

	// Also for a profile that is not run and has its row from the store.
	b := newRankBench(t, rightAnswer)
	if _, err := b.run(t); err != nil {
		t.Fatal(err)
	}
	calls := b.calls.Load()
	b.makeRestricted(t)
	b.changeLineup(t, "maker: b, runs: maker, model: m-big", "maker: b, model: m-big")
	if out, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err == nil || !strings.Contains(err.Error(), `"big": the rule raw_articles`) || out != "" || b.calls.Load() != calls {
		t.Errorf("a profile that is not run: got %q, %v after %d calls", out, err, b.calls.Load()-calls)
	}
	if _, err := os.Stat(b.ranking); err == nil {
		t.Error("a page was written")
	}
}

// giveSecondForm gives the step the form again, with one of the cases, and takes its seal.
func (b *rankBench) giveSecondForm(t *testing.T) {
	t.Helper()
	b.change(t, "step.yaml", "forms:\n", "forms:\n  again: {prompt: [prompt.md], input: input.new.json}\n")
	if err := os.Remove(filepath.Join(b.stepDir, "sealed.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(b.stepDir, casesDir, "again", "line-not-named"), os.DirFS(filepath.Join(b.stepDir, casesDir, "new", "line-not-named"))); err != nil {
		t.Fatal(err)
	}
	b.change(t, casesDir+"/again/line-not-named/case.yaml", "form: new", "form: again")
}

func TestRank_TwoForms(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	b.giveSecondForm(t)
	for form, count := range map[string]int{"again": 1, "new": 2} {
		out, err := b.run(t, "--profile", "small", "--form", form)
		if err != nil || strings.Count(out, "\n") != count || strings.Count(out, `"form":"`+form+`"`) != count {
			t.Errorf("--form %s: got %v\n%s", form, err, out)
		}
	}
	if _, err := b.run(t, "--ranking", b.ranking); err != nil {
		t.Fatal(err)
	}
	_, forms, _ := strings.Cut(b.page(t), "\n## Form: again — prompt version 1, not sealed (`")
	again, first, ok := strings.Cut(forms, "\n## Form: new — prompt version 1, not sealed (`")
	if !ok || !strings.Contains(again, "invented pack of 1 case (`") || !strings.Contains(again, "| 1 of 1 | 1–1 | the default |") ||
		!strings.Contains(first, "invented pack of 2 cases (`") || !strings.Contains(first, "| 2 of 2 | 2–2 | the default |") {
		t.Errorf("got\n%s", b.page(t))
	}
}

func TestRank_AFormHasItsOwnProfile(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	b.giveSecondForm(t)
	b.changeLineup(t, "{extraction: small, judgement: other}", "{extraction: small, judgement: other, delivery-note.again: unlisted}")
	calls := filepath.Join(t.TempDir(), "calls.jsonl")
	out, err := b.run(t, "--ranking", b.ranking, "--calls", calls)
	if err != nil || b.calls.Load() != 6 {
		t.Fatalf("one case on two profiles and two on two: got %v after %d calls\n%s", err, b.calls.Load(), out)
	}
	for part, count := range map[string]int{
		`"form":"again","profile":"unlisted","model":"m-unlisted"`: 1, `"form":"again","profile":"big","model":"m-big"`: 1,
		`"form":"new","profile":"small","model":"m-small"`: 2, `"form":"new","profile":"big","model":"m-big"`: 2,
	} {
		if strings.Count(out, part) != count {
			t.Errorf("want %d times %s in\n%s", count, part, out)
		}
	}
	lines, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(lines)) {
		var c struct {
			Form, Profile string
			Lineup        []string
		}
		want := map[string]string{"again unlisted": "main", "new small": "main", "again big": "second", "new big": "second"}
		if err := json.Unmarshal([]byte(line), &c); err != nil || !slices.Equal(c.Lineup, []string{want[c.Form+" "+c.Profile]}) {
			t.Errorf("got %+v, %v", c, err)
		}
	}
	again, first, _ := strings.Cut(b.page(t), "\n## Form: new")
	if !strings.Contains(again, "Default by `"+filepath.Base(b.lineup)+"`: unlisted.") || strings.Contains(again, "| small |") ||
		!strings.Contains(first, "Default by `"+filepath.Base(b.lineup)+"`: small.") || strings.Contains(first, "| unlisted |") {
		t.Errorf("got\n%s", b.page(t))
	}

	if out, err = b.run(t, "--use", "main"); err != nil || strings.Count(out, `"profile":"unlisted"`) != 1 || strings.Count(out, `"profile":"small"`) != 2 || strings.Count(out, "\n") != 3 {
		t.Errorf("--use: got %v\n%s", err, out)
	}

	// The rule is held against each form's own profile.
	b.makeRestricted(t)
	if out, err = b.run(t, "--use", "main"); err == nil || !strings.Contains(err.Error(), `profile "unlisted" is refused`) || out != "" {
		t.Errorf("on real data: got %v\n%s", err, out)
	}
	if out, err = b.run(t, "--use", "main", "--form", "new"); err != nil || strings.Count(out, `"profile":"small"`) != 2 {
		t.Errorf("the other form on real data: got %v\n%s", err, out)
	}
}

func TestRank_AnInterruptedRunWritesWhatItHasAndNoPage(t *testing.T) {
	var interrupt sync.Once
	b := newRankBench(t, func(model, input string) string {
		interrupt.Do(func() {
			if self, err := os.FindProcess(os.Getpid()); err != nil || self.Signal(os.Interrupt) != nil {
				t.Error("could not send the interrupt")
			}
		})
		time.Sleep(200 * time.Millisecond) // the interrupt comes first, and the call still finishes
		return rightAnswer(model, input)
	})
	stderr, progress := os.Stderr, writeFile(t, "")
	f, err := os.OpenFile(progress, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = f
	out, err := b.run(t, "-c", "1", "--ranking", b.ranking, "--profile", "small", "--draws", "2")
	os.Stderr = stderr
	_ = f.Close()
	if said, _ := os.ReadFile(progress); strings.Count(string(said), "form new on") != 1 {
		t.Errorf("only the run that was begun should be announced, got %s", said)
	}
	if err == nil || !strings.Contains(err.Error(), "3 of 4 draws were not scored") || b.calls.Load() != 1 {
		t.Errorf("got %v after %d calls", err, b.calls.Load())
	}
	if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, `{"step":"delivery-note","case":"corrected-at-the-end",`) || !strings.Contains(out, `"passed":true`) {
		t.Errorf("want the line of the one call made, got\n%s", out)
	}
	if _, err := os.Stat(b.ranking); err == nil {
		t.Error("a page was written")
	}
}

const bigNotYetRun = "| big | – | second | m-big | – | b | – | not yet run | – |"

func TestRank_APageOfTheDefaultAloneNamesWhatIsNotYetRun(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	// This machine cannot call the other line-up's profile.
	b.changeLineup(t, "m-big, call: openai-compatible, connection: my-server", "m-big, call: openai-service, connection: elsewhere")
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err != nil || b.calls.Load() != 2 {
		t.Fatalf("got %v after %d calls", err, b.calls.Load())
	}
	page := b.page(t)
	for _, want := range []string{
		"| small | – | main | m-small | m-small-dated |", bigNotYetRun,
		"none ranked yet. Holds on another maker's model: not known, no other maker's model has been run on this form.\n",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("want %q in\n%s", want, page)
		}
	}
}

func TestRank_APageKeepsTheRowsOfEarlierRuns(t *testing.T) {
	b := newRankBench(t, func(model, input string) string {
		if model == "m-big" && strings.Contains(input, "Counted again") && !strings.Contains(input, "faults_in_last_answer") {
			return "Sure!" // sent back once
		}
		return carelessModel(model, input)
	})
	const bigRow = "| big | – | second | m-big | m-big-dated | b | 1 | 1 of 2 | 1–1 | falls short | 1 of 2 |"
	if _, err := b.run(t, "--profile", "big", "--case", "line-not-named"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err != nil || !strings.Contains(b.page(t), bigNotYetRun) {
		t.Errorf("a part of the pack is no row: %v\n%s", err, b.page(t))
	}
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small", "--profile", "big"); err != nil {
		t.Fatal(err)
	}
	whole, calls := b.page(t), b.calls.Load()

	b.changeLineup(t, "m-big, call: openai-compatible, connection: my-server", "m-big, call: openai-service, connection: elsewhere")
	out, err := b.run(t, "--ranking", b.ranking, "--profile", "small")
	page := strings.ReplaceAll(b.page(t), filepath.Base(b.lineup), "lineup.yaml")
	if err != nil || b.calls.Load() != calls || strings.Count(out, "\n") != 2 || strings.Contains(out, `"profile":"big"`) ||
		!strings.Contains(page, bigRow) {
		t.Errorf("got %v after %d calls\n%s\n%s\nwant the rows of\n%s", err, b.calls.Load()-calls, out, page, whole)
	}
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small", "--draws", "2"); err != nil || !strings.Contains(b.page(t), bigNotYetRun) {
		t.Errorf("one stored draw of two is no row: %v\n%s", err, b.page(t))
	}

	calls = b.calls.Load()
	asBefore := b.lineup
	b.changeLineup(t, "model: m-big", "model: m-bigger")
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err != nil || b.calls.Load() != calls || !strings.Contains(b.page(t), strings.Replace(bigNotYetRun, "m-big", "m-bigger", 1)) {
		t.Errorf("the answers of another model are no row: %v after %d calls\n%s", err, b.calls.Load()-calls, b.page(t))
	}
	b.lineup = asBefore

	stored, err := filepath.Glob(filepath.Join(b.store, "*", "*", "*", "*", "big.*"))
	if err != nil || len(stored) != 3 {
		t.Fatalf("got %v, %v", stored, err)
	}
	if err := os.WriteFile(stored[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err == nil || !strings.Contains(err.Error(), stored[0]) || out != "" || b.calls.Load() != calls {
		t.Errorf("want a refusal that names the unreadable file, got %q, %v after %d calls", out, err, b.calls.Load()-calls)
	}
}

// putRules makes the step's folder that of a workflow with these rules.
func (b *rankBench) putRules(text string) error {
	return errors.Join(os.MkdirAll(filepath.Join(b.stepDir, "rules"), 0o700),
		os.WriteFile(filepath.Join(b.stepDir, "workflow.yaml"), []byte("rules: rules/rules.py\n"), 0o600),
		os.WriteFile(filepath.Join(b.stepDir, "rules", "rules.py"), []byte(text), 0o600))
}

func TestRank_AFailedRuleOfAStoredProfileIsNoFaultOfTheStore(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	if _, err := b.run(t); err != nil {
		t.Fatal(err)
	}
	if err := b.putRules("def any(input, answer):\n    \"\"\"A rule.\"\"\"\n    raise SystemExit('odd')\n"); err != nil {
		t.Fatal(err)
	}
	b.change(t, "step.yaml", "checks:\n", "checks:\n  - {name: by a rule, on_fail: record, rule: any}\n")
	if _, err := b.run(t, "--ranking", b.ranking, "--profile", "small"); err == nil || !strings.HasPrefix(err.Error(), `check "by a rule"`) {
		t.Errorf("got %v", err)
	}
}

func TestRank_AProfileThatTwoLineupsShareIsAskedOnce(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	b.changeLineup(t, "lineups:\n", "lineups:\n  a-third: {extraction: small, judgement: big}\n")
	out, err := b.run(t, "--ranking", b.ranking)
	if err != nil || b.calls.Load() != 4 || strings.Count(out, `"profile":"small"`) != 2 {
		t.Errorf("got %v after %d calls\n%s", err, b.calls.Load(), out)
	}
	page := b.page(t)
	for _, row := range []string{"| small | – | main, a-third | m-small |", "| big | – | second | m-big |"} {
		if strings.Count(page, row[:8]) != 1 || !strings.Contains(page, row) {
			t.Errorf("want %q in\n%s", row, page)
		}
	}
}

func TestRank_TheProfilesAreAskedSideBySide(t *testing.T) {
	bigIsAsked := make(chan struct{})
	var once sync.Once
	b := newRankBench(t, func(model, input string) string {
		if model == "m-big" {
			once.Do(func() { close(bigIsAsked) })
			return rightAnswer(model, input)
		}
		select {
		case <-bigIsAsked:
			return rightAnswer(model, input)
		case <-time.After(5 * time.Second):
			return "" // one after the other, the big model would never be asked
		}
	})
	out, err := b.run(t, "-c", "1")
	if err != nil || !strings.HasPrefix(out, `{"step":"delivery-note","case":"corrected-at-the-end","form":"new","profile":"small",`) || strings.LastIndex(out, `"profile":"small"`) > strings.Index(out, `"profile":"big"`) {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestRank_RefusedBeforeAnyCall(t *testing.T) {
	workTree := t.TempDir()
	if err := os.Mkdir(filepath.Join(workTree, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	const caseFile = casesDir + "/new/line-not-named/case.yaml"
	makeReal := func(t *testing.T, b *rankBench) { b.change(t, caseFile, "data: invented", "data: real") }
	for name, tt := range map[string]struct {
		change func(t *testing.T, b *rankBench)
		args   []string
		want   string
	}{
		"a real case in a repository":   {makeReal, []string{"--store", filepath.Join(workTree, "answers")}, "git work tree"},
		"a real case on a barred model": {func(t *testing.T, b *rankBench) { b.makeRestricted(t) }, []string{"--profile", "small", "--profile", "big"}, `profile "big" is refused`},
		"a word outside the vocabulary": {func(t *testing.T, b *rankBench) { b.change(t, caseFile, "is: 1", "it: 1") }, nil, `unknown key "it"`},
		"an unknown profile":            {nil, []string{"--profile", "small", "--profile", "none"}, `unknown profile "none"`},
		"a profile named twice":         {nil, []string{"--profile", "small", "--profile", "big", "--profile", "small"}, "small is given twice"},
		"an unknown tier":               {func(t *testing.T, b *rankBench) { b.change(t, "step.yaml", "tier: extraction", "tier: none") }, []string{"--profile", "small"}, `unknown tier "none"`},
		"an unknown form":               {nil, []string{"--form", "none"}, "no such case"},
		"no store":                      {nil, []string{"--store", ""}, "--store"},
		"no draw":                       {nil, []string{"--draws", "0"}, "--draws 0"},
		"no such case":                  {nil, []string{"--case", "none"}, "no such case"},
		"a page of one form":            {nil, []string{"--ranking", "PAGE", "--form", "new"}, "whole pack"},
		"a page of one case":            {nil, []string{"--ranking", "PAGE", "--case", "line-not-named"}, "whole pack"},
		"a line-up and a profile":       {nil, []string{"--use", "second", "--profile", "big"}, "[use profile]"},
		"an unknown line-up":            {nil, []string{"--use", "third"}, `no line-up "third"`},
		"two folders":                   {nil, []string{"elsewhere"}, "at most 1 arg"},
		"all pages of no project":       {nil, []string{"--write"}, "--write is of a project, and "},
		"a page without a maker": {func(t *testing.T, b *rankBench) {
			b.changeLineup(t, "maker: b, runs: maker, model: m-big", "model: m-big")
		}, []string{"--ranking", "PAGE"}, `"big" names no maker`},
		"a page without the maker of a profile not run": {func(t *testing.T, b *rankBench) {
			b.changeLineup(t, "maker: b, runs: maker, model: m-big", "model: m-big")
		}, []string{"--ranking", "PAGE", "--profile", "small"}, `"big" names no maker, which a row of a ranking page needs`},
		"a page without the model of a profile not run": {func(t *testing.T, b *rankBench) {
			b.changeLineup(t, "model: m-big, ", "")
		}, []string{"--ranking", "PAGE", "--profile", "small"}, `"big" names no model`},
	} {
		t.Run(name, func(t *testing.T) {
			b := newRankBench(t, rightAnswer)
			if tt.change != nil {
				tt.change(t, b)
			}
			args := append([]string{}, tt.args...)
			if len(args) > 0 && args[0] == "--ranking" {
				args[1] = b.ranking
			}
			out, err := b.run(t, args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) || out != "" || b.calls.Load() != 0 {
				t.Errorf("want a refusal with %q, got %q, %v after %d calls", tt.want, out, err, b.calls.Load())
			}
			if _, err := os.Stat(b.ranking); err == nil {
				t.Error("a page was written")
			}
		})
	}

	b := newRankBench(t, rightAnswer)
	if _, err := b.run(t, "--store", filepath.Join(workTree, "answers")); err != nil {
		t.Errorf("an invented pack may be kept in a repository: %v", err)
	}
}

// rankProject is a project of three prompts with the step, the cases and the line-up of the bench, and a prompt of the
// other tier in a folder of its own.
func rankProject(t *testing.T, answer func(model, input string) string) (b *rankBench, root string) {
	t.Helper()
	b = newRankBench(t, answer)
	root = t.TempDir()
	put := func(path, text string) {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("pipeline.yaml", "- chain: whole\n  workflows: [group/2-weigh, group/1-sort]\n  gives: [x]\n- private: Reading\n- workflow: later/3-look\n")
	for prompt, tier := range map[string]string{"group/2-weigh/weigh": "extraction", "group/1-sort/sort": "judgement", "later/3-look/look": "extraction"} {
		name := filepath.Base(prompt)
		put(filepath.Join(filepath.Dir(prompt), "workflow.yaml"), "steps:\n  - {title: a, rule: r}\n  - {title: b, prompt: "+name+"}\n  - {title: c, prompt: "+name+"}\n")
		cases := filepath.Join("tests", "prompts", name)
		if err := errors.Join(os.CopyFS(filepath.Join(root, prompt), os.DirFS(b.stepDir)), os.MkdirAll(filepath.Join(root, filepath.Dir(cases)), 0o700),
			os.Rename(filepath.Join(root, prompt, casesDir), filepath.Join(root, cases))); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, prompt, "ranking.md")); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{filepath.Join(prompt, "step.yaml"), cases + "/new/line-not-named/case.yaml", cases + "/new/corrected-at-the-end/case.yaml"} {
			text, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				t.Fatal(err)
			}
			put(file, strings.NewReplacer("step: delivery-note", "step: "+name, "tier: extraction", "tier: "+tier).Replace(string(text)))
		}
	}
	lineup, err := os.ReadFile(b.lineup)
	if err != nil {
		t.Fatal(err)
	}
	put("lineup.yaml", strings.Replace(string(lineup), "{extraction: big,", "{look: small, extraction: big,", 1))
	return b, root
}

// asked returns each prompt and profile of the output lines once, in their order.
func asked(t *testing.T, out string) string {
	t.Helper()
	var pairs []string
	for text := range strings.Lines(out) {
		var line struct{ Step, Profile string }
		if err := json.Unmarshal([]byte(text), &line); err != nil {
			t.Fatal(err)
		}
		if pair := line.Step + ":" + line.Profile; !slices.Contains(pairs, pair) {
			pairs = append(pairs, pair)
		}
	}
	return strings.Join(pairs, " ")
}

func TestRank_EveryPromptOfAProject(t *testing.T) {
	b, root := rankProject(t, carelessModel)
	t.Chdir(filepath.Join(root, "group", "1-sort"))
	run := func(args ...string) (string, error) {
		return runCommand(t, NewRankCmd(), append([]string{"--store", b.store}, args...)...)
	}
	out, err := run("--write")
	if want := "weigh:small weigh:big sort:other look:small"; err != nil || asked(t, out) != want || b.calls.Load() != 8 {
		t.Fatalf("got %v, %s, want %s, after %d calls", err, asked(t, out), want, b.calls.Load())
	}
	overview, err := os.ReadFile(filepath.Join(root, "ranking.md"))
	for _, want := range []string{
		"| Workflow | Prompt | Form | small | other | big |\n",
		"| group/2-weigh | [weigh](group/2-weigh/weigh/ranking.md) | new | **2 of 2 (2–2), under 1 s** | – | 1 of 2 (1–1), under 1 s |\n" +
			"| group/1-sort | [sort](group/1-sort/sort/ranking.md) | new | – | **2 of 2 (2–2), under 1 s** | – |\n" +
			"| later/3-look | [look](later/3-look/look/ranking.md) | new | **2 of 2 (2–2), under 1 s** | – | – |\n",
	} {
		if err != nil || !strings.Contains(string(overview), want) {
			t.Errorf("%v: want\n%s in\n%s", err, want, overview)
		}
	}
	page, err := os.ReadFile(filepath.Join(root, "later", "3-look", "look", "ranking.md"))
	if err != nil || !strings.Contains(string(page), "(../../../ranking.md)") || strings.Contains(string(page), "How to read it.**") || !strings.Contains(string(page), "| small | – | main, second |") {
		t.Errorf("got %v\n%s", err, page)
	}

	for want, args := range map[string][]string{
		"weigh:small weigh:big sort:other":           {"../../group"},
		"look:small":                                 {"../../later/3-look/look"},
		"weigh:big sort:other look:small":            {"--use", "second"},
		"sort:other":                                 {"."},
		"weigh:unlisted sort:unlisted look:unlisted": {"--profile", "unlisted"},
	} {
		if out, err := run(args...); err != nil || asked(t, out) != want {
			t.Errorf("%v: got %v, %s, want %s", args, err, asked(t, out), want)
		}
	}

	// One case, of one form, on one line-up: a wording is tried with it.
	if out, err := run("../2-weigh/weigh", "--case", "line-not-named", "--form", "new", "--use", "second"); err != nil || asked(t, out) != "weigh:big" || strings.Count(out, "\n") != 1 {
		t.Errorf("one case: got %v\n%s", err, out)
	}
}

func TestRank_APartOfAProjectKeepsTheOtherPages(t *testing.T) {
	b, root := rankProject(t, rightAnswer)
	t.Chdir(root)
	for _, args := range [][]string{{"group", "--write"}, {"later", "--write", "--use", "main"}} {
		if _, err := runCommand(t, NewRankCmd(), append([]string{"--store", b.store}, args...)...); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat("later/3-look/look/ranking.md")
		if isThere, isAsked := err == nil, args[0] == "later"; isThere != isAsked {
			t.Errorf("%v: the page of look: %v", args, err)
		}
		overview, err := os.ReadFile("ranking.md")
		if err != nil || strings.Count(string(overview), "2 of 2") != map[string]int{"group": 3, "later": 4}[args[0]] {
			t.Errorf("%v: %v\n%s", args, err, overview)
		}
	}

	calls := b.calls.Load()
	for want, args := range map[string][]string{
		"--ranking go with the folder of one prompt, and 3 lie in": {"--form", "new"},
		"of one prompt, and 2 lie in":                              {"group", "--ranking", "x"},
		"[write case]":                                             {"later", "--write", "--case", "line-not-named"},
		"leads to lies in shared":                                  {"shared"},
		"unknown flag: --step":                                     {"--step", "later/3-look/look"},
		`gives a profile to "wiegh"`:                               {"--lineup", writeFile(t, "default: l\nlineups: {l: {extraction: p, judgement: p, wiegh: p}}\nprofiles: {p: {model: m, call: claude-command}}")},
	} {
		if out, err := runCommand(t, NewRankCmd(), append([]string{"--store", b.store}, args...)...); err == nil || !strings.Contains(err.Error(), want) || out != "" || b.calls.Load() != calls {
			t.Errorf("%v: want a refusal with %q, got %q, %v", args, want, out, err)
		}
	}
	t.Chdir(t.TempDir())
	if _, err := runCommand(t, NewRankCmd(), "--store", b.store); err == nil || !strings.Contains(err.Error(), "--lineup is needed") {
		t.Errorf("outside a project: got %v", err)
	}
	if _, err := runCommand(t, NewRankCmd(), "--store", b.store, "--lineup", b.lineup); err == nil || !strings.Contains(err.Error(), "or of a single step") {
		t.Errorf("outside a project with a line-up: got %v", err)
	}
}

func TestRank_ARealPackShowsNoAnswer(t *testing.T) {
	b := newRankBench(t, carelessModel)
	b.change(t, casesDir+"/new/line-not-named/case.yaml", "data: invented", "data: real")
	out, err := b.run(t, "--profile", "big")
	if err != nil || strings.Count(out, `"passed":false`) != 1 || strings.Contains(out, `"text"`) {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestRank_ARealPackShowsNamesAndCountsAlone(t *testing.T) {
	const secret = "Quillhaven"
	refused := strings.Replace(chairsDamaged, "cracked leg", secret, 1)
	for name, tt := range map[string]struct{ rule, onFail, answer, real, invented string }{
		"a recorded sentence": {`return {"faults": ["said " + line["remark"] for line in answer["lines"]]}`, "record", refused,
			`"recorded_faults":[{"check":"by a rule","items":2}]`, `"sentences":["said ` + secret + `","said "]`},
		"a sentence sent back": {`return {"faults": [answer["lines"][0]["remark"], "odd"]}`, "retry", refused,
			`"faults":["by a rule (2)"]}],"error":"no answer accepted, tries: 2"}`, `the last: ` + secret + `; odd`},
		"a word of another shape": {`return {"faults": []}`, "retry", strings.Replace(refused, `"damaged"`, `"`+secret+`"`, 1),
			`"faults":["the answer did not have the agreed shape (1)"]}],"error":"no answer accepted, tries: 2"}`, `agreed shape: $.lines[0].state: \"` + secret},
		"standard error of a rule": {`raise ValueError(answer["lines"][0]["remark"])`, "record", refused,
			`rules.py by_a_rule: exit status 1"}`, "ValueError: " + secret},
		"what a rule returned": {`return {"faults": answer["lines"][0]["remark"]}`, "record", refused,
			`rules.py by_a_rule: the output is not {\"faults\": [sentence, ...]}"}`, secret},
		"the body of a refusal": {`return {"faults": []}`, "record", "", `"answers":[],"error":"a call failed: HTTP 418"}`, "HTTP 418: about " + secret},
	} {
		for _, data := range []string{"real", "invented"} {
			b := newRankBench(t, func(string, string) string { return tt.answer })
			b.refusal = "about " + secret
			rules := "def by_a_rule(input, answer):\n    \"\"\"A rule.\"\"\"\n    " + tt.rule + "\n"
			if err := b.putRules(rules); err != nil {
				t.Fatal(err)
			}
			b.change(t, "step.yaml", "checks:\n", "checks:\n  - {name: by a rule, on_fail: "+tt.onFail+", rule: by_a_rule}\n")
			b.change(t, casesDir+"/new/line-not-named/case.yaml", "data: invented", "data: "+data)
			out, _ := b.run(t, "--profile", "small", "--case", "line-not-named")
			if data == "invented" {
				if !strings.Contains(out, tt.invented) {
					t.Errorf("%s, invented: want %s in\n%s", name, tt.invented, out)
				}
			} else if strings.Contains(out, secret) || !strings.Contains(out, tt.real) {
				t.Errorf("%s: want %s and no word of an answer in\n%s", name, tt.real, out)
			}
		}
	}
}

func TestRank_NoPageOfARealPackInARepository(t *testing.T) {
	b, root := rankProject(t, rightAnswer)
	const caseFile = "tests/prompts/sort/new/line-not-named/case.yaml"
	text, err := os.ReadFile(filepath.Join(root, caseFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(root, caseFile), []byte(strings.Replace(string(text), "data: invented", "data: real", 1)), 0o600),
		os.Mkdir(filepath.Join(root, ".git"), 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, args := range [][]string{
		{"--write"}, {"later", "--write"}, // the page of the project shows every prompt
		{"group/1-sort/sort", "--profile", "small", "--ranking", filepath.Join(root, "ranking.md")},
	} {
		out, err := runCommand(t, NewRankCmd(), append([]string{"--store", b.store}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "git work tree") || out != "" || b.calls.Load() != 0 {
			t.Errorf("%v: want a refusal and no call, got %v after %d calls", args, err, b.calls.Load())
		}
	}
	outside := t.TempDir()
	for name, target := range map[string]string{"a link to a page": "page.md", "a link to a page not written yet": "none.md"} {
		if err := os.WriteFile(filepath.Join(root, "page.md"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(outside, target)
		if err := os.Symlink(filepath.Join(root, target), link); err != nil {
			t.Skip(err)
		}
		if _, err := runCommand(t, NewRankCmd(), "--store", b.store, "group/1-sort/sort", "--profile", "small", "--ranking", link); err == nil || !strings.Contains(err.Error(), "git work tree") {
			page, _ := os.ReadFile(filepath.Join(root, target))
			t.Errorf("%s: want a refusal, got %v and in the repository %d bytes", name, err, len(page))
		}
	}
	for range 2 { // the second time the page is there
		if _, err := runCommand(t, NewRankCmd(), "--store", b.store, "group/1-sort/sort", "--profile", "small", "--ranking", b.ranking); err != nil {
			t.Errorf("a page elsewhere: %v", err)
		}
	}
	if _, err := runCommand(t, NewRankCmd(), "--store", b.store, "later/3-look/look", "--ranking", filepath.Join(root, "ranking.md")); err != nil {
		t.Errorf("a page of invented cases: %v", err)
	}
}

func TestRank_ARuleThatCannotBeRunIsRefusedBeforeAnyCall(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	if err := b.putRules("def remarks(answer):\n    \"\"\"A rule.\"\"\"\n"); err != nil {
		t.Fatal(err)
	}
	b.change(t, "step.yaml", "checks:\n", "checks:\n  - {name: by a rule, on_fail: record, rule: remarks}\n")
	const want = "remarks takes answer: a check gives it input and answer"
	if _, err := b.run(t); err == nil || !strings.Contains(err.Error(), want) || b.calls.Load() != 0 {
		t.Errorf("rank: got %v after %d calls", err, b.calls.Load())
	}
	if _, err := runCommand(t, NewCallCmd(), "--step", b.stepDir, "--lineup", b.lineup, "--data", "invented", "-i", filepath.Join(b.stepDir, "input.jsonl")); err == nil || !strings.Contains(err.Error(), want) || b.calls.Load() != 0 {
		t.Errorf("call --step: got %v after %d calls", err, b.calls.Load())
	}
}

func TestRank_ADraftIsMeasuredAndItsAnswersStayWhenItIsSealed(t *testing.T) {
	b := newRankBench(t, rightAnswer)
	b.change(t, "new.md", "note", "slip")
	out, err := b.run(t, "--profile", "small")
	if err != nil || b.calls.Load() != 2 || strings.Count(out, `"sealed":false,"passed":true`) != 2 {
		t.Fatalf("got %v after %d calls\n%s", err, b.calls.Load(), out)
	}
	if out, err := b.run(t, "--profile", "small", "--ranking", b.ranking); err == nil || !strings.Contains(err.Error(), "delivery-note is a draft") ||
		!strings.Contains(err.Error(), "raise the version and run cheapshot seal") || out != "" {
		t.Errorf("a page of a draft: got %q, %v", out, err)
	}

	b.change(t, "step.yaml", "version: 1", "version: 2")
	if _, err := runCommand(t, NewSealCmd(), b.stepDir); err != nil {
		t.Fatal(err)
	}
	out, err = b.run(t, "--profile", "small", "--ranking", b.ranking)
	if err != nil || b.calls.Load() != 2 || strings.Count(out, `"sealed":true,"passed":true`) != 2 || strings.Count(out, `"from_store":true`) != 2 || !strings.Contains(b.page(t), "prompt version 2 (`") {
		t.Errorf("the sealed draft: got %v after %d calls\n%s", err, b.calls.Load(), out)
	}
}

func TestRank_NoPageOfAProjectWithADraft(t *testing.T) {
	b, root := rankProject(t, rightAnswer)
	t.Chdir(root)
	if err := os.WriteFile("later/3-look/look/new.md", []byte("Look again."), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"group", "later"} { // the project's page shows the prompts that are not asked too
		if _, err := runCommand(t, NewRankCmd(), "--store", b.store, folder, "--write"); err == nil || !strings.Contains(err.Error(), "look is a draft") || b.calls.Load() != 0 {
			t.Errorf("%s: got %v after %d calls", folder, err, b.calls.Load())
		}
	}
	if out, err := runCommand(t, NewRankCmd(), "--store", b.store); err != nil || strings.Count(out, `"sealed":false`) != 2 || strings.Count(out, `"sealed":true`) != 6 {
		t.Errorf("got %v\n%s", err, out)
	}
}

// The pages are written by rank and read by test: neither may lose the other's words.
func TestTest_SaysWhereTheRankingPagesAreBehind(t *testing.T) {
	b := newRankBench(t, func(model, _ string) string {
		if model == "m-big" {
			return `{"advice":"Leave the bed alone."}`
		}
		return `{"advice":"Water the leeks."}`
	})
	b.changeLineup(t, "{extraction: big, judgement: other}", "{extraction: big, judgement: small}")
	b.changeLineup(t, "{extraction: small, judgement: other}", "{extraction: small, judgement: big}")
	b.changeLineup(t, "model: m-small, call: openai-compatible, connection: my-server", "model: m-small, call: openai-compatible, connection: my-server, settings: {a: 'x|y'}")
	lineup, err := os.ReadFile(b.lineup)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	const prompt = "garden/2-advice/advise"
	for _, path := range []string{"garden/2-advice", "garden/records.json", "rules", "shared", "tests/prompts", "tests/runs/advice-first.json"} {
		from := filepath.Join("..", "step", "testdata", "project", path)
		if info, err := os.Stat(from); err != nil {
			t.Fatal(err)
		} else if info.IsDir() {
			err = os.CopyFS(filepath.Join(root, path), os.DirFS(from))
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		text, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o700), os.WriteFile(filepath.Join(root, path), text, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	for path, text := range map[string]string{
		"pipeline.yaml": "- retry: {text: shared/retry.md, times: 1}\n- workflow: garden/2-advice\n", "lineup.yaml": string(lineup), "README.md": "<!-- diagram: start --><!-- diagram: end -->\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runCommand(t, NewSealCmd(), prompt); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewRankCmd(), "--store", b.store, "--write", "--draws", "3"); err != nil {
		t.Fatal(err)
	}
	if out, err := runCommand(t, NewTestCmd(), "--write"); err != nil || strings.Contains(out, "NOTICE") {
		t.Errorf("pages just written: got %v\n%s", err, out)
	}

	for _, tt := range []struct{ file, old, changed, want string }{
		{"ranking.md", "**0 of 1 (0–0), under 1 s**", "**1 of 1 (0–1), under 1 s**", "NOTICE ranking.md and " + prompt + "/ranking.md differ on form only: big (1 of 1 (0–1), under 1 s against 0 of 1 (0–0), under 1 s). Write both"},
		{"ranking.md", "| only |", "| all |", "differ on form only: big (– against 0 of 1 (0–0), under 1 s), small (– against 1 of 1 (1–1), under 1 s)."},
		{"tests/prompts/advise/only/a-dry-bed/case.yaml", "fault: A dry", "fault: One dry", "NOTICE " + prompt + "/ranking.md is behind its test cases: they are (`"},
	} {
		text, err := os.ReadFile(tt.file)
		if err != nil || !strings.Contains(string(text), tt.old) {
			t.Fatalf("%s should hold %q: %v\n%s", tt.file, tt.old, err, text)
		}
		if err := os.WriteFile(tt.file, []byte(strings.Replace(string(text), tt.old, tt.changed, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := runCommand(t, NewTestCmd()); err != nil || !strings.Contains(out, tt.want) {
			t.Errorf("want %q and no failure, got %v\n%s", tt.want, err, out)
		}
		if err := os.WriteFile(tt.file, text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
