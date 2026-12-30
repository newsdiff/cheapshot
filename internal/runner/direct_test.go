package runner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/provider"
)

func writeChatResponse(w http.ResponseWriter, model string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":    "chatcmpl-1",
		"model": model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]string{"role": "assistant", "content": "hello"},
			"finish_reason": "stop",
		}},
		"usage": map[string]int{"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8},
	})
}

func writeInputFile(t *testing.T, path string, row map[string]any) {
	t.Helper()
	data, _ := json.Marshal(row)
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("writing input: %v", err)
	}
}

func TestDirectRunner_NoAuthHeader(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		writeChatResponse(w, "/models/Qwen3.5-122B")
	}))
	defer srv.Close()

	runner := NewDirectRunner("", srv.URL, "openai", 1, 0)

	input := filepath.Join(t.TempDir(), "input.jsonl")
	output := filepath.Join(t.TempDir(), "output.jsonl")

	writeInputFile(t, input, map[string]any{
		"custom_id": "test-1",
		"method":    "POST",
		"url":       "/v1/chat/completions",
		"body": map[string]any{
			"model":    "/models/Qwen3.5-122B",
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		},
	})

	result, err := runner.Run(t.Context(), input, output, RunOpts{})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if result.Succeeded != 1 {
		t.Fatalf("expected 1 succeeded, got %d", result.Succeeded)
	}
	if gotAuth != "" {
		t.Errorf("expected no Authorization header, got %q", gotAuth)
	}
}

func TestDirectRunner_SlashModelName(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err == nil {
			gotModel, _ = req["model"].(string)
		}
		writeChatResponse(w, gotModel)
	}))
	defer srv.Close()

	runner := NewDirectRunner("", srv.URL, "openai", 1, 0)

	input := filepath.Join(t.TempDir(), "input.jsonl")
	output := filepath.Join(t.TempDir(), "output.jsonl")

	writeInputFile(t, input, map[string]any{
		"custom_id": "slash-model",
		"method":    "POST",
		"url":       "/v1/chat/completions",
		"body": map[string]any{
			"model":    "/models/Qwen3.5-122B-A10B-NVFP4",
			"messages": []map[string]string{{"role": "user", "content": "test"}},
		},
	})

	result, err := runner.Run(t.Context(), input, output, RunOpts{})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if result.Succeeded != 1 {
		t.Fatalf("expected 1 succeeded, got %d", result.Succeeded)
	}
	if gotModel != "/models/Qwen3.5-122B-A10B-NVFP4" {
		t.Errorf("expected model /models/Qwen3.5-122B-A10B-NVFP4, got %q", gotModel)
	}
}

func TestDirectRunner_LatencyMs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeChatResponse(w, "test-model")
	}))
	defer srv.Close()

	runner := NewDirectRunner("sk-test", srv.URL, "openai", 1, 0)

	input := filepath.Join(t.TempDir(), "input.jsonl")
	output := filepath.Join(t.TempDir(), "output.jsonl")

	writeInputFile(t, input, map[string]any{
		"custom_id": "lat-1",
		"method":    "POST",
		"url":       "/v1/chat/completions",
		"body": map[string]any{
			"model":    "test-model",
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		},
	})

	if _, err := runner.Run(t.Context(), input, output, RunOpts{}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	outData, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("reading output: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(outData, &result); err != nil {
		t.Fatalf("parsing output: %v", err)
	}

	latency, ok := result["latency_ms"]
	if !ok {
		t.Fatal("expected latency_ms field in output")
	}
	if lat, ok := latency.(float64); !ok || lat < 0 {
		t.Errorf("expected latency_ms >= 0, got %v", latency)
	}
}

func requestFile(t *testing.T, ids ...string) string {
	t.Helper()
	var lines strings.Builder
	for _, id := range ids {
		lines.WriteString(`{"custom_id":"` + id + `","body":{"prompt":"` + id + `"},"params":{"prompt":"` + id + `"}}` + "\n")
	}
	path := filepath.Join(t.TempDir(), "input.jsonl")
	if err := os.WriteFile(path, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func countingServer(t *testing.T, sent *atomic.Int64) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		writeChatResponse(w, "m")
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestDirectRunner_AnswerIsReadableWhileAnotherRuns(t *testing.T) {
	for _, dest := range []string{"file", "stdout"} {
		t.Run(dest, func(t *testing.T) {
			releaseB := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "B") {
					<-releaseB
				}
				writeChatResponse(w, "m")
			}))
			defer srv.Close()

			t.Chdir(t.TempDir())
			path := filepath.Join(t.TempDir(), "output.jsonl")
			outputArg, arrivesAt := path, path+".partial"
			const earlier = "answers of an earlier run\n"
			if dest == "stdout" {
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				stdout := os.Stdout
				os.Stdout = f
				defer func() { os.Stdout = stdout }()
				outputArg, arrivesAt = "-", path
			} else if err := os.WriteFile(path, []byte(earlier), 0o600); err != nil {
				t.Fatal(err)
			}
			input := requestFile(t, "B", "A")

			done := make(chan error, 1)
			go func() {
				_, err := NewDirectRunner("", srv.URL, "openai", 2, 0).Run(t.Context(), input, outputArg, RunOpts{})
				done <- err
			}()

			var early []byte
			for deadline := time.Now().Add(2 * time.Second); len(early) == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				early, _ = os.ReadFile(arrivesAt)
			}
			if data, _ := os.ReadFile(path); dest == "file" && string(data) != earlier {
				t.Errorf("while the run goes on, the earlier output should be untouched, got %q", data)
			}
			close(releaseB)
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			var row struct {
				CustomID string `json:"custom_id"`
			}
			if err := json.Unmarshal(early, &row); err != nil || row.CustomID != "A" || !strings.HasSuffix(string(early), "\n") {
				t.Errorf("while B is held, the output should be A's whole line, got %q", early)
			}
			if data, _ := os.ReadFile(path); strings.Count(string(data), "\n") != 2 {
				t.Errorf("expected both answers at the end, got %q", data)
			}
			if _, err := os.Stat(path + ".partial"); err == nil {
				t.Error("the .partial file should be gone at the end")
			}
		})
	}
}

func TestDirectRunner_RefusesBadInputBeforeSending(t *testing.T) {
	valid := filepath.Join(t.TempDir(), "output.jsonl")
	for _, tt := range []struct {
		name, input, output string
		wantInError         []string
	}{
		{"repeated id", requestFile(t, "a", "b", "a"), valid, []string{"1", "3", `"a"`}},
		{"missing id", requestFile(t, "a", ""), valid, []string{"line 2", "custom_id"}},
		{"output cannot be created", requestFile(t, "a"), filepath.Join(t.TempDir(), "no", "dir"), []string{"no such file"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var sent atomic.Int64
			_, err := NewDirectRunner("", countingServer(t, &sent), "openai", 1, 0).Run(t.Context(), tt.input, tt.output, RunOpts{})
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tt.wantInError {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error should contain %s, got: %v", want, err)
				}
			}
			if n := sent.Load(); n != 0 {
				t.Errorf("expected no request, got %d", n)
			}
		})
	}
}

func TestDirectRunner_NonJSONAnswerIsAFailedLine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html>gateway page</html>")
	}))
	defer srv.Close()

	for _, format := range []string{"openai", "anthropic"} {
		output := filepath.Join(t.TempDir(), "output.jsonl")
		result, err := NewDirectRunner("", srv.URL, format, 1, 0).Run(t.Context(), requestFile(t, "a"), output, RunOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if result.Failed != 1 || result.Succeeded != 0 {
			t.Errorf("%s: expected 1 failed, got %+v", format, result)
		}
		if data, _ := os.ReadFile(output); !strings.Contains(string(data), "gateway page") {
			t.Errorf("%s: the line should carry the body, got %q", format, data)
		}
	}
}

func TestDirectRunner_InterruptedRunCountsUnsentRequests(t *testing.T) {
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		interrupt()
		writeChatResponse(w, "m")
	}))
	defer srv.Close()

	output := filepath.Join(t.TempDir(), "output.jsonl")
	result, err := NewDirectRunner("", srv.URL, "openai", 1, 0).Run(ctx, requestFile(t, "a", "b", "c"), output, RunOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 3 || result.Succeeded+result.Failed != 1 {
		t.Errorf("expected 1 of 3 requests sent, got %+v", result)
	}
	if data, _ := os.ReadFile(output + ".partial"); strings.Count(string(data), "\n") != 1 {
		t.Errorf("the .partial file should keep the line that was written, got %q", data)
	}
	if _, err := os.Stat(output); err == nil {
		t.Error("an interrupted run should not produce the final file")
	}
}

func TestDirectRunner_WriteErrorStopsRequests(t *testing.T) {
	t.Chdir(t.TempDir())
	readOnly, err := os.Open(requestFile(t, "a"))
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	stdout := os.Stdout
	os.Stdout = readOnly
	defer func() { os.Stdout = stdout }()

	var sent atomic.Int64
	_, err = NewDirectRunner("", countingServer(t, &sent), "openai", 1, 0).Run(t.Context(), requestFile(t, "a", "b", "c"), "-", RunOpts{})
	if err == nil || !strings.Contains(err.Error(), "writing output") {
		t.Errorf("expected a write error, got %v", err)
	}
	if n := sent.Load(); n != 1 {
		t.Errorf("expected 1 request before the stop, got %d", n)
	}
}

func TestDirectRunner_FailedRunKeepsEarlierAnswers(t *testing.T) {
	var sent atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	run := func(output string) error {
		_, err := NewDirectRunner("", srv.URL, "openai", 1, 0).Run(t.Context(), requestFile(t, "a", "b"), output, RunOpts{})
		return err
	}

	output := filepath.Join(t.TempDir(), "output.jsonl")
	if err := os.WriteFile(output, []byte("paid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(output); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(output); string(data) != "paid" {
		t.Errorf("the earlier answers should survive, got %q", data)
	}
	if data, _ := os.ReadFile(output + ".partial"); strings.Count(string(data), "\n") != 2 {
		t.Errorf("the .partial file should hold both error lines, got %q", data)
	}

	if err := run(output); err == nil || !strings.Contains(err.Error(), output+".partial") {
		t.Errorf("a run that finds a .partial file should refuse and name it, got %v", err)
	}
	if n := sent.Load(); n != 2 {
		t.Errorf("the refused run should send nothing, got %d requests in all", n)
	}

	fresh := filepath.Join(t.TempDir(), "output.jsonl")
	if err := run(fresh); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(fresh); strings.Count(string(data), "\n") != 2 {
		t.Errorf("with no earlier output, the error lines should be at the final path, got %q", data)
	}
}

func TestDirectRunner_RefusesInputOfTheOtherFormat(t *testing.T) {
	for format, line := range map[string]string{
		"openai":    `{"custom_id":"b","params":{"prompt":"b"}}`,
		"anthropic": `{"custom_id":"b","body":{"prompt":"b"},"params":null}`,
	} {
		input := filepath.Join(t.TempDir(), "input.jsonl")
		if err := os.WriteFile(input, []byte(`{"custom_id":"a","body":{},"params":{}}`+"\n"+line), 0o600); err != nil {
			t.Fatal(err)
		}

		var sent atomic.Int64
		output := filepath.Join(t.TempDir(), "output.jsonl")
		_, err := NewDirectRunner("", countingServer(t, &sent), format, 1, 0).Run(t.Context(), input, output, RunOpts{})
		if err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), format) {
			t.Errorf("%s: error should name line 2 and the format, got %v", format, err)
		}
		if n := sent.Load(); n != 0 {
			t.Errorf("%s: expected no request, got %d", format, n)
		}
	}
}

func TestDirectRunner_RetriedFailureCarriesProviderMessage(t *testing.T) {
	var sent atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "the model is overloaded "+strings.Repeat("x", 2000))
	}))
	defer srv.Close()

	runner := NewDirectRunner("", srv.URL, "openai", 1, 0)
	runner.retry = provider.RetryConfig{MaxAttempts: 2}
	output := filepath.Join(t.TempDir(), "output.jsonl")
	if _, err := runner.Run(t.Context(), requestFile(t, "a"), output, RunOpts{}); err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(output)
	if n := sent.Load(); n != 2 || !strings.Contains(string(data), "HTTP 503: the model is overloaded") {
		t.Errorf("after %d attempts the line should carry the provider's message, got %q", n, data)
	}
	if len(data) > 1000 {
		t.Errorf("the message should be shortened, got a line of %d bytes", len(data))
	}
}

type closeHook struct {
	io.ReadCloser
	onClose func()
}

func (c closeHook) Close() error {
	c.onClose()
	return c.ReadCloser.Close()
}

type hookTransport struct{ onClose func() }

func (h hookTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		resp.Body = closeHook{resp.Body, h.onClose}
	}
	return resp, err
}

func TestDirectRunner_InterruptAfterTheLastAnswerCompletesTheFile(t *testing.T) {
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	var sent atomic.Int64
	runner := NewDirectRunner("", countingServer(t, &sent), "openai", 1, 0)
	// The body is closed once the answer has been read whole.
	runner.client.Transport = hookTransport{interrupt}

	output := filepath.Join(t.TempDir(), "output.jsonl")
	if err := os.WriteFile(output, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := runner.Run(ctx, requestFile(t, "a"), output, RunOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || result.Succeeded != 1 || result.OutputPath != output {
		t.Errorf("expected one answer at %s after the interrupt, got %+v", output, result)
	}
	if data, _ := os.ReadFile(output); !strings.Contains(string(data), "hello") {
		t.Errorf("the final file should hold the new answer, got %q", data)
	}
	if _, err := os.Stat(output + ".partial"); err == nil {
		t.Error("the .partial file should be gone")
	}
}

func TestDirectRunner_InterruptBeforeAnyLineLeavesNoPartial(t *testing.T) {
	ctx, interrupt := context.WithCancel(t.Context())
	interrupt()
	var sent atomic.Int64
	output := filepath.Join(t.TempDir(), "output.jsonl")
	result, err := NewDirectRunner("", countingServer(t, &sent), "openai", 1, 0).Run(ctx, requestFile(t, "a"), output, RunOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Succeeded != 0 || result.Total != 1 || result.OutputPath != "" {
		t.Errorf("expected 0 of 1 and no output file, got %+v", result)
	}
	for _, path := range []string{output, output + ".partial"} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s should not exist", path)
		}
	}
}

func TestDirectRunner_AnswersInFlightAtAWriteErrorAreKept(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	broken, err := os.Open(requestFile(t, "x"))
	if err != nil {
		t.Fatal(err)
	}
	defer broken.Close()
	stdout := os.Stdout
	os.Stdout = broken
	defer func() { os.Stdout = stdout }()

	var sent atomic.Int64
	bothSent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sent.Add(1) == 2 {
			close(bothSent)
			time.Sleep(200 * time.Millisecond) // the other answer meets the write error first
		}
		<-bothSent
		writeChatResponse(w, "m")
	}))
	defer srv.Close()

	_, err = NewDirectRunner("", srv.URL, "openai", 2, 0).Run(t.Context(), requestFile(t, "a", "b", "c", "d"), "-", RunOpts{})
	files, _ := filepath.Glob(filepath.Join(tmp, "*.jsonl"))
	if len(files) != 1 || err == nil || !strings.Contains(err.Error(), files[0]) {
		t.Fatalf("the error should name the file with the answers (%v), got %v", files, err)
	}
	if data, _ := os.ReadFile(files[0]); strings.Count(string(data), "hello") != 2 {
		t.Errorf("both answers in flight should be kept, got %q", data)
	}
	if n := sent.Load(); n != 2 {
		t.Errorf("no request should start after the write error, got %d", n)
	}
}

func TestSaveUnwritten_WithoutATemporaryFileTheLinesAreInTheText(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	t.Setenv("TMPDIR", missing)
	t.Setenv("TMP", missing)
	if text := saveUnwritten([]byte("a paid answer\n")); !strings.Contains(text, "a paid answer") {
		t.Errorf("the lines should be in the text, got %q", text)
	}
}
