package runner

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/step"
)

const (
	exampleInput  = `{"order":[{"id":"o1","goods":"lamps"}],"note":"One lamp broken."}`
	exampleAnswer = `{"lines":[{"order_line":"o1","state":"damaged","remark":"one lamp","first_words":"One lamp","last_words":"broken"}]}`
)

func runOneStep(t *testing.T, target *config.Target, input string) (line callLine, raw string) {
	t.Helper()
	return runStoredStep(t, target, "../../examples/delivery-note", nil, 1, input)
}

func runStoredStep(t *testing.T, target *config.Target, stepDir string, answers *Answers, draw int, input string) (line callLine, raw string) {
	t.Helper()
	return runForm(t, target, stepDir, "new", answers, draw, input)
}

func runForm(t *testing.T, target *config.Target, stepDir, form string, answers *Answers, draw int, input string) (line callLine, raw string) {
	t.Helper()
	s, err := step.Load(t.Context(), stepDir, form)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, []byte(`{"id":"a","input":`+input+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RunStep(t.Context(), target, s, answers, draw, in, out)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &line); err != nil {
		t.Fatal(err)
	}
	if (line.Error != "") != (result.Err() != nil) {
		t.Errorf("%s: exit error %v", data, result.Err())
	}
	return line, string(data)
}

// stepServer gives one answer after another and keeps the bodies it was sent.
func stepServer(t *testing.T, format string, answers ...string) (target *config.Target, bodies *[]map[string]any) {
	t.Helper()
	bodies = new([]map[string]any)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		*bodies = append(*bodies, body)
		if len(*bodies) > len(answers) {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = io.WriteString(w, answers[len(*bodies)-1])
	}))
	t.Cleanup(srv.Close)
	return &config.Target{Call: "openai-compatible", ResolvedConfig: config.ResolvedConfig{
		Name: "test", Model: "m", BaseURL: srv.URL, Format: format, Concurrency: 1, Timeout: time.Minute,
	}, Settings: map[string]any{"output_config": map[string]any{"effort": "low"}}}, bodies
}

func openAIAnswer(finish, text string) string {
	return `{"choices":[{"finish_reason":"` + finish + `","message":{"content":` + quoted(text) + `}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`
}

func anthropicAnswer(stop, text string) string {
	return `{"stop_reason":"` + stop + `","content":[{"type":"text","text":` + quoted(text) + `}]}`
}

func quoted(text string) string {
	out, _ := json.Marshal(text)
	return string(out)
}

func TestRunStep_KeepsAnAnswerWithItsRecordedFaults(t *testing.T) {
	target, bodies := stepServer(t, "openai",
		openAIAnswer("stop", "<think>{} hm</think>\n"+strings.Replace(exampleAnswer, `"One lamp"`, `"Two lamps"`, 1)))
	line, raw := runOneStep(t, target, exampleInput)
	if len(line.RecordedFaults) != 1 || line.RecordedFaults[0].Check != "the words quoted are in the note" || line.RecordedFaults[0].Items != 1 {
		t.Errorf("got %s", raw)
	}
	if !strings.HasPrefix(line.Text, `{"lines"`) || line.Tries != nil || line.Error != "" || len(*bodies) != 1 {
		t.Errorf("got %s after %d calls", raw, len(*bodies))
	}

	target, _ = stepServer(t, "openai", openAIAnswer("stop", exampleAnswer))
	if _, raw = runOneStep(t, target, exampleInput); !strings.Contains(raw, `"recorded_faults":[]`) {
		t.Errorf("an answer without a fault should say so, got %s", raw)
	}
}

func TestRunStep_SendsAFaultyAnswerBackOnce(t *testing.T) {
	wrong := strings.Replace(exampleAnswer, "o1", "o7", 1)
	target, bodies := stepServer(t, "openai", openAIAnswer("stop", wrong), openAIAnswer("stop", exampleAnswer))
	line, raw := runOneStep(t, target, exampleInput)
	if line.Text != exampleAnswer || line.RecordedFaults == nil || len(line.Tries) != 1 || line.Tries[0].Text != wrong || line.Tries[0].Usage == nil {
		t.Errorf("got %s", raw)
	}
	messages := (*bodies)[1]["messages"].([]any)
	system, user := messages[0].(map[string]any)["content"].(string), messages[1].(map[string]any)["content"].(string)
	if !strings.Contains(system, "\n\nThis is the first note on this order.\n\nYour last answer was not accepted.") {
		t.Errorf("the first text of the retry was %q", system)
	}
	want := strings.TrimSuffix(exampleInput, "}") + `,"faults_in_last_answer":["every line of the order is answered","every line answered is a line of the order"],"last_answer":` + wrong + `}`
	if user != want {
		t.Errorf("the second text of the retry was\n%s, want\n%s", user, want)
	}

	target, bodies = stepServer(t, "openai", openAIAnswer("stop", wrong), openAIAnswer("length", `{"li`), openAIAnswer("stop", exampleAnswer))
	line, raw = runOneStep(t, target, exampleInput)
	if len(*bodies) != 2 || len(line.Tries) != 2 || line.Text != "" || line.RecordedFaults != nil || !strings.Contains(line.Error, step.FaultCut) {
		t.Errorf("after %d calls got %s", len(*bodies), raw)
	}
}

func TestRunStep_FaultOfEachWayToStop(t *testing.T) {
	refusal := `{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":"I cannot"}}]}`
	for _, tt := range []struct{ format, answer, want string }{
		{"openai", openAIAnswer("length", exampleAnswer), step.FaultCut},
		{"openai", openAIAnswer("content_filter", ""), step.FaultNoAnswer},
		{"openai", refusal, step.FaultNoAnswer},
		{"openai", openAIAnswer("stop", "Sure!"), "the answer was not readable JSON"},
		{"openai", openAIAnswer("stop", "{}"), "the answer did not have the agreed shape: $: `lines` is missing"},
		{"anthropic", anthropicAnswer("max_tokens", exampleAnswer), step.FaultCut},
		{"anthropic", anthropicAnswer("refusal", "No."), step.FaultNoAnswer},
		{"anthropic", anthropicAnswer("model_context_window_exceeded", exampleAnswer), step.FaultCut},
		{"anthropic", anthropicAnswer("stop_sequence", exampleAnswer), step.FaultCut},
		{"openai", openAIAnswer("stop", " \n"), step.FaultNoAnswer},
		{"anthropic", anthropicAnswer("end_turn", " \n"), step.FaultNoAnswer},
		{"openai", openAIAnswer("stop", "<think>never closed {}"), "the answer was not readable JSON"},
	} {
		target, _ := stepServer(t, tt.format, tt.answer, tt.answer)
		line, raw := runOneStep(t, target, exampleInput)
		if len(line.Tries) != 2 || len(line.Tries[0].Faults) != 1 || line.Tries[0].Faults[0] != tt.want {
			t.Errorf("want the fault %q, got %s", tt.want, raw)
		}
	}
}

func TestRunStep_AnErrorThatIsNoAnswerIsNotSentBack(t *testing.T) {
	for _, format := range []string{"openai", "anthropic"} {
		target, bodies := stepServer(t, format, `{"error":"overloaded"}`)
		if line, raw := runOneStep(t, target, exampleInput); len(*bodies) != 1 || line.Tries != nil || !strings.Contains(line.Error, "overloaded") {
			t.Errorf("%s: after %d calls got %s", format, len(*bodies), raw)
		}
	}
	target, bodies := stepServer(t, "openai", openAIAnswer("stop", exampleAnswer))
	if line, raw := runOneStep(t, target, `{"order":[]}`); len(*bodies) != 0 || !strings.Contains(line.Error, "`note` is missing") {
		t.Errorf("an input of another shape: after %d calls got %s", len(*bodies), raw)
	}
}

func TestRunStep_HoldsAServiceToTheShape(t *testing.T) {
	target, bodies := stepServer(t, "openai", openAIAnswer("stop", exampleAnswer))
	runOneStep(t, target, exampleInput)
	format := (*bodies)[0]["response_format"].(map[string]any)
	shape := format["json_schema"].(map[string]any)
	if format["type"] != "json_schema" || shape["name"] != "answer" || shape["strict"] != true || shape["schema"].(map[string]any)["type"] != "object" {
		t.Errorf("got %v", format)
	}

	target, bodies = stepServer(t, "anthropic", anthropicAnswer("end_turn", exampleAnswer))
	runOneStep(t, target, exampleInput)
	outputConfig := (*bodies)[0]["output_config"].(map[string]any)
	format = outputConfig["format"].(map[string]any)
	if outputConfig["effort"] != "low" || format["type"] != "json_schema" || format["schema"].(map[string]any)["type"] != "object" {
		t.Errorf("got %v", outputConfig)
	}
	if given := target.Settings["output_config"].(map[string]any); len(given) != 1 {
		t.Errorf("the profile's own settings were changed: %v", given)
	}
}

func TestParseClaude_Faults(t *testing.T) {
	for event, want := range map[string]struct{ fault, text string }{
		`"subtype":"success","is_error":false,"result":"Done.","structured_output":{"a":1}`:           {"", `{"a":1}`},
		`"subtype":"success","is_error":false,"result":"I cannot.","stop_reason":"refusal"`:           {step.FaultNoAnswer, "I cannot."},
		`"subtype":"success","is_error":false,"result":"Done.","stop_reason":"end_turn"`:              {step.FaultNoAnswer, "Done."},
		`"subtype":"success","is_error":true,"result":"Cut.","stop_reason":"max_tokens"`:              {step.FaultCut, ""},
		`"subtype":"error_max_structured_output_retries","is_error":true`:                             {step.FaultNoAnswer, ""},
		`"subtype":"success","is_error":false,"stop_reason":"refusal","structured_output":{"a":1}`:    {step.FaultNoAnswer, `{"a":1}`},
		`"subtype":"success","is_error":false,"stop_reason":"max_tokens","structured_output":{"a":1}`: {step.FaultCut, `{"a":1}`},
		`"subtype":"success","is_error":true,"result":"Not logged in","stop_reason":"end_turn"`:       {"", ""},
	} {
		if a, _ := parseClaude([]byte(`{"type":"result",` + event + `}`)); a.fault != want.fault || a.Text != want.text {
			t.Errorf("%s: got the fault %q and the text %q", event, a.fault, a.Text)
		}
	}
}

func TestParseAgy_TheShapedAnswer(t *testing.T) {
	a, err := parseAgy([]byte(`{"status":"SUCCESS","response":"{\"a\": 1}","structured_output":{"a":1}}`))
	if err != nil || a.fault != "" || a.Text != `{"a":1}` {
		t.Errorf("got %+v, %v", a, err)
	}
	if a, _ = parseAgy([]byte(`{"status":"SUCCESS","response":"fine"}`)); a.fault != step.FaultNoAnswer {
		t.Errorf("without structured_output: got the fault %q", a.fault)
	}
}

func TestWithoutThinking(t *testing.T) {
	for text, want := range map[string]string{
		"\n<think>hm</think>\n{}":  "{}",
		"<think>never closed {}":   "<think>never closed {}",
		`{"a":"<think>x</think>"}`: `{"a":"<think>x</think>"}`,
	} {
		if got := withoutThinking(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

const ruledStep = "../step/testdata/ruled"

func TestRunStep_ARulesFaultGoesBackOnce(t *testing.T) {
	wide, good := `{"labels":["shelf"]}`, `{"labels":["cup"]}`
	target, bodies := stepServer(t, "openai", openAIAnswer("stop", wide), openAIAnswer("stop", good))
	line, raw := runForm(t, target, ruledStep, "strict", nil, 1, `{"width":4}`)
	if line.Text != good || len(line.Tries) != 1 || len(*bodies) != 2 {
		t.Fatalf("after %d calls got %s", len(*bodies), raw)
	}
	want := `{"width":4,"faults_in_last_answer":["«shelf» is wider than 4"],"last_answer":` + wide + `}`
	if got := (*bodies)[1]["messages"].([]any)[1].(map[string]any)["content"]; got != want {
		t.Errorf("the second text of the retry was\n%s, want\n%s", got, want)
	}
}

func TestRunStep_ARuleThatWritesToStandardErrorStopsTheRun(t *testing.T) {
	good := openAIAnswer("stop", `{"labels":["cup"]}`)
	target, bodies := stepServer(t, "openai", good, good)
	s, err := step.Load(t.Context(), ruledStep, "broken")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, []byte(`{"id":"a","input":{"width":4}}`+"\n"+`{"id":"b","input":{"width":4}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RunStep(t.Context(), target, s, nil, 1, in, out)
	if err != nil || result.Err() == nil || len(*bodies) != 1 {
		t.Errorf("want a failed run after one call, got %+v, %v after %d calls", result, err, len(*bodies))
	}
	lines, err := os.ReadFile(out + ".partial")
	if err != nil || strings.Count(string(lines), "\n") != 1 || !strings.Contains(string(lines), "something is odd") || !strings.Contains(string(lines), `"text":"{\"labels\"`) {
		t.Errorf("want one line with the answer and the rule's words, got %s, %v", lines, err)
	}
}

func TestRunStep_WhatACheckWritesIsNotInTheStore(t *testing.T) {
	const search = "find_quote: {first_words: first_words, last_words: last_words, in: input.note}\n"
	stepDir := exampleFolder(t, "step.yaml", search, search+"    write_into: words\n")
	answers := openTestAnswers(t)
	target, _ := stepServer(t, "openai", openAIAnswer("stop", exampleAnswer))
	line, raw := runStoredStep(t, target, stepDir, answers, 1, exampleInput)
	if !strings.Contains(line.Text, `"words":"One lamp broken"`) {
		t.Errorf("got %s", raw)
	}
	files := storedFiles(t, answers)
	if len(files) != 1 {
		t.Fatalf("got %v", files)
	}
	if kept, _ := os.ReadFile(files[0]); !strings.Contains(string(kept), quoted(exampleAnswer)) {
		t.Errorf("the store should keep the answer as given, got %s", kept)
	}
}
