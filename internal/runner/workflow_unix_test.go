//go:build unix

package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/step"
)

const project = "../step/testdata/project"

// garden runs the project's chain or one of its workflows on a script in place of a command.
type garden struct {
	command, log, store, out string
	ctx                      context.Context
	timeout                  time.Duration
	isApart                  bool // each form has a profile of its own
}

func inGardenOfEach(t *testing.T, test func(t *testing.T, g *garden)) {
	for _, command := range commands() {
		t.Run(command, func(t *testing.T) { test(t, newGarden(t, command)) })
	}
}

func newGarden(t *testing.T, command string) *garden {
	t.Helper()
	standIn, err := filepath.Abs("testdata/garden")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", standIn+string(os.PathListSeparator)+os.Getenv("PATH"))
	log := filepath.Join(useHome(t), agyToken)
	return &garden{command: command, log: log, store: t.TempDir(), out: filepath.Join(t.TempDir(), "out.json"), ctx: t.Context(), timeout: time.Minute}
}

func (g *garden) run(t *testing.T, chain *step.Chain, given string) error {
	t.Helper()
	in := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(in, []byte(given), 0o600); err != nil {
		t.Fatal(err)
	}
	targets := make(map[*step.Step]*config.Target)
	for _, s := range chain.Prompts() {
		targets[s] = commandTarget(g.command, g.timeout)
		targets[s].Name, targets[s].Maker = "for-"+s.Name, "acme"
		targets[s].Settings = map[string]any{"effort": "high"}
		if g.isApart {
			targets[s].Name, targets[s].Model = "for-"+s.Name+"-"+s.Form, "model-"+s.Form
		}
	}
	return RunChain(g.ctx, chain, targets, g.store, false, in, g.out, ownVersion)
}

// logged returns the stand-in's log, line by line.
func (g *garden) logged(t *testing.T) []string {
	t.Helper()
	log, err := os.ReadFile(g.log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(log)), "\n")
}

// calls returns the inputs the model was given since the last look, sorted.
func (g *garden) calls(t *testing.T) (calls []string) {
	t.Helper()
	for _, line := range g.logged(t) {
		if _, input, isCall := strings.Cut(line, "{"); isCall {
			calls = append(calls, "{"+input)
		}
	}
	if err := os.WriteFile(g.log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	slices.Sort(calls)
	return calls
}

func (g *garden) read(t *testing.T, path string, into any) {
	t.Helper()
	text, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(text, into)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// did returns what each step did, workflow by workflow.
func (g *garden) did(t *testing.T) (did []string, run string) {
	t.Helper()
	path := strings.TrimSuffix(g.out, ".json") + ".run.json"
	var record struct {
		Version   string `json:"cheapshot_version"`
		Lineup    string
		Workflows []step.WorkflowRun
	}
	g.read(t, path, &record)
	if record.Version != ownVersion {
		t.Errorf("the record is of version %q", record.Version)
	}
	for _, w := range record.Workflows {
		for i := range w.Steps {
			did = append(did, w.Steps[i].Did)
		}
	}
	text, _ := os.ReadFile(path)
	return did, string(text)
}

func loadGarden(t *testing.T) *step.Chain {
	t.Helper()
	chain, err := step.LoadChain(t.Context(), project, "garden")
	if err != nil {
		t.Fatal(err)
	}
	return chain
}

const (
	beans  = `"text":"The beans are growing.","unread":true`
	leeks  = `"text":"Here leeks are wilting.","unread":true`
	walked = `{"beds":[{"id":1,"name":"North wall"},{"id":2,"name":"Gate"}],"notes":[{"bed":1,` + beans + `},{"bed":2,` + leeks + `}],"logs":[],"last_sheet":[],"advice":""}`
)

func TestRunChain_AFirstRunThenAQuietOne(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		if err := g.run(t, loadGarden(t), walked); err != nil {
			t.Fatal(err)
		}
		isOther := func(line string) bool { return line != "version" }
		if read := slices.DeleteFunc(g.logged(t), isOther); len(read) != 1 {
			t.Errorf("want the version read once for the three calls, got %d times", len(read))
		}
		// The second workflow is given the sheet of the first.
		want := []string{
			`{"bed": {"id": 1, "name": "North wall"}, "note": "The beans are growing."}`,
			`{"bed": {"id": 2, "name": "Gate"}, "note": "Here leeks are wilting."}`,
			`{"sheet": "1 North wall\n  beans [well] beans are growing", "gone": []}`,
		}
		if calls := g.calls(t); !slices.Equal(calls, want) {
			t.Errorf("got the calls %q", calls)
		}
		var back map[string]json.RawMessage
		g.read(t, g.out, &back)
		if len(back) != 3 || string(back["advice"]) != `"Water them."` || !strings.Contains(string(back["logs"]), `"quote": "leeks are wilting"`) {
			t.Errorf("got %s", back)
		}
		did, run := g.did(t)
		if !slices.Equal(did, []string{"ran", "ran", "ran", "ran", "ran", "ran", "ran"}) {
			t.Errorf("got %v", did)
		}
		for _, part := range []string{`"lineup": "main"`, `"workflow": "1-bed-log"`, `"workflow": "2-advice"`, `"workflow.yaml": "`, `"rules/bed_log.py": "`, `"rules/beds.py": "`, `"sheet.yaml": "`, `"form": "new"`, `"tries": 1`, `"recorded_faults": []`, `"profile": "for-read-bed"`, `"profile": "for-advise"`} {
			if !strings.Contains(run, part) {
				t.Errorf("want %s in\n%s", part, run)
			}
		}

		back["beds"], back["notes"] = json.RawMessage(`[{"id":1,"name":"North wall"},{"id":2,"name":"Gate"}]`), json.RawMessage(`[]`)
		given, _ := json.Marshal(back)
		var before, after any
		g.read(t, g.out, &before)
		if err := g.run(t, loadGarden(t), string(given)); err != nil {
			t.Fatal(err)
		}
		g.read(t, g.out, &after)
		if calls := g.calls(t); calls != nil || !reflect.DeepEqual(before, after) {
			t.Errorf("a quiet run made the calls %q and handed back %v, want %v", calls, after, before)
		}
		// The readings are not there, so the rule that enters them is skipped, and so is the one for the advice.
		if did, _ := g.did(t); !slices.Equal(did, []string{"ran", "made no call", "skipped", "ran", "ran", "made no call", "skipped"}) {
			t.Errorf("got %v", did)
		}
	})
}

func TestRunChain_AnAnswerIsSentBackOnceAndAccepted(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		if err := g.run(t, loadGarden(t), strings.Replace(walked, "Here leeks", "Smudged: smudged leeks", 1)); err != nil {
			t.Fatal(err)
		}
		calls := g.calls(t)
		if len(calls) != 4 || !strings.Contains(calls[1], `"faults_in_last_answer": ["a plant grows or wilts"]`) {
			t.Errorf("got %q", calls)
		}
		// The draw is named by each of the three calls and the four answers.
		if _, run := g.did(t); strings.Count(run, `"draw": 1`) != 7 || strings.Count(run, `"tries": 2`) != 1 || strings.Count(run, `"tries": 1`) != 2 {
			t.Errorf("got %s", run)
		}
	})
}

func TestRunChain_TheRecordSaysWhatEveryAnswerUsed(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		if err := g.run(t, loadGarden(t), walked); err != nil {
			t.Fatal(err)
		}
		// The first bed is as it was, the second one's answer is sent back once, and the advice is on a new sheet.
		if err := g.run(t, loadGarden(t), strings.Replace(walked, "Here leeks are wilting", "The smudged leeks are growing", 1)); err != nil {
			t.Fatal(err)
		}
		_, run := g.did(t)
		var record struct {
			Workflows []struct{ Steps []json.RawMessage }
		}
		if err := json.Unmarshal([]byte(run), &record); err != nil {
			t.Fatal(err)
		}
		var asked []string
		for _, w := range record.Workflows {
			for _, s := range w.Steps {
				var line bytes.Buffer
				if err := json.Compact(&line, s); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(line.String(), `"calls"`) {
					text := regexp.MustCompile(`"latency_ms":[1-9]\d*`).ReplaceAllString(line.String(), `"latency_ms":N`)
					asked = append(asked, regexp.MustCompile(`"[0-9a-f]{64}"`).ReplaceAllString(text, `"FP"`))
				}
			}
		}
		reported, cost, version := "", func(int) string { return "" }, `,"command_version":"1.2.3 (stand-in)"`
		if g.command == config.CallClaude {
			reported, cost = `"reported_model":"stand-in-1",`, func(cents int) string { return fmt.Sprintf(`,"cost_usd":0.0%d`, cents) }
		}
		want := []string{
			`{"title":"Read each bed's unread note","did":"ran","prompt":{"name":"read-bed","version":1,"sealed":false,"fingerprints":{"new":"FP","update":"FP"}},"profile":"for-read-bed","model":"model-asked","maker":"acme","call":"` + g.command + `","settings":{"effort":"high"},"calls":[` +
				`{"form":"new","draw":1,"tries":1,"recorded_faults":[],"answers":[` +
				`{"draw":1,` + reported + `"usage":{"input_tokens":30,"output_tokens":7}` + cost(1) + version + `,"latency_ms":N,"from_store":true}]},` +
				`{"form":"new","draw":1,"tries":2,"recorded_faults":[],"answers":[` +
				`{"draw":1,` + reported + `"usage":{"input_tokens":30,"output_tokens":7}` + cost(1) + version + `,"latency_ms":N,"from_store":false},` +
				`{"draw":1,` + reported + `"usage":{"input_tokens":40,"output_tokens":7}` + cost(2) + version + `,"latency_ms":N,"from_store":false}]}]}`,
			`{"title":"Ask for advice when the sheet has changed","did":"ran","prompt":{"name":"advise","version":1,"sealed":false,"fingerprints":{"only":"FP"}},"profile":"for-advise","model":"model-asked","maker":"acme","call":"` + g.command + `","settings":{"effort":"high"},"calls":[` +
				`{"form":"only","draw":1,"tries":1,"recorded_faults":[],"answers":[` +
				`{"draw":1,` + reported + `"command_version":"1.2.3 (stand-in)","latency_ms":N,"from_store":false}]}]}`,
		}
		if !slices.Equal(asked, want) {
			t.Errorf("got\n%s\nwant\n%s", strings.Join(asked, "\n"), strings.Join(want, "\n"))
		}
	})
}

func TestRunChain_TwoFormsOfAPromptAreAskedOnTheirOwnProfiles(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		g.isApart = true
		// The gate has been read before, so its note is an update.
		given := strings.Replace(walked, `"logs":[]`, `"logs":[{"bed":2,"plants":[{"plant":"leeks","state":"growing","quote":"leeks are growing"}]}]`, 1)
		if err := g.run(t, loadGarden(t), given); err != nil {
			t.Fatal(err)
		}
		var record struct {
			Workflows []struct {
				Steps []struct {
					Prompt struct{ Name string }
					step.Asked
					Calls []struct {
						Form string
						step.Asked
					}
				}
			}
		}
		g.read(t, strings.TrimSuffix(g.out, ".json")+".run.json", &record)
		var asked []string
		for _, w := range record.Workflows {
			for _, s := range w.Steps {
				for _, c := range s.Calls {
					asked = append(asked, fmt.Sprintf("%s: %s %s; %s: %s %s", s.Prompt.Name, s.Profile, s.Model, c.Form, c.Profile, c.Model))
				}
			}
		}
		if want := []string{
			"read-bed:  ; new: for-read-bed-new model-new", "read-bed:  ; update: for-read-bed-update model-update",
			"advise: for-advise-only model-only; only:  ", // one profile answered the step, which names it once
		}; !slices.Equal(asked, want) {
			t.Errorf("got %q", asked)
		}

		for _, line := range g.lines(t) {
			var c struct{ Step, Form, Profile, Model string }
			if err := json.Unmarshal([]byte(line), &c); err != nil || c.Profile != "for-"+c.Step+"-"+c.Form || c.Model != "model-"+c.Form {
				t.Errorf("got %+v, %v", c, err)
			}
		}
		for form, model := range map[string]string{"new": "model-new", "update": "model-update"} {
			files, _ := filepath.Glob(filepath.Join(g.store, "read-bed", form, "*", "*", "for-read-bed-"+form+".*.1.json"))
			var stored storedAnswer
			if len(files) != 1 {
				t.Fatalf("form %s: got the files %v", form, files)
			}
			g.read(t, files[0], &stored)
			if stored.Model != model || stored.Form != form {
				t.Errorf("got %+v", stored)
			}
		}
	})
}

func TestRunChain_ASecondFailureStopsTheRunAndTheNextAsksThatCallAgain(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		torn := strings.Replace(walked, "Here leeks", "Torn, torn: leeks", 1)
		err := g.run(t, loadGarden(t), torn)
		if err == nil || !strings.Contains(err.Error(), `1-bed-log: "Read each bed's unread note": read-bed, form new, call 2 of 2: no answer accepted, tries: 2, the last: a plant grows or wilts`) {
			t.Errorf("got %v", err)
		}
		if calls := g.calls(t); len(calls) != 3 {
			t.Errorf("want one call for the first bed and two for the second, got %q", calls)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(g.out), "*")); len(left) != 1 || filepath.Base(left[0]) != "out.calls.jsonl" {
			t.Errorf("nothing but the lines of the calls should be written, got %v", left)
		}
		if files := storedFiles(t, &Answers{dir: g.store}); len(files) != 3 {
			t.Errorf("want three answers in the store, got %v", files)
		}

		err = g.run(t, loadGarden(t), torn)
		if calls := g.calls(t); err == nil || len(calls) != 2 || !strings.Contains(calls[0], "Torn") || !strings.Contains(calls[1], "Torn") {
			t.Errorf("want the torn note alone asked again and refused twice more, got %v after %q", err, calls)
		}
		if err := os.WriteFile(g.log, []byte("glued\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := g.run(t, loadGarden(t), torn); err != nil {
			t.Fatal(err)
		}
		if calls := g.calls(t); len(calls) != 2 || !strings.Contains(calls[0], "Torn") || !strings.Contains(calls[1], `"sheet"`) {
			t.Errorf("want the torn note and the advice alone, got %q", calls)
		}
		_, run := g.did(t)
		// A draw is named by the call and by each answer: the torn note's by the third, and by the four refused before.
		for part, want := range map[string]int{`"draw": 1`: 6, `"draw": 2`: 2, `"draw": 3`: 2, `"tries": 1`: 3, `"from_store": true`: 5, `"from_store": false`: 2} {
			if got := strings.Count(run, part); got != want {
				t.Errorf("want %d times %s, got %d in %s", want, part, got, run)
			}
		}
		if err := g.run(t, loadGarden(t), torn); err != nil || g.calls(t) != nil {
			t.Errorf("want the accepted third answer from the store, got %v", err)
		}
	})
}

// The stand-in begins its log line before it sleeps, so two lines say that two calls are in flight.
func (g *garden) signalAtTwoCalls(t *testing.T, count int) {
	t.Helper()
	ctx, end := StopOnSignal()
	t.Cleanup(end)
	g.ctx = ctx
	go func() {
		for started := 0; started < 2; time.Sleep(10 * time.Millisecond) {
			log, _ := os.ReadFile(g.log)
			started = strings.Count(string(log), "{")
		}
		for range count {
			_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
			time.Sleep(200 * time.Millisecond) // two signals at once can arrive as one
		}
	}()
}

const threeBeds = `{"beds":[{"id":1,"name":"North wall"},{"id":2,"name":"Gate"},{"id":3,"name":"Shed"}],"notes":[{"bed":1,"text":"PACE: beans are growing.","unread":true},{"bed":2,"text":"PACE: leeks are wilting.","unread":true},{"bed":3,"text":"Peas are growing.","unread":true}],"logs":[],"last_sheet":[],"advice":""}`

func TestRunChain_AStopLetsTheCallsInFlightFinish(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		g.signalAtTwoCalls(t, 1)
		slow := strings.ReplaceAll(threeBeds, "PACE", "Slow")
		if err := g.run(t, loadGarden(t), slow); !errors.Is(err, errStopped) {
			t.Errorf("got %v", err)
		}
		if calls, files := g.calls(t), storedFiles(t, &Answers{dir: g.store}); len(calls) != 2 || len(files) != 2 {
			t.Errorf("want the two calls in flight made and stored, and no other, got %q and %v", calls, files)
		}
		g.ctx = t.Context()
		if err := g.run(t, loadGarden(t), slow); err != nil {
			t.Fatal(err)
		}
		if calls := g.calls(t); len(calls) != 2 || !strings.Contains(calls[0], "Peas") || !strings.Contains(calls[1], `"sheet"`) {
			t.Errorf("want the third bed and the advice alone, got %q", calls)
		}
	})
}

func TestRunChain_ASecondSignalEndsTheCallsInFlight(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		g.signalAtTwoCalls(t, 2)
		start := time.Now()
		if err := g.run(t, loadGarden(t), strings.ReplaceAll(threeBeds, "PACE", "Asleep")); err == nil || time.Since(start) > 20*time.Second {
			t.Errorf("got %v after %s", err, time.Since(start))
		}
		if files := storedFiles(t, &Answers{dir: g.store}); files != nil {
			t.Errorf("got %v", files)
		}
		for _, line := range g.logged(t) {
			if !strings.Contains(line, "{") {
				continue
			}
			var pid, group int
			if _, err := fmt.Sscan(line, &pid, &group); err != nil || pid != group || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				t.Errorf("process %d of group %d should lead its own group and be gone: %v", pid, group, err)
			}
		}
	})
}

func TestRunChain_EveryAnswerTheStoreDoesNotTakeIsSaved(t *testing.T) {
	g := newGarden(t, config.CallClaude)
	t.Setenv("TMPDIR", t.TempDir())
	var both sync.WaitGroup
	both.Add(2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		both.Done()
		both.Wait()
		_ = os.Chmod(g.store, 0o500) //nolint:gosec // a folder needs the bit to be entered
		_, _ = io.WriteString(w, openAIAnswer("stop", `{"plants":[]}`))
	}))
	defer srv.Close()
	t.Cleanup(func() { _ = os.Chmod(g.store, 0o700) }) //nolint:gosec // as above
	target, _ := stepServer(t, "openai")
	target.BaseURL, target.Concurrency = srv.URL, 2
	in := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(in, []byte(walked), 0o600); err != nil {
		t.Fatal(err)
	}
	chain, targets := loadGarden(t), make(map[*step.Step]*config.Target)
	for _, s := range chain.Prompts() {
		targets[s] = target
	}
	err := RunChain(t.Context(), chain, targets, g.store, false, in, g.out, ownVersion)
	if err == nil {
		t.Fatal("the run should fail")
	}
	paths := regexp.MustCompile(`\S+cheapshot-unwritten-\S+\.jsonl`).FindAllString(err.Error(), -1)
	if len(paths) != 2 || paths[0] == paths[1] || !strings.Contains(err.Error(), "could not be stored") {
		t.Fatalf("want two files named, got %v", err)
	}
	for _, path := range paths {
		var saved storedAnswer
		g.read(t, path, &saved)
		if saved.Text != `{"plants":[]}` || saved.Step != "read-bed" || saved.Input == "" {
			t.Errorf("%s holds %+v", path, saved)
		}
	}
}

func TestStoreThatTakesNothing_StopsAfterOneCall(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	good := openAIAnswer("stop", exampleAnswer)
	readOnly := func() string {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // a folder needs the bit to be entered
			t.Fatal(err)
		}
		return dir
	}

	target, bodies := stepServer(t, "openai", good, good, good)
	pack := examplePack(t)
	var in strings.Builder
	for id := range 3 {
		fmt.Fprintf(&in, `{"id":"%d","input":%s}`+"\n", id, strings.Replace(exampleInput, "lamps", fmt.Sprintf("lamps %d", id), 1))
	}
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in")
	if err := os.WriteFile(inPath, []byte(in.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RunStep(t.Context(), target, pack.Step, &Answers{dir: readOnly()}, 1, inPath, filepath.Join(dir, "out"))
	if err != nil || result.Failed != 1 || result.Succeeded != 0 || len(*bodies) != 1 {
		t.Errorf("call --step: got %+v, %v after %d calls", result, err, len(*bodies))
	}

	target, bodies = stepServer(t, "openai", good, good, good, good)
	var out strings.Builder
	_, err = Rank(t.Context(), []*Contest{{Forms: []*FormContest{{Pack: pack, Targets: []*config.Target{target}}}}}, readOnly(), "", "", 2, &out)
	if err == nil || len(*bodies) != 1 || strings.Count(out.String(), "could not be stored") != 1 {
		t.Errorf("rank: got %v after %d calls and\n%s", err, len(*bodies), out.String())
	}
}

func TestRunChain_RefusedBeforeAnyCall(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		if err := g.run(t, loadGarden(t), strings.Replace(walked, `"advice":""`, `"advise":""`, 1)); err == nil || !strings.Contains(err.Error(), `"advice" is missing`) {
			t.Errorf("a record nobody gives: got %v", err)
		}
		if err := os.WriteFile(g.out+".partial", []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := g.run(t, loadGarden(t), walked); err == nil || !strings.Contains(err.Error(), "left by an earlier run") {
			t.Errorf("a file that cannot be written: got %v", err)
		}
		if calls := g.calls(t); calls != nil {
			t.Errorf("got the calls %q", calls)
		}
	})
}
