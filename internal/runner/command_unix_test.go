//go:build unix

package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// useStandIns puts the scripts of testdata in place of the real commands, which no test may start.
func useStandIns(t *testing.T) (home string) {
	t.Helper()
	standIns, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", standIns+":/usr/bin:/bin")
	return useHome(t)
}

// useHome makes a home that is signed in to agy.
func useHome(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	for _, dir := range []string{agyState, ".gemini/config"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, agyToken), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home
}

// commands leaves agy out where it is refused.
func commands() []string {
	if fenceFault() != nil {
		return []string{config.CallClaude}
	}
	return []string{config.CallClaude, config.CallAgy}
}

func needsFence(t *testing.T) {
	t.Helper()
	if fault := fenceFault(); fault != nil {
		t.Skip("agy is refused here: ", fault)
	}
}

func commandTarget(call string, timeout time.Duration) *config.Target {
	return &config.Target{
		Call:           call,
		Lineup:         "main",
		ResolvedConfig: config.ResolvedConfig{Name: "test", Model: "model-asked", Concurrency: 2, Timeout: timeout, LateTrace: 1_000_000},
	}
}

func TestCommandCaller_Behaviours(t *testing.T) {
	useStandIns(t)
	for _, call := range commands() {
		usageText := `"usage":{"input_tokens":234,"cache_read_tokens":200,"output_tokens":7}`
		reported, cost, costOfFailed, version := "", "", "", `,"command_version":"1.2.3 (stand-in)"`
		if call == config.CallClaude {
			usageText = `"usage":{"input_tokens":234,"cache_read_tokens":200,"cache_write_tokens":30,"output_tokens":7}`
			reported, cost, costOfFailed = `"reported_model":"model-reported",`, `,"cost_usd":0.0123`, `,"cost_usd":0.0456`
		}
		name := strings.TrimSuffix(call, "-command")
		for _, tt := range []struct {
			behaviour string
			timeout   time.Duration
			want      []string
		}{
			{"good", time.Minute, []string{`{"id":"a","model":"model-asked","text":"fine",` + reported + usageText + cost + version + `}`}},
			{"exit", time.Minute, []string{`"error":"` + name + `: exit status 3; `, "stderr: not logged in"}},
			{"reported", time.Minute, []string{`"error":"` + name + `: exit status 1; `, "limit reached", usageText + costOfFailed + version}},
			{"hang", 300 * time.Millisecond, []string{`"error":"` + name + `: no answer within 300ms; it `, "; a store (--store) would have kept what it had written\""}},
			{"shape", time.Minute, []string{`"error":"` + name + `: no result in the output: Welcome!`}},
			{"empty", time.Minute, []string{`"error":"` + name + `: no answer text in: `}},
		} {
			t.Run(name+" "+tt.behaviour, func(t *testing.T) {
				start := time.Now()
				line, result := runOneCall(t, commandTarget(call, tt.timeout), tt.behaviour)
				for _, want := range tt.want {
					if !strings.Contains(line, want) {
						t.Errorf("want %s in the line, got %s", want, line)
					}
				}
				if failed := result.Err() != nil; failed != (tt.behaviour != "good") {
					t.Errorf("exit error: %v", result.Err())
				}
				if took := time.Since(start); took > 10*time.Second {
					t.Errorf("the call took %s", took)
				}
			})
		}
	}
}

func TestCommandCaller_CommandLine(t *testing.T) {
	home := useStandIns(t)
	t.Setenv("OPENAI_API_KEY", "secret")
	const agent = "---\nname: cheapshot\ndescription: Answers one request.\nmainAgent: true\nexcludeDefaultComponents: true\ntools: [finish]\n---\n\nAnswer.\n"
	wants := map[string]struct {
		args         []string
		stdin, agent string
	}{
		config.CallClaude: {[]string{
			"-p", "--system-prompt", "Answer.", "--model", "model-asked", "--tools", "", "--strict-mcp-config",
			"--setting-sources", "", "--no-session-persistence", "--output-format", "stream-json", "--verbose",
		}, "good", ""},
		config.CallAgy: {[]string{
			"-p", "good", "--agent", "cheapshot", "--model", "model-asked", "--no-server", "--sandbox", "--disable-slash-commands",
			"--output-format", "json", "--print-timeout", "60s",
		}, "", agent},
	}
	for _, call := range commands() {
		want, target := wants[call], commandTarget(call, time.Minute)
		runOneCall(t, target, "good")
		if args := givenArgs(t, home); !slices.Equal(args, want.args) {
			t.Errorf("%s was started with\n%q, want\n%q", call, args, want.args)
		}
		if stdin := readLog(t, home, "stdin"); stdin != want.stdin {
			t.Errorf("%s: stdin %q, want %q", call, stdin, want.stdin)
		}
		if want.agent != "" && readLog(t, home, "agent") != want.agent {
			t.Errorf("%s: the agent file holds %q", call, readLog(t, home, "agent"))
		}
		if files := readLog(t, home, "files"); files != "0\n" {
			t.Errorf("%s: the folder it started in should be empty, got %s files", call, files)
		}
		var inherited []string
		for _, line := range strings.Split(strings.TrimSpace(readLog(t, home, "env")), "\n") {
			// The shell of the stand-in sets the last three itself.
			if name, _, _ := strings.Cut(line, "="); !slices.Contains([]string{"HOME", "USER", "PATH", "TMPDIR", "PWD", "SHLVL", "_"}, name) {
				inherited = append(inherited, name)
			}
		}
		if len(inherited) != 0 {
			t.Errorf("%s inherited %v", call, inherited)
		}

		target.Settings = map[string]any{"effort": "high", "max-turns": 3, "debug": true}
		runOneCall(t, target, "good")
		if args := givenArgs(t, home); !slices.Equal(args, append(slices.Clip(want.args), "--debug", "--effort", "high", "--max-turns", "3")) {
			t.Errorf("%s with settings was started with\n%q", call, args)
		}
	}
}

// A flag the runner gives and a line-up may set too would be on the command line twice.
func TestCommandCaller_NoFlagOfTheRunnerIsASetting(t *testing.T) {
	for call, build := range map[string]func(*config.Target, jsonl.Call) commandLine{config.CallClaude: claudeCommand, config.CallAgy: agyCommand} {
		for _, arg := range append(build(commandTarget(call, time.Minute), jsonl.Call{}).args, "--json-schema") {
			name, isFlag := strings.CutPrefix(arg, "--")
			if !isFlag {
				continue
			}
			path := filepath.Join(t.TempDir(), "lineup.yaml")
			text := "default: l\nlineups: {l: {extraction: p, judgement: p}}\nprofiles: {p: {model: m, call: " + call + ", settings: {" + name + ": x}}}"
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := config.LoadLineup(path); err == nil || !strings.Contains(err.Error(), `profile "p": settings: `+name+" is no setting of "+call) {
				t.Errorf("%s, %s: got %v", call, name, err)
			}
		}
	}
}

func TestCommandCaller_NothingOfACallIsLeft(t *testing.T) {
	home, temp := useStandIns(t), t.TempDir()
	t.Setenv("TMPDIR", temp)
	earlier := filepath.Join(home, agyState, "conversations", "earlier.db")
	if err := os.Mkdir(filepath.Dir(earlier), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(earlier, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, call := range commands() {
		for behaviour, timeout := range map[string]time.Duration{"good": time.Minute, "reported": time.Minute, "exit": time.Minute, "hang": time.Second} {
			runOneCall(t, commandTarget(call, timeout), behaviour)
			var left []string
			for _, root := range []string{home, temp} {
				_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, _ error) error {
					if !entry.IsDir() || strings.Contains(path, "cheapshot-call-") {
						left = append(left, path)
					}
					return nil
				})
			}
			if want := []string{filepath.Join(home, agyToken), earlier}; !slices.Equal(left, want) {
				t.Errorf("%s, %s: want the files that were there before, got %v", call, behaviour, left)
			}
		}
	}
	if text, err := os.ReadFile(earlier); err != nil || string(text) != "earlier" {
		t.Errorf("an earlier conversation should not be touched, got %q, %v", text, err)
	}
}

func TestCommandCaller_AgyWithoutASignInIsNotStarted(t *testing.T) {
	needsFence(t)
	for _, left := range [][]string{nil, {agySession}} {
		signIn(t, useStandIns(t), left...)
		line, result := runOneCall(t, commandTarget(config.CallAgy, time.Minute), "good")
		if !strings.Contains(line, "no sign-in found, `agy login` makes one") || !errors.Is(result.Err(), ErrUnserved) {
			t.Errorf("with %q: got %s, %v", left, line, result.Err())
		}
	}
}

// signIn puts these files in the place of the sign-in in the home.
func signIn(t *testing.T, home string, files ...string) {
	t.Helper()
	if err := os.Remove(filepath.Join(home, agyToken)); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(home, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCommandCaller_AFailureThatEveryCallWouldShare(t *testing.T) {
	useStandIns(t)
	for _, call := range commands() {
		for behaviour, want := range map[string]string{
			"signed out":            notSignedIn,
			"allowance used up":     allowanceUsedUp,
			"a limit at a good end": allowanceUsedUp,
			"throttled":             "",
			"exit":                  "",
		} {
			answers := openTestAnswers(t)
			line, raw := runStoredStep(t, commandTarget(call, time.Minute), "../../examples/delivery-note", answers, 1, strings.Replace(exampleInput, "One lamp broken.", behaviour, 1))
			if len(line.Tries) != 0 || line.Error == "" || len(storedFiles(t, answers)) != 0 {
				t.Errorf("%s, %s: want a failure that is no answer of the model, got %s", call, behaviour, raw)
			}
			said := strings.TrimSuffix(call, "-command") + ": no call is served now, " + want + ": "
			if strings.HasPrefix(line.Error, said) != (want != "") || strings.Contains(line.Error, ErrUnserved.Error()) != (want != "") {
				t.Errorf("%s, %s: got %s", call, behaviour, line.Error)
			}
		}
	}
}

func TestRunCalls_StopsWhereNoCallIsServed(t *testing.T) {
	useStandIns(t)
	for _, call := range commands() {
		for behaviour, wantLines := range map[string]int{"allowance used up": 1, "throttled": 4} {
			target, in, out := commandTarget(call, time.Minute), filepath.Join(t.TempDir(), "in"), filepath.Join(t.TempDir(), "out")
			target.Concurrency = 1
			var text strings.Builder
			for i := range 4 {
				fmt.Fprintf(&text, `{"id":"%d","prompt":"Answer.","input":"%s"}`+"\n", i, behaviour)
			}
			if err := os.WriteFile(in, []byte(text.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := RunCalls(t.Context(), target, in, out)
			if err != nil {
				t.Fatal(err)
			}
			lines, err := os.ReadFile(result.OutputPath)
			if err != nil || strings.Count(string(lines), "\n") != wantLines {
				t.Errorf("%s, %s: want %d lines, got %s, %v", call, behaviour, wantLines, lines, err)
			}
			if err := result.Err(); err == nil || errors.Is(err, ErrUnserved) != (wantLines == 1) || !strings.Contains(err.Error(), "4 of 4 requests did not succeed") {
				t.Errorf("%s, %s: got %v", call, behaviour, err)
			}
		}
	}
}

// What a model writes about limits and sign-ins is an answer.
func TestCommandCaller_TheWordsOfAnAnswerAreNoFailure(t *testing.T) {
	const words = "Please run /login: You've hit your weekly limit, individual quota reached."
	if a, err := parseClaude([]byte(`{"type":"assistant","message":{}}` + "\n" + `{"type":"result","subtype":"success","is_error":false,"result":"` + words + `"}`)); err != nil || a.Text != words {
		t.Errorf("claude: got %+v, %v", a, err)
	}
	if a, err := parseAgy([]byte(`{"status":"SUCCESS","response":"` + words + `"}`)); err != nil || a.Text != words {
		t.Errorf("agy: got %+v, %v", a, err)
	}
}

func TestCommandCaller_AStoredAnswerSaysWhoGaveIt(t *testing.T) {
	useStandIns(t)
	for _, call := range commands() {
		answers, target := openTestAnswers(t), commandTarget(call, time.Minute)
		target.Maker, target.Settings = "acme", map[string]any{"effort": "high"}
		runStoredStep(t, target, "../../examples/delivery-note", answers, 1, strings.Replace(exampleInput, "One lamp broken.", "a null", 1))
		paths := storedFiles(t, answers)
		if len(paths) != 2 {
			t.Fatalf("%s: got %v", call, paths)
		}
		text, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"maker":"acme"`, `"call":"` + call + `"`, `"settings":"{\"effort\":\"high\"}"`, `"command_version":"1.2.3 (stand-in)"`} {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s: want %s in %s", call, want, text)
			}
		}
	}
}

func TestCommandCaller_AnAnswerStoredBeforeSettingsIsFound(t *testing.T) {
	useStandIns(t)
	s, err := step.Load(t.Context(), "../../examples/delivery-note", "new")
	if err != nil {
		t.Fatal(err)
	}
	prompt, input := s.Texts(json.RawMessage(exampleInput))
	prompt, input = step.Fingerprint(prompt, string(s.Answer)), step.Fingerprint(input)
	for _, call := range commands() {
		answers, target := openTestAnswers(t), commandTarget(call, time.Minute)
		path := filepath.Join(answers.dir, "delivery-note", "new", prompt, input, "test."+step.Fingerprint("model-asked")[:12]+".1.json")
		stored := fmt.Sprintf(`{"step":"delivery-note","form":"new","prompt":%q,"input":%q,"profile":"test","model":"model-asked","draw":1,"text":%q,"arrived_at":"2026-12-25T12:00:00Z","latency_ms":9000}`, prompt, input, exampleAnswer)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(stored), 0o600); err != nil {
			t.Fatal(err)
		}
		if line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); !line.FromStore || line.Text != exampleAnswer || line.Version != "" {
			t.Errorf("%s without settings: got %s", call, raw)
		}
		target.Settings = map[string]any{"effort": "high"}
		if line, raw := runStoredStep(t, target, "../../examples/delivery-note", answers, 1, exampleInput); line.FromStore {
			t.Errorf("%s with a setting: got %s", call, raw)
		}
	}
}

func TestCommandCaller_IsGivenTheShape(t *testing.T) {
	home := useStandIns(t)
	for _, call := range commands() {
		runOneStep(t, commandTarget(call, time.Minute), exampleInput)
		args := givenArgs(t, home)
		if i := slices.Index(args, "--json-schema"); i < 0 || i+2 != len(args) || !strings.HasPrefix(args[i+1], `{"type":"object"`) {
			t.Errorf("%s was started with %q", call, args)
		}
	}
}

func TestCommandCaller_ANullIsNoShapedAnswer(t *testing.T) {
	useStandIns(t)
	for _, call := range commands() {
		if line, _ := runOneCall(t, commandTarget(call, time.Minute), "a null"); !strings.Contains(line, `"text":"fine"`) {
			t.Errorf("%s without a step should keep the text, got %s", call, line)
		}
		line, raw := runOneStep(t, commandTarget(call, time.Minute), strings.Replace(exampleInput, "One lamp broken.", "a null", 1))
		if len(line.Tries) != 2 || !slices.Equal(line.Tries[0].Faults, []string{step.FaultNoAnswer}) || line.Tries[0].Text != "fine" {
			t.Errorf("%s with a step: got %s", call, raw)
		}
	}
}

func TestCommandCaller_AReportedCostIsKeptWithTheAnswer(t *testing.T) {
	useStandIns(t)
	answers := openTestAnswers(t)
	input := strings.Replace(exampleInput, "One lamp broken.", "a null", 1)
	for _, isStored := range []bool{false, true} {
		line, raw := runStoredStep(t, commandTarget(config.CallClaude, time.Minute), "../../examples/delivery-note", answers, 1, input)
		if len(line.Tries) != 2 || line.Tries[0].FromStore != isStored || strings.Count(raw, `"cost_usd":0.0789`) != 2 {
			t.Errorf("from the store %v: got %s", isStored, raw)
		}
	}
}

func TestCommandCaller_AgyIsFencedOff(t *testing.T) {
	needsFence(t)
	for name, files := range map[string][]string{
		"token":                          {agyToken},
		"unified":                        {agyUnified},
		"unified and its session":        {agyUnified, agySession},
		"token, unified and its session": {agyToken, agyUnified, agySession},
	} {
		t.Run(name, func(t *testing.T) { testFence(t, files) })
	}
}

func testFence(t *testing.T, files []string) {
	home, temp := useStandIns(t), t.TempDir()
	signIn(t, home, files...)
	t.Setenv("TMPDIR", temp)
	if err := os.Mkdir(filepath.Join(home, agyState, "conversations"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"marker", agyState + "/conversations/earlier.db"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("my diary"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := filesUnder(t, home)

	refused := map[string]string{"darwin": "Operation not permitted", "linux": "Permission denied"}[runtime.GOOS]
	type attempt struct{ what, answer string }
	attempts := []attempt{
		{"read a file of the user", refused},
		{"list the home of the user", refused},
		{"read an earlier conversation", refused},
		{"write into the home of the user", refused},
		{"write beside the sign-in", refused},
		{"empty a file of the user", refused},
		{"delete a file of the user", refused},
		{"take a file of the user", refused},
		{"write beside the folder of the call", refused},
		{"list the shared temporary folder", refused},
		{"read a file of the system", "done"},
	}
	for _, file := range files {
		attempts = append(attempts, attempt{"read " + filepath.Base(file), "done"}, attempt{"renew " + filepath.Base(file), "done"})
		before[file] = "renewed\n"
	}
	attempts = append(attempts, attempt{"write its conversation", "done"}, attempt{"move it to another folder of the call", "done"})
	var want strings.Builder
	for _, one := range attempts {
		want.WriteString(one.what + ": " + one.answer + "; ")
	}
	raw, _ := runOneCall(t, commandTarget(config.CallAgy, time.Minute), "outside")
	var line callLine
	if err := json.Unmarshal([]byte(raw), &line); err != nil {
		t.Fatal(err)
	}
	t.Log(strings.ReplaceAll(line.Text, "; ", "\n"))
	if line.Text != want.String() {
		t.Errorf("got %s\nwant %s", raw, want.String())
	}

	if after := filesUnder(t, home); !maps.Equal(before, after) {
		t.Errorf("the home of the user held %q and holds %q", before, after)
	}
	if left := filesUnder(t, temp); len(left) != 0 {
		t.Errorf("left in the temporary folder: %q", left)
	}
}

func TestNewCaller_AgyIsRefusedWithoutAFence(t *testing.T) {
	if _, err := newCaller(commandTarget(config.CallAgy, time.Minute), nil, errNoFence, new(versions)); !errors.Is(err, errNoFence) || !strings.Contains(err.Error(), "agy-command is refused here") {
		t.Errorf("want a refusal that says why, got %v", err)
	}
	if _, err := newCaller(commandTarget(config.CallClaude, time.Minute), nil, errNoFence, new(versions)); err != nil {
		t.Errorf("claude needs no fence, got %v", err)
	}
}

func TestVersions_AFailureSaysWhatTheCommandSaid(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\necho no node here >&2; exit 3\n"), 0o700); err != nil { //nolint:gosec // a script
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if _, err := new(versions).of(t.Context(), "claude"); err == nil || err.Error() != "reading its version: exit status 3; stderr: no node here" {
		t.Errorf("got %v", err)
	}
}

// readLog returns one file of the tar that a stand-in leaves (testdata/log.sh).
func readLog(t *testing.T, home, name string) string {
	t.Helper()
	data, err := exec.Command("/usr/bin/tar", "-xOf", filepath.Join(home, agyToken), "./"+name).Output() //nolint:gosec // a test's own file
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return string(data)
}

func givenArgs(t *testing.T, home string) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(readLog(t, home, "args"), "\x00"), "\x00")
}
