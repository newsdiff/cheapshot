package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

func runOneCall(t *testing.T, target *config.Target, input string) (line string, result *RunResult) {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	if err := os.WriteFile(in, []byte(`{"id":"a","prompt":"Answer.","input":"`+input+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RunCalls(t.Context(), target, in, out)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), result
}

func TestServiceCaller_AFailureThatEveryCallWouldShare(t *testing.T) {
	for _, tt := range []struct {
		status     int
		body, want string
	}{
		{http.StatusUnauthorized, `{"error":{"message":"no such key"}}`, notSignedIn},
		{http.StatusPaymentRequired, `{}`, allowanceUsedUp},
		{http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota"}}`, allowanceUsedUp},
		{http.StatusTooManyRequests, `{"error":{"code":"rate_limit_exceeded"}}`, ""},
		{http.StatusBadRequest, `{"error":{"message":"insufficient_quota"}}`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, tt.body)
		}))
		s := &serviceCaller{target: &config.Target{}, http: NewDirectRunner("", srv.URL, "openai", 1, time.Minute)}
		s.http.retry.MaxAttempts = 1
		_, err := s.call(t.Context(), jsonl.Call{})
		srv.Close()
		want := fmt.Sprintf("HTTP %d: %s", tt.status, tt.body)
		if tt.want != "" {
			want = "no call is served now, " + tt.want + ": " + want
		}
		if err == nil || err.Error() != want || errors.Is(err, ErrUnserved) != (tt.want != "") {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

func TestServiceCaller_BodyAndLine(t *testing.T) {
	for _, tt := range []struct {
		format, answer, wantPath, wantBody, wantLine string
	}{
		{
			"openai",
			`{"model":"model-reported","choices":[{"message":{"content":"fine"}}],"usage":{"prompt_tokens":234,"completion_tokens":7}}`,
			"/v1/chat/completions",
			`{"max_tokens":50,"messages":[{"content":"Answer.","role":"system"},{"content":"hi","role":"user"}],"model":"model-asked","seed":1}`,
			`{"id":"a","model":"model-asked","text":"fine","reported_model":"model-reported","usage":{"input_tokens":234,"output_tokens":7}}`,
		},
		{
			"anthropic",
			`{"model":"model-reported","content":[{"type":"thinking","thinking":"x","text":"not this"},{"type":"text","text":"fine"}],"usage":{"input_tokens":4,"cache_creation_input_tokens":30,"cache_read_input_tokens":200,"output_tokens":7}}`,
			"/v1/messages",
			`{"max_tokens":50,"messages":[{"content":"hi","role":"user"}],"model":"model-asked","seed":1,"system":"Answer."}`,
			`{"id":"a","model":"model-asked","text":"fine","reported_model":"model-reported","usage":{"input_tokens":234,"cache_read_tokens":200,"cache_write_tokens":30,"output_tokens":7}}`,
		},
		{"openai", `{"error":"overloaded"}`, "/v1/chat/completions", "", `{"id":"a","model":"model-asked","error":"no answer text in: {\"error\":\"overloaded\"}"}`},
		{"openai", `{"choices":[{"message":{"content":null}}]}`, "/v1/chat/completions", "", `"error":"no answer text in: `},
	} {
		var gotPath, gotBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			gotPath, gotBody = r.URL.Path, string(body)
			_, _ = io.WriteString(w, tt.answer)
		}))
		line, result := runOneCall(t, &config.Target{Call: "openai-compatible", ResolvedConfig: config.ResolvedConfig{
			Name: "test", Model: "model-asked", BaseURL: srv.URL, Format: tt.format, Concurrency: 1, Timeout: time.Minute,
			MaxTokens: 50,
		}, Settings: map[string]any{"seed": 1}}, "hi")
		srv.Close()

		if gotPath != tt.wantPath || (tt.wantBody != "" && gotBody != tt.wantBody) {
			t.Errorf("sent to %s: %s, want %s: %s", gotPath, gotBody, tt.wantPath, tt.wantBody)
		}
		if !strings.Contains(line, tt.wantLine) || !json.Valid([]byte(line)) {
			t.Errorf("got the line %s, want %s", line, tt.wantLine)
		}
		if failed := strings.Contains(line, `"error"`); failed != (result.Err() != nil) {
			t.Errorf("%s: exit error %v", line, result.Err())
		}
	}
}

func TestParseAgy_CountsTokensAsTheCommandDoes(t *testing.T) {
	// The numbers are of real calls. In each, total_tokens is input_tokens and output_tokens alone.
	for usage, want := range map[string]step.Usage{
		`"input_tokens":49751,"output_tokens":24345,"thinking_tokens":23607,"cache_read_tokens":278303,"total_tokens":74096`: {InputTokens: 328054, CacheReadTokens: 278303, OutputTokens: 24345, ThinkingTokens: 23607},
		`"input_tokens":2836,"output_tokens":28860,"thinking_tokens":28674,"cache_read_tokens":7929,"total_tokens":31696`:    {InputTokens: 10765, CacheReadTokens: 7929, OutputTokens: 28860, ThinkingTokens: 28674},
		`"input_tokens":12838,"output_tokens":20458,"thinking_tokens":19917,"cache_read_tokens":0,"total_tokens":33296`:      {InputTokens: 12838, OutputTokens: 20458, ThinkingTokens: 19917},
	} {
		a, err := parseAgy([]byte(`{"status":"SUCCESS","response":"fine","usage":{` + usage + `}}`))
		if err != nil || a.Usage == nil || *a.Usage != want {
			t.Errorf("%s: got %+v, %v", usage, a.Usage, err)
		}
	}
}
