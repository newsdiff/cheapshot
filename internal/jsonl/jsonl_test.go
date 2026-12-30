package jsonl

import (
	"strings"
	"testing"
)

func TestReadRequests(t *testing.T) {
	for _, tt := range []struct{ name, format, input, wantErr string }{
		{"openai", "openai", `{"custom_id":"a","body":{}}` + "\n\n" + `{"custom_id":"b","body":{}}`, ""},
		{"anthropic", "anthropic", `{"custom_id":"a","params":{}}` + "\n" + `{"custom_id":"b","params":{}}`, ""},
		{"no custom_id", "openai", `{"body":{}}`, "line 1: missing custom_id"},
		{"no body", "openai", `{"custom_id":"a"}`, `line 1: no "body"`},
		{"no params", "anthropic", `{"custom_id":"a"}`, `line 1: no "params"`},
		{"empty", "openai", "", "empty input"},
	} {
		requests, err := ReadRequests(strings.NewReader(tt.input), tt.format)
		checkRead(t, tt.name, len(requests), err, tt.wantErr)
	}
}

func TestReadCalls(t *testing.T) {
	const good = `{"id":"a","prompt":"p","input":"i"}`
	for _, tt := range []struct{ name, input, wantErr string }{
		{"good", good + "\n" + `{"id":"b","prompt":"p","input":"i"}`, ""},
		{"no id", `{"prompt":"p","input":"i"}`, "line 1: id, prompt and input"},
		{"no prompt", `{"id":"a","input":"i"}`, "line 1: id, prompt and input"},
		{"empty input field", `{"id":"a","prompt":"p","input":""}`, "line 1: id, prompt and input"},
		{"repeated id", good + "\n" + good, "lines 1 and 2"},
		{"unknown field", good + "\n" + `{"id":"b","prompt":"p","input":"i","model":"m"}`, `line 2: json: unknown field "model"`},
		{"two objects on a line", good + good, "line 1: invalid JSON"},
		{"empty", "", "empty input"},
	} {
		calls, err := ReadCalls(strings.NewReader(tt.input))
		checkRead(t, tt.name, len(calls), err, tt.wantErr)
	}
}

func TestReadStepInputs(t *testing.T) {
	const good = `{"id":"a","input":{"n":1}}`
	for _, tt := range []struct{ name, input, wantErr string }{
		{"good", good + "\n" + `{"id":"b","input":{}}`, ""},
		{"no id", `{"input":{}}`, "line 1: id and input"},
		{"no input", `{"id":"a"}`, "line 1: id and input"},
		{"unknown key", `{"id":"a","input":{},"prompt":"p"}`, `line 1: json: unknown field "prompt"`},
		{"repeated id", good + "\n" + good, "lines 1 and 2"},
	} {
		items, err := ReadStepInputs(strings.NewReader(tt.input))
		checkRead(t, tt.name, len(items), err, tt.wantErr)
	}
}

func checkRead(t *testing.T, name string, count int, err error, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if err != nil || count != 2 {
			t.Errorf("%s: want 2 lines, got %d, %v", name, count, err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), wantErr) {
		t.Errorf("%s: want the error %q, got %v", name, wantErr, err)
	}
}

func TestDecodeYAML_ASecondDocumentIsRefused(t *testing.T) {
	for text, want := range map[string]string{
		"a: 1\n":                 "",
		"---\na: 1\n...\n":       "",
		"a: 1\n---\na: 2\n":      "line 2: a second document begins here",
		"a: 1\n---\n":            "line 2: a second document begins here",
		"a: 1\n---\na: [\n":      "did not find",
		"# nothing but a word\n": "EOF",
	} {
		var into struct{ A int }
		if err := DecodeYAML([]byte(text), &into); (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: want %q, got %v", text, want, err)
		}
	}
}
