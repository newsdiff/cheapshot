package prepare

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLineMode_OpenAI(t *testing.T) {
	input := "Hello world\nGoodbye world"
	var out bytes.Buffer

	err := Run(strings.NewReader(input), &out, Options{
		Provider: "openai",
		Model:    "gpt-4.1-nano",
		System:   "Be terse.",
	})
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(lines))
	}

	var req map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &req); err != nil {
		t.Fatal(err)
	}
	if req["custom_id"] != "line-1" {
		t.Errorf("expected custom_id=line-1, got %v", req["custom_id"])
	}
	if req["method"] != "POST" {
		t.Errorf("expected method=POST, got %v", req["method"])
	}

	body := req["body"].(map[string]any)
	if body["model"] != "gpt-4.1-nano" {
		t.Errorf("expected model=gpt-4.1-nano, got %v", body["model"])
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages (system+user), got %d", len(msgs))
	}
}

func TestLineMode_Anthropic(t *testing.T) {
	input := "Hello world"
	var out bytes.Buffer

	err := Run(strings.NewReader(input), &out, Options{
		Provider:  "anthropic",
		Model:     "claude-haiku-4-5",
		MaxTokens: 512,
		System:    "Be helpful.",
	})
	if err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	if req["custom_id"] != "line-1" {
		t.Errorf("expected custom_id=line-1, got %v", req["custom_id"])
	}

	params := req["params"].(map[string]any)
	if params["model"] != "claude-haiku-4-5" {
		t.Errorf("expected model=claude-haiku-4-5, got %v", params["model"])
	}
	if params["system"] != "Be helpful." {
		t.Errorf("expected system prompt, got %v", params["system"])
	}
	if params["max_tokens"] != float64(512) {
		t.Errorf("expected max_tokens=512, got %v", params["max_tokens"])
	}
}

func TestJSONLMode(t *testing.T) {
	input := `{"id": "item-1", "text": "Review this code", "lang": "python"}`
	var out bytes.Buffer

	err := Run(strings.NewReader(input), &out, Options{
		Provider: "openai",
		Model:    "gpt-4.1",
		Template: "Language: {{.lang}}\n{{.text}}",
	})
	if err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	if req["custom_id"] != "item-1" {
		t.Errorf("expected custom_id=item-1, got %v", req["custom_id"])
	}

	body := req["body"].(map[string]any)
	msgs := body["messages"].([]any)
	userMsg := msgs[0].(map[string]any)
	content := userMsg["content"].(string)
	if !strings.Contains(content, "Language: python") {
		t.Errorf("template not applied: %s", content)
	}
}

func TestEmptyInput(t *testing.T) {
	var out bytes.Buffer
	err := Run(strings.NewReader(""), &out, Options{
		Provider: "openai",
		Model:    "gpt-4.1",
	})
	if err == nil {
		t.Fatal("expected error on empty input")
	}
}

func TestJSONMode_OpenAI(t *testing.T) {
	var out bytes.Buffer
	err := Run(strings.NewReader("List 3 colors"), &out, Options{
		Provider: "openai",
		Model:    "gpt-4.1",
		JSONMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	body := req["body"].(map[string]any)
	rf := body["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Errorf("expected json_object, got %v", rf["type"])
	}
}

func TestJSONSchema_OpenAI(t *testing.T) {
	schema := json.RawMessage(`{
		"title": "chess_puzzle",
		"type": "object",
		"properties": {
			"fen": {"type": "string"},
			"difficulty": {"type": "integer"}
		},
		"required": ["fen", "difficulty"],
		"additionalProperties": false
	}`)

	var out bytes.Buffer
	err := Run(strings.NewReader("Generate a chess puzzle"), &out, Options{
		Provider:   "openai",
		Model:      "gpt-4.1",
		JSONSchema: schema,
		JSONMode:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	body := req["body"].(map[string]any)
	rf := body["response_format"].(map[string]any)
	if rf["type"] != "json_schema" {
		t.Fatalf("expected json_schema, got %v", rf["type"])
	}
	js := rf["json_schema"].(map[string]any)
	if js["name"] != "chess_puzzle" {
		t.Errorf("expected name=chess_puzzle, got %v", js["name"])
	}
	if js["strict"] != true {
		t.Errorf("expected strict=true")
	}
}

func TestJSONSchema_Anthropic(t *testing.T) {
	schema := json.RawMessage(`{
		"title": "chess_puzzle",
		"type": "object",
		"properties": {
			"fen": {"type": "string"},
			"difficulty": {"type": "integer"}
		},
		"required": ["fen", "difficulty"]
	}`)

	var out bytes.Buffer
	err := Run(strings.NewReader("Generate a chess puzzle"), &out, Options{
		Provider:   "anthropic",
		Model:      "claude-haiku-4-5",
		MaxTokens:  512,
		JSONSchema: schema,
		JSONMode:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	params := req["params"].(map[string]any)

	tools := params["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(tools))
	}
	tool := tools[0].(map[string]any)
	if tool["name"] != "chess_puzzle" {
		t.Errorf("expected tool name=chess_puzzle, got %v", tool["name"])
	}

	tc := params["tool_choice"].(map[string]any)
	if tc["type"] != "tool" || tc["name"] != "chess_puzzle" {
		t.Errorf("unexpected tool_choice: %v", tc)
	}
}

func parseOpenAIBody(t *testing.T, out []byte) map[string]any {
	t.Helper()
	var req map[string]any
	if err := json.Unmarshal(out, &req); err != nil {
		t.Fatalf("parsing output: %v", err)
	}
	return req["body"].(map[string]any)
}

func TestExtraBody_CLI(t *testing.T) {
	var out bytes.Buffer
	err := Run(strings.NewReader("hello"), &out, Options{
		Provider:  "openai",
		Model:     "gpt-4.1-nano",
		ExtraBody: map[string]any{"repetition_penalty": 1.05, "chat_template_kwargs": map[string]any{"enable_thinking": false}},
	})
	if err != nil {
		t.Fatal(err)
	}

	body := parseOpenAIBody(t, out.Bytes())
	if body["repetition_penalty"] != 1.05 {
		t.Errorf("expected repetition_penalty=1.05, got %v", body["repetition_penalty"])
	}
	ctk := body["chat_template_kwargs"].(map[string]any)
	if ctk["enable_thinking"] != false {
		t.Errorf("expected enable_thinking=false, got %v", ctk["enable_thinking"])
	}
}

func TestExtraBody_PerLineOverridesCLI(t *testing.T) {
	input := `{"text":"hello","extra_body":{"repetition_penalty":1.2},"temperature":0.3}`
	var out bytes.Buffer
	err := Run(strings.NewReader(input), &out, Options{
		Provider:  "openai",
		Model:     "gpt-4.1-nano",
		ExtraBody: map[string]any{"repetition_penalty": 1.05},
	})
	if err != nil {
		t.Fatal(err)
	}

	body := parseOpenAIBody(t, out.Bytes())
	if body["repetition_penalty"] != 1.2 {
		t.Errorf("per-line extra_body should override CLI: expected 1.2, got %v", body["repetition_penalty"])
	}
	if body["temperature"] != 0.3 {
		t.Errorf("per-line temperature should apply: expected 0.3, got %v", body["temperature"])
	}
}

func TestExtraBody_DeepMerge(t *testing.T) {
	input := `{"text":"hello","extra_body":{"chat_template_kwargs":{"thinking_budget":200}}}`
	var out bytes.Buffer
	err := Run(strings.NewReader(input), &out, Options{
		Provider:  "openai",
		Model:     "gpt-4.1-nano",
		ExtraBody: map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	body := parseOpenAIBody(t, out.Bytes())
	ctk := body["chat_template_kwargs"].(map[string]any)
	if ctk["enable_thinking"] != true {
		t.Errorf("deep merge should preserve CLI enable_thinking=true, got %v", ctk["enable_thinking"])
	}
	if ctk["thinking_budget"] != float64(200) {
		t.Errorf("deep merge should add per-line thinking_budget=200, got %v", ctk["thinking_budget"])
	}
}

func TestTemperature_CLI(t *testing.T) {
	temp := 0.7
	var out bytes.Buffer
	err := Run(strings.NewReader("hello"), &out, Options{
		Provider:    "openai",
		Model:       "gpt-4.1-nano",
		Temperature: &temp,
	})
	if err != nil {
		t.Fatal(err)
	}

	body := parseOpenAIBody(t, out.Bytes())
	if body["temperature"] != 0.7 {
		t.Errorf("expected temperature=0.7, got %v", body["temperature"])
	}
}

func TestReservedKeys_StrippedFromTemplate(t *testing.T) {
	input := `{"text":"hello","temperature":0.3,"extra_body":{"foo":1}}`
	var out bytes.Buffer
	err := Run(strings.NewReader(input), &out, Options{
		Provider: "openai",
		Model:    "gpt-4.1-nano",
		Template: "content={{.text}} temp={{.temperature}}",
	})
	if err == nil || !strings.Contains(err.Error(), "{{.temperature}}") {
		t.Errorf("reserved key 'temperature' should not be available in template, got error %v", err)
	}
}

func TestJSONMode_Anthropic_AddsSystemHint(t *testing.T) {
	var out bytes.Buffer
	err := Run(strings.NewReader("List colors"), &out, Options{
		Provider:  "anthropic",
		Model:     "claude-haiku-4-5",
		MaxTokens: 256,
		JSONMode:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var req map[string]any
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	params := req["params"].(map[string]any)
	sys, ok := params["system"].(string)
	if !ok || !strings.Contains(sys, "JSON") {
		t.Errorf("expected system prompt with JSON hint, got %v", params["system"])
	}
}

func prepareOne(t *testing.T, input, template string) (customID, content string) {
	t.Helper()
	var out bytes.Buffer
	if err := Run(strings.NewReader(input), &out, Options{Provider: "openai", Model: "m", Template: template}); err != nil {
		t.Fatal(err)
	}
	var req struct {
		CustomID string `json:"custom_id"`
		Body     struct {
			Messages []struct{ Content string }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	return req.CustomID, req.Body.Messages[0].Content
}

func TestTemplate_NonStringFieldsArriveAsJSON(t *testing.T) {
	input := `{"id": 12000000, "facts": [{"q": "x", "n": 1}], "big": 12345678901234567890, "none": null, "yes": true}`
	id, content := prepareOne(t, input, "{{.facts}} {{.big}} {{.none}} {{.yes}}")

	if want := `[{"q":"x","n":1}] 12345678901234567890 null true`; content != want {
		t.Errorf("content = %s, want %s", content, want)
	}
	if id != "12000000" {
		t.Errorf("custom_id = %s, want 12000000", id)
	}
}

func TestTemplate_ValuesArriveUnchanged(t *testing.T) {
	value := `C:\new {"k": "x\ny"}`
	input, err := json.Marshal(map[string]string{"a": value, "b": "{{.a}} {{.c}}", "c": "see"})
	if err != nil {
		t.Fatal(err)
	}
	_, content := prepareOne(t, string(input), "A: {{.a}}\nB: {{.b}}")

	if want := "A: " + value + "\nB: {{.a}} {{.c}}"; content != want {
		t.Errorf("content = %q, want %q", content, want)
	}
}

func TestTemplate_UnknownPlaceholderFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(file, []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, input, template, placeholder, line string
		fileInput                                bool
	}{
		{"jsonl, field missing on one line", `{"a":"1","b":"2"}` + "\n" + `{"a":"1"}`, "{{.a}} {{.b}}", "{{.b}}", "line 2:", false},
		{"line mode", "hello", "{{.nope}}", "{{.nope}}", "line 1:", false},
		{"file mode", file, "{{.text}}", "{{.text}}", "line 1:", true},
		{"no dot", "hello", "{{text}}", "{{text}}", "line 1:", false},
		{"spaces", "hello", "{{ .text }}", "{{ .text }}", "line 1:", false},
		{"empty", "hello", "{{}} {{.text}}", "{{}}", "line 1:", false},
		{"not closed", "hello", "{{.text}} and {{.text}", "{{.text}", "line 1:", false},
		{"nothing after the opening", "hello", "{{.text}} {{", "{{", "line 1:", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Run(strings.NewReader(tt.input), io.Discard, Options{
				Provider: "openai", Model: "m", Template: tt.template, FileInput: tt.fileInput,
			})
			if err == nil {
				t.Fatal("expected an error")
			}
			if msg := err.Error(); !strings.HasPrefix(msg, tt.line) || !strings.Contains(msg, "placeholder "+tt.placeholder) {
				t.Errorf("error should name %s and %s, got: %s", tt.line, tt.placeholder, msg)
			}
		})
	}
}

func TestNoTemplate_FieldChoice(t *testing.T) {
	for input, want := range map[string]string{
		`{"text":"T","Content":"C","id":"1"}`: "C",
		`{"text":"T","lang":"de","id":"1"}`:   "T",
		`{"question":"Q","temperature":0.3}`:  "Q",
	} {
		if _, content := prepareOne(t, input, ""); content != want {
			t.Errorf("%s: content = %q, want %q", input, content, want)
		}
	}
}

func TestNoTemplate_AmbiguousInputFails(t *testing.T) {
	for input, fields := range map[string]string{
		`{"theme":"pin","id":"1","fen":"8/8"}`: "fields: fen, id, theme",
		`{"temperature":0.3}`:                  "fields: none",
		`{"id":"item-2"}`:                      "fields: id",
		`{"id":"item-2","temperature":0.2}`:    "fields: id",
	} {
		err := Run(strings.NewReader("plain\n"+input), io.Discard, Options{Provider: "openai", Model: "m"})
		if err == nil {
			t.Errorf("%s: expected an error", input)
			continue
		}
		if msg := err.Error(); !strings.HasPrefix(msg, "line 2:") || !strings.Contains(msg, fields) {
			t.Errorf("%s: error should name line 2 and %q, got: %s", input, fields, msg)
		}
	}
}

func TestID_NullOrEmptyFails(t *testing.T) {
	for _, id := range []string{`null`, `""`} {
		err := Run(strings.NewReader("plain\n"+`{"text":"T","id":`+id+`}`), io.Discard, Options{Provider: "openai", Model: "m"})
		if err == nil || !strings.HasPrefix(err.Error(), "line 2:") || !strings.Contains(err.Error(), "id") {
			t.Errorf("id %s: error should name line 2 and the id, got %v", id, err)
		}
	}
	if id, _ := prepareOne(t, `{"text":"T","id":"null"}`, ""); id != "null" {
		t.Errorf("the word null is an id like any other, got %q", id)
	}
}

func TestLengthLimit_MustBeAWholeNumberAboveZero(t *testing.T) {
	for _, tt := range []struct {
		name, input, want string
		extraBody         map[string]any
	}{
		{"line", `{"text":"hello","max_tokens":-5}`, "max_tokens -5", nil},
		{"line, string", `{"text":"hello","max_tokens":"100"}`, `max_tokens "100"`, nil},
		{"line, NaN", `{"text":"hello","max_tokens":"NaN"}`, `max_tokens "NaN"`, nil},
		{"line, fraction", `{"text":"hello","max_tokens":0.5}`, "max_tokens 0.5", nil},
		{"line, fraction above one", `{"text":"hello","max_tokens":100.5}`, "max_tokens 100.5", nil},
		{"line, too large for a number", `{"text":"hello","max_tokens":1e999}`, "1e999", nil},
		{"line, boolean", `{"text":"hello","max_tokens":true}`, "max_tokens true", nil},
		{"line extra_body", `{"text":"hello","extra_body":{"max_tokens":0}}`, "max_tokens 0", nil},
		{"line extra_body, Inf", `{"text":"hello","extra_body":{"max_tokens":"Inf"}}`, `max_tokens "Inf"`, nil},
		{"config extra_body", "hello", "max_tokens -7", map[string]any{"max_tokens": -7}},
		{"config extra_body, NaN", "hello", "max_tokens NaN", map[string]any{"max_tokens": math.NaN()}},
		{"config extra_body, Inf", "hello", "max_tokens +Inf", map[string]any{"max_tokens": math.Inf(1)}},
		{"flag extra_body, string", "hello", `max_tokens "Inf"`, map[string]any{"max_tokens": "Inf"}},
	} {
		for _, format := range []string{"anthropic", "openai"} {
			err := Run(strings.NewReader(tt.input), io.Discard, Options{Provider: format, Model: "m", MaxTokens: 100, ExtraBody: tt.extraBody})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s, %s: error should contain %s, got %v", format, tt.name, tt.want, err)
			}
		}
	}
}

func TestOpenAI_LengthLimitMayBeAbsentOrNull(t *testing.T) {
	for _, input := range []string{"hello", `{"text":"hello","max_tokens":null}`} {
		if err := Run(strings.NewReader(input), io.Discard, Options{Provider: "openai", Model: "m"}); err != nil {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestAnthropic_LengthLimitMustBeSet(t *testing.T) {
	run := func(input string, opts Options) (float64, error) {
		opts.Provider, opts.Model = "anthropic", "m"
		var out bytes.Buffer
		if err := Run(strings.NewReader(input), &out, opts); err != nil {
			return 0, err
		}
		var req struct {
			Params struct {
				MaxTokens float64 `json:"max_tokens"`
			}
		}
		err := json.Unmarshal(out.Bytes(), &req)
		return req.Params.MaxTokens, err
	}

	for _, input := range []string{"hello", `{"text":"hello","max_tokens":null}`} {
		_, err := run(input, Options{})
		if err == nil || !strings.Contains(err.Error(), "--max-tokens") || !strings.Contains(err.Error(), "max_tokens in the profile") {
			t.Errorf("%s: error should name the flag and the profile field, got %v", input, err)
		}
	}

	if n, err := run(`{"text":"hello","max_tokens":300}`, Options{}); err != nil || n != 300 {
		t.Errorf("per-line limit: got %v, %v", n, err)
	}
	if n, err := run("hello", Options{ExtraBody: map[string]any{"max_tokens": 400}}); err != nil || n != 400 {
		t.Errorf("extra_body limit: got %v, %v", n, err)
	}
}

func TestRun_BadLineWritesNothing(t *testing.T) {
	for name, bad := range map[string]string{
		"invalid JSON": `{"text":`,
		"too long":     strings.Repeat("x", 11*1024*1024),
	} {
		var out bytes.Buffer
		err := Run(strings.NewReader("one\ntwo\n"+bad), &out, Options{Provider: "openai", Model: "m"})
		if err == nil {
			t.Errorf("%s: expected an error", name)
		}
		if out.Len() != 0 {
			t.Errorf("%s: expected no output, got %q", name, out.String())
		}
	}
}

func TestExtraBody_PerLineMustBeAnObject(t *testing.T) {
	for _, value := range []string{`"x"`, `[1]`, `3`, `null`} {
		var out bytes.Buffer
		err := Run(strings.NewReader(`{"text":"hello","extra_body":`+value+`}`), &out, Options{Provider: "openai", Model: "m"})
		if err == nil || !strings.Contains(err.Error(), "line 1: extra_body "+value) {
			t.Errorf("extra_body %s: expected an error naming it, got %v", value, err)
		}
	}
}
