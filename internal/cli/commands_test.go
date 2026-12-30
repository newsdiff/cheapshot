package cli

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/store"
	"github.com/spf13/cobra"
	_ "modernc.org/sqlite"
)

// TestMain lets a test start this binary as "cheapshot run": a closed stdout kills only a real process.
func TestMain(m *testing.M) {
	if os.Getenv("CHEAPSHOT_TEST_RUN") == "" {
		os.Exit(m.Run())
	}
	cmd := NewRunCmd()
	cmd.SetArgs(os.Args[1:])
	if cmd.Execute() != nil {
		os.Exit(1)
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func useConfig(t *testing.T, yaml string) {
	t.Helper()
	t.Setenv("CHEAPSHOT_CONFIG", writeFile(t, yaml))
	t.Setenv("CHEAPSHOT_DB", filepath.Join(t.TempDir(), "cheapshot.db"))
	for _, name := range []string{"CHEAPSHOT_PROVIDER", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_BASE_URL", "ANTHROPIC_BASE_URL"} {
		t.Setenv(name, "")
	}
}

func redirectStdout(t *testing.T) (path string) {
	t.Helper()
	path = writeFile(t, "")
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = f
	t.Cleanup(func() {
		os.Stdout = stdout
		_ = f.Close()
	})
	return path
}

func runCommand(t *testing.T, cmd *cobra.Command, args ...string) (stdout string, err error) {
	t.Helper()
	path := redirectStdout(t)
	cmd.SetArgs(args)
	cmd.SilenceUsage = true
	err = cmd.Execute()
	out, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(out), err
}

func TestPrepare_MaxTokensFromProfile(t *testing.T) {
	useConfig(t, "providers: {a: {format: anthropic, model: m, max_tokens: 700}, o: {model: m, max_tokens: 800}}")
	input := writeFile(t, "hello")

	for _, tt := range []struct {
		args []string
		want float64
	}{
		{[]string{"-p", "a"}, 700},
		{[]string{"-p", "o"}, 800},
		{[]string{"-p", "a", "--max-tokens", "50"}, 50},
	} {
		out, err := runCommand(t, NewPrepareCmd(), append(tt.args, "-i", input)...)
		if err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		var req struct{ Params, Body map[string]any }
		if err := json.Unmarshal([]byte(out), &req); err != nil {
			t.Fatal(err)
		}
		got := req.Params["max_tokens"]
		if req.Params == nil {
			got = req.Body["max_tokens"]
		}
		if got != tt.want {
			t.Errorf("%v: max_tokens = %v, want %v", tt.args, got, tt.want)
		}
	}
}

const (
	goodAnswer = `{"choices":[{"message":{"content":"fine"},"finish_reason":"stop"}]}`
	twoLines   = `{"custom_id":"good","body":{"prompt":"good"}}` + "\n" + `{"custom_id":"bad","body":{"prompt":"bad"}}`
)

func TestRun_FailedRequestExitsNonZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "bad") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, goodAnswer)
	}))
	defer srv.Close()
	useConfig(t, "providers: {stub: {mode: direct, base_url: '"+srv.URL+"'}}")
	input := writeFile(t, twoLines)
	output := filepath.Join(t.TempDir(), "out.jsonl")

	summary, err := runCommand(t, NewRunCmd(), "-p", "stub", "-i", input, "-o", output)
	if err == nil || !strings.Contains(err.Error(), "1 of 2 requests") {
		t.Errorf("error should count the failed requests, got %v", err)
	}
	if !strings.Contains(summary, `"failed": 1`) {
		t.Errorf("the summary should still be printed, got %q", summary)
	}
	if data, _ := os.ReadFile(output); strings.Count(string(data), "\n") != 2 {
		t.Errorf("both result lines should be written, got %q", data)
	}

	stdout, err := runCommand(t, NewRunCmd(), "-p", "stub", "-i", input)
	if err == nil || strings.Count(stdout, "\n") != 2 {
		t.Errorf("stdout mode: want both lines and an error, got %q, %v", stdout, err)
	}
}

func TestRun_FailedBatchExitsNonZero(t *testing.T) {
	batch := `{"id":"b1","status":"completed","output_file_id":"out","request_counts":{"total":2,"completed":1,"failed":1}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/files":
			_, _ = io.WriteString(w, `{"id":"f1"}`)
		case "/v1/files/out/content":
			_, _ = io.WriteString(w, `{"custom_id":"good","response":{"status_code":200,"body":`+goodAnswer+`}}`+"\n")
		default:
			_, _ = io.WriteString(w, batch)
		}
	}))
	defer srv.Close()
	useConfig(t, "")
	t.Setenv("OPENAI_API_KEY", "test")
	t.Setenv("OPENAI_BASE_URL", srv.URL)

	stdout, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", writeFile(t, twoLines))
	if err == nil || !strings.Contains(err.Error(), "1 of 2 requests") {
		t.Errorf("a request without a result line should count as failed, got %v", err)
	}
	if strings.Count(stdout, "\n") != 1 {
		t.Errorf("the good answer should be on stdout, got %q", stdout)
	}
}

func TestRun_InterruptedBatchExitsNonZero(t *testing.T) {
	var interrupt sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			interrupt.Do(func() {
				if self, err := os.FindProcess(os.Getpid()); err != nil || self.Signal(os.Interrupt) != nil {
					t.Error("could not send the interrupt")
				}
			})
		}
		_, _ = io.WriteString(w, `{"id":"b1","status":"in_progress"}`)
	}))
	defer srv.Close()
	useConfig(t, "")
	t.Setenv("OPENAI_API_KEY", "test")
	t.Setenv("OPENAI_BASE_URL", srv.URL)

	_, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", writeFile(t, twoLines))
	if err == nil {
		t.Fatal("an interrupted batch run should end in an error")
	}
	for _, want := range []string{"batch b1 goes on at openai", "cheapshot results -p openai -b b1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should contain %q, got: %v", want, err)
		}
	}
}

func TestExtract_UnreadableLineExitsNonZero(t *testing.T) {
	useConfig(t, "")
	good := `{"custom_id":"a","response":{"body":` + goodAnswer + `}}`
	input := writeFile(t, good+"\n"+`{"custom_id":"b","response":{"body":null}}`+"\n"+good)

	stdout, err := runCommand(t, NewExtractCmd(), "-i", input)
	if err == nil || !strings.Contains(err.Error(), "1 of 3 lines") {
		t.Errorf("error should count the lines without an answer, got %v", err)
	}
	if stdout != "fine\nfine\n" {
		t.Errorf("the good lines should be written, got %q", stdout)
	}
}

func TestExtract_ATagAlone(t *testing.T) {
	useConfig(t, "providers: {}")
	const line = `{"custom_id":"a","response":{"status_code":200,"body":{"model":"m","choices":[{"message":{"content":"Paris"}}]}}}` + "\n"
	stdout, err := runCommand(t, NewExtractCmd(), "--tag", "openai", "-i", writeFile(t, line))
	if want := `{"tag":"openai","text":"Paris"}` + "\n"; err != nil || stdout != want {
		t.Errorf("got %q, %v, want %q", stdout, err, want)
	}
}

func TestExtract_ReportsConfigError(t *testing.T) {
	useConfig(t, "providers: [")
	input := writeFile(t, `{"custom_id":"a","response":{"body":`+goodAnswer+`}}`)

	for _, args := range [][]string{{"-i", input}, {"-i", input, "--meta"}} {
		if _, err := runCommand(t, NewExtractCmd(), args...); err == nil {
			t.Errorf("%v: expected the config error", args)
		}
	}
}

func TestExtract_NothingTakesAnAnswersPlace(t *testing.T) {
	useConfig(t, "")
	line := func(id, content string) string {
		return `{"custom_id":"` + id + `","response":{"body":{"choices":[{"message":{"content":` + content + `}}]}}}` + "\n"
	}
	good := line("good", `"{\"move\":\"e4\",\"n\":12345678901234567890}"`)

	for _, tt := range []struct {
		name, bad string
		args      []string
		want      string
	}{
		{"null", line("bad", `null`), nil, `{"move":"e4","n":12345678901234567890}`},
		{"empty", line("bad", `""`), nil, `{"move":"e4","n":12345678901234567890}`},
		{"only thinking", line("bad", `"<think>x</think>"`), []string{"--strip-thinking"}, `{"move":"e4","n":12345678901234567890}`},
		{"not JSON", line("bad", `"sorry"`), []string{"--json"}, `{"id":"good","move":"e4","n":12345678901234567890,"text":"{\"move\":\"e4\",\"n\":12345678901234567890}"}`},
		{"JSON null", line("bad", `"null"`), []string{"--json", "--field", "move"}, `{"id":"good","text":"e4"}`},
		{"field missing", line("bad", `"{\"other\":1}"`), []string{"--field", "move"}, "e4"},
		{"field of no JSON", line("bad", `"sorry"`), []string{"--field", "n"}, "12345678901234567890"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, err := runCommand(t, NewExtractCmd(), append(tt.args, "-i", writeFile(t, tt.bad+good))...)
			if err == nil || !strings.Contains(err.Error(), "1 of 2 lines") {
				t.Errorf("error should count the line without an answer, got %v", err)
			}
			if stdout != tt.want+"\n" {
				t.Errorf("only the good answer should be written, got %q, want %q", stdout, tt.want)
			}
		})
	}
}

func TestExtract_EmptyInputExitsNonZero(t *testing.T) {
	useConfig(t, "")
	for _, content := range []string{"", "\n \n"} {
		_, err := runCommand(t, NewExtractCmd(), "-i", writeFile(t, content))
		if err == nil || !strings.Contains(err.Error(), "empty input") {
			t.Errorf("%q: expected the empty input error, got %v", content, err)
		}
	}
}

func TestPrepare_BackslashNIsALineBreakOnlyInTheFlag(t *testing.T) {
	useConfig(t, "")
	t.Setenv("OPENAI_API_KEY", "test")
	input := writeFile(t, "x")
	const template = `C:\new {{.text}}`

	for flag, want := range map[string]string{
		"--template":      "C:\new x",
		"--template-file": `C:\new x`,
	} {
		arg := template
		if flag == "--template-file" {
			arg = writeFile(t, template)
		}
		out, err := runCommand(t, NewPrepareCmd(), "-m", "m", "-i", input, flag, arg)
		if err != nil {
			t.Fatal(err)
		}
		var req struct {
			Body struct{ Messages []struct{ Content string } }
		}
		if err := json.Unmarshal([]byte(out), &req); err != nil {
			t.Fatal(err)
		}
		if got := req.Body.Messages[0].Content; got != want {
			t.Errorf("%s: content = %q, want %q", flag, got, want)
		}
	}
}

func TestFlags_NotAboveZeroAreRefused(t *testing.T) {
	useConfig(t, "providers: {stub: {mode: direct, base_url: 'http://127.0.0.1:1', model: m}}")
	input := writeFile(t, `{"custom_id":"a","text":"T","body":{}}`)

	for _, tt := range []struct {
		newCmd      func() *cobra.Command
		flag, value string
	}{
		{NewPrepareCmd, "--max-tokens", "0"},
		{NewPrepareCmd, "--max-tokens", "-4"},
		{NewRunCmd, "--concurrency", "0"},
		{NewRunCmd, "--concurrency", "-4"},
		{NewRunCmd, "--timeout", "0s"},
		{NewRunCmd, "--timeout", "-5s"},
		{NewRunCmd, "--poll-interval", "0s"},
		{NewRunCmd, "--poll-interval", "-5s"},
	} {
		_, err := runCommand(t, tt.newCmd(), "-p", "stub", "-i", input, tt.flag, tt.value)
		if err == nil || !strings.Contains(err.Error(), tt.flag+" "+tt.value) {
			t.Errorf("%s %s: error should name the flag and the value, got %v", tt.flag, tt.value, err)
		}
	}
}

const (
	goodLine         = `{"id":"batch_req_1","custom_id":"good","response":{"status_code":200,"request_id":"r1","body":` + goodAnswer + `},"error":null}` + "\n"
	errorFileLine    = `{"id":"batch_req_2","custom_id":"bad","response":{"status_code":400,"request_id":"r2","body":{"error":{"message":"Unknown parameter","type":"invalid_request_error","param":"x","code":"unknown_parameter"}}},"error":null}` + "\n"
	endedOpenAI      = `{"id":"b1","status":"completed","output_file_id":"out","error_file_id":"err"}`
	endedAnthropic   = `{"id":"b1","processing_status":"ended"}`
	goodAnthropic    = `{"custom_id":"good","result":{"type":"succeeded","message":{"content":[{"type":"text","text":"fine"}]}}}` + "\n"
	erroredAnthropic = `{"custom_id":"bad","result":{"type":"errored","error":{"type":"invalid_request"}}}` + "\n"
)

// useBatchServer serves files by path; every other request gets the batch object. It counts the submissions.
func useBatchServer(t *testing.T, batch string, files map[string]string) (submissions *atomic.Int64) {
	t.Helper()
	submissions = new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, isFile := files[r.URL.Path]
		switch {
		case r.Method == http.MethodPost:
			submissions.Add(1)
			_, _ = io.WriteString(w, `{"id":"b1"}`)
		case isFile:
			_, _ = io.WriteString(w, content)
		case strings.HasSuffix(r.URL.Path, "/content"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, batch)
		}
	}))
	t.Cleanup(srv.Close)
	useConfig(t, "")
	for _, name := range []string{"OPENAI", "ANTHROPIC"} {
		t.Setenv(name+"_API_KEY", "test")
		t.Setenv(name+"_BASE_URL", srv.URL)
	}
	return submissions
}

func openAIFiles(output, errors string) map[string]string {
	return map[string]string{"/v1/files/out/content": output, "/v1/files/err/content": errors}
}

func anthropicFiles(results string) map[string]string {
	return map[string]string{"/v1/messages/batches/b1/results": results}
}

func batchInput(t *testing.T) string {
	t.Helper()
	return writeFile(t, `{"custom_id":"good","body":{},"params":{}}`+"\n"+`{"custom_id":"bad","body":{},"params":{}}`)
}

func TestBatch_AnyRequestWithoutSuccessExitsNonZero(t *testing.T) {
	for _, tt := range []struct {
		name, provider, batch string
		files                 map[string]string
		want                  string
	}{
		{"openai error file", "openai", endedOpenAI, openAIFiles(goodLine, errorFileLine), "1 of 2 requests"},
		{"openai error file with a 200", "openai", endedOpenAI, openAIFiles(goodLine, strings.Replace(errorFileLine, "400", "200", 1)), "1 of 2 requests"},
		{"openai not JSON", "openai", endedOpenAI, openAIFiles(goodLine+"{\n", ""), "1 of 2 requests"},
		{"openai error set", "openai", endedOpenAI, openAIFiles(goodLine+`{"response":{"status_code":200},"error":{"code":"x"}}`, ""), "1 of 2 requests"},
		{"openai no response", "openai", endedOpenAI, openAIFiles(goodLine+`{"response":null,"error":null}`, ""), "1 of 2 requests"},
		{"openai status 500", "openai", endedOpenAI, openAIFiles(goodLine+`{"response":{"status_code":500},"error":null}`, ""), "1 of 2 requests"},
		{"openai request missing", "openai", endedOpenAI, openAIFiles(goodLine, ""), "1 of 2 requests"},
		{"openai failed", "openai", `{"id":"b1","status":"failed"}`, nil, "2 of 2 requests"},
		{"openai expired", "openai", `{"id":"b1","status":"expired"}`, nil, "2 of 2 requests"},
		{"openai cancelled", "openai", `{"id":"b1","status":"cancelled"}`, nil, "2 of 2 requests"},
		{"anthropic errored", "anthropic", endedAnthropic, anthropicFiles(goodAnthropic + erroredAnthropic), "1 of 2 requests"},
		{"anthropic expired", "anthropic", endedAnthropic, anthropicFiles(goodAnthropic + `{"result":{"type":"expired"}}`), "1 of 2 requests"},
		{"anthropic canceled", "anthropic", endedAnthropic, anthropicFiles(goodAnthropic + `{"result":{"type":"canceled"}}`), "1 of 2 requests"},
		{"anthropic not JSON", "anthropic", endedAnthropic, anthropicFiles(goodAnthropic + "{"), "1 of 2 requests"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useBatchServer(t, tt.batch, tt.files)
			dir := t.TempDir()

			_, err := runCommand(t, NewRunCmd(), "-p", tt.provider, "-i", batchInput(t), "-o", filepath.Join(dir, "run"))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("run: want %q, got %v", tt.want, err)
			}
			summary, err := runCommand(t, NewResultsCmd(), "-p", tt.provider, "-b", "b1", "-o", filepath.Join(dir, "results"))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("results: want %q, got %v", tt.want, err)
			}
			if !strings.Contains(summary, `"total": 2`) {
				t.Errorf("the summary should count both requests, got %q", summary)
			}
		})
	}
}

func TestBatch_FailedLineBesideEnoughSuccessesExitsNonZero(t *testing.T) {
	answers := func(good string) string { return good + strings.Replace(good, "good", "bad", 1) }
	for _, tt := range []struct {
		name, provider, batch string
		files                 map[string]string
		want                  string
	}{
		{"openai error file", "openai", endedOpenAI, openAIFiles(answers(goodLine), errorFileLine), "1 of 3 requests"},
		{"openai not JSON", "openai", endedOpenAI, openAIFiles(answers(goodLine)+"{\n", ""), "1 of 3 requests"},
		{"openai one request answered twice", "openai", endedOpenAI, openAIFiles(goodLine+goodLine, ""), "1 of 2 requests"},
		{"anthropic errored", "anthropic", endedAnthropic, anthropicFiles(answers(goodAnthropic) + erroredAnthropic), "1 of 3 requests"},
		{"anthropic not JSON", "anthropic", endedAnthropic, anthropicFiles(answers(goodAnthropic) + "{"), "1 of 3 requests"},
		{"anthropic one request answered twice", "anthropic", endedAnthropic, anthropicFiles(goodAnthropic + goodAnthropic), "1 of 2 requests"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useBatchServer(t, tt.batch, tt.files)
			dir := t.TempDir()
			for name, run := range map[string]func() (string, error){
				"run": func() (string, error) {
					return runCommand(t, NewRunCmd(), "-p", tt.provider, "-i", batchInput(t), "-o", filepath.Join(dir, "run"))
				},
				"results": func() (string, error) {
					if _, err := runCommand(t, NewSubmitCmd(), "-p", tt.provider, "-i", batchInput(t)); err != nil {
						t.Fatal(err)
					}
					return runCommand(t, NewResultsCmd(), "-p", tt.provider, "-b", "b1", "-o", filepath.Join(dir, "results"))
				},
			} {
				t.Setenv("CHEAPSHOT_DB", filepath.Join(t.TempDir(), "cheapshot.db"))
				summary, err := run()
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%s: want %q, got %v", name, tt.want, err)
				}
				if !strings.Contains(summary, `"failed": 1`) {
					t.Errorf("%s: the summary should count the failed line, got %q", name, summary)
				}
			}
		})
	}
}

func TestList_CountsTheFailuresOfABatchWithoutResultLines(t *testing.T) {
	for _, tt := range []struct{ name, provider, batch string }{
		{"counted by the provider", "openai", `{"id":"b1","status":"failed","request_counts":{"total":2,"failed":2}}`},
		{"refused as a whole", "openai", `{"id":"b1","status":"failed"}`},
		{"expired", "anthropic", `{"id":"b1","processing_status":"ended","request_counts":{"expired":2}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useBatchServer(t, tt.batch, anthropicFiles(""))
			for name, download := range map[string]func() error{
				"run": func() error {
					_, err := runCommand(t, NewRunCmd(), "-p", tt.provider, "-i", batchInput(t))
					return err
				},
				"results": func() error {
					if _, err := runCommand(t, NewSubmitCmd(), "-p", tt.provider, "-i", batchInput(t)); err != nil {
						t.Fatal(err)
					}
					_, err := runCommand(t, NewResultsCmd(), "-p", tt.provider, "-b", "b1", "-o", filepath.Join(t.TempDir(), "out"))
					return err
				},
			} {
				t.Setenv("CHEAPSHOT_DB", filepath.Join(t.TempDir(), "cheapshot.db"))
				if err := download(); err == nil {
					t.Errorf("%s: expected an error", name)
				}
				if list, err := runCommand(t, NewListCmd(), "--json"); err != nil || !strings.Contains(list, `"failed": 2`) {
					t.Errorf("%s: the list should show 2 failed, got %s, %v", name, list, err)
				}
			}
		})
	}
}

func TestList_DownloadWithoutLinesKeepsTheRecordedCounts(t *testing.T) {
	useConfig(t, "")
	db, err := store.Open(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // best-effort cleanup
	id, err := db.RecordSubmitted("openai", "in", "", &provider.SubmitResult{RemoteBatchID: "b1", RequestCount: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkCompleted(id, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkDownloaded(id, "", 0, 0); err != nil {
		t.Fatal(err)
	}
	batch, err := db.GetBatch(id)
	if err != nil {
		t.Fatal(err)
	}
	if batch.Status != store.StatusDownloaded || batch.SucceededCount != 1 || batch.FailedCount != 2 {
		t.Errorf("want downloaded with 1 and 2, got %s with %d and %d", batch.Status, batch.SucceededCount, batch.FailedCount)
	}
}

// useBrokenStdout makes every write to stdout fail.
func useBrokenStdout(t *testing.T) {
	t.Helper()
	f, err := os.Open(writeFile(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = f
	t.Cleanup(func() {
		os.Stdout = stdout
		_ = f.Close()
	})
}

func execute(cmd *cobra.Command, args ...string) error {
	cmd.SetArgs(args)
	cmd.SilenceUsage = true
	return cmd.Execute()
}

func wantOneFileNamed(t *testing.T, dir, message, content string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	unwritten, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	files = append(files, unwritten...)
	if len(files) != 1 {
		t.Fatalf("one file should hold the answers, got %v; the error: %s", files, message)
	}
	if !strings.Contains(message, files[0]) {
		t.Errorf("the error should name %s, got %s", files[0], message)
	}
	if data, _ := os.ReadFile(files[0]); !strings.Contains(string(data), content) {
		t.Errorf("the answer should be kept, got %q", data)
	}
}

func TestRun_BatchAnswersSurviveAStdoutThatCannotBeWritten(t *testing.T) {
	useBatchServer(t, endedOpenAI, openAIFiles(goodLine, errorFileLine))
	input := batchInput(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	useBrokenStdout(t)

	err := execute(NewRunCmd(), "-p", "openai", "-i", input)
	if err == nil {
		t.Fatal("expected an error")
	}
	wantOneFileNamed(t, tmp, err.Error(), goodLine+errorFileLine)
}

func useDirectServer(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, goodAnswer)
	}))
	t.Cleanup(srv.Close)
	useConfig(t, "providers: {stub: {mode: direct, base_url: '"+srv.URL+"'}}")
}

func TestRun_DirectAnswersSurviveAStdoutThatCannotBeWritten(t *testing.T) {
	useDirectServer(t)
	input := writeFile(t, `{"custom_id":"a","body":{}}`)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	useBrokenStdout(t)

	err := execute(NewRunCmd(), "-p", "stub", "-i", input)
	if err == nil {
		t.Fatal("expected an error")
	}
	wantOneFileNamed(t, tmp, err.Error(), `"fine"`)
}

func TestRun_AClosedPipeBehindStdoutDoesNotLoseAnswers(t *testing.T) {
	for name, use := range map[string]func(){
		"openai": func() { useBatchServer(t, endedOpenAI, openAIFiles(goodLine, errorFileLine)) },
		"stub":   func() { useDirectServer(t) },
	} {
		use()
		tmp := t.TempDir()
		input := batchInput(t)
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_ = reader.Close()
		var stderr strings.Builder
		cmd := exec.Command(os.Args[0], "-p", name, "-i", input, "-c", "1") //nolint:gosec // this test binary
		cmd.Env = append(os.Environ(), "CHEAPSHOT_TEST_RUN=1", "TMPDIR="+tmp)
		cmd.Stdout, cmd.Stderr = writer, &stderr
		err = cmd.Run()
		_ = writer.Close()
		if err == nil {
			t.Errorf("%s: expected a non-zero exit", name)
		}
		wantOneFileNamed(t, tmp, stderr.String(), `"fine"`)
	}
}

func TestResults_ASummaryThatCannotBeWrittenIsAnError(t *testing.T) {
	useBatchServer(t, endedOpenAI, openAIFiles(goodLine, ""))
	if _, err := runCommand(t, NewSubmitCmd(), "-p", "openai", "-i", writeFile(t, `{"custom_id":"good","body":{}}`)); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "out")
	useBrokenStdout(t)

	if err := execute(NewResultsCmd(), "-p", "openai", "-b", "b1", "-o", output); err == nil {
		t.Error("expected an error")
	}
	if data, _ := os.ReadFile(output); string(data) != goodLine {
		t.Errorf("the answers should be in the file, got %q", data)
	}
}

func TestRun_FailedBatchLinesReachStdout(t *testing.T) {
	useBatchServer(t, endedOpenAI, openAIFiles("", errorFileLine))
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	stdout, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", batchInput(t))
	if err == nil || stdout != errorFileLine {
		t.Errorf("want the error line and an error, got %q, %v", stdout, err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("no temporary file should be left, got %v", left)
	}
}

func TestRun_BrokenDownloadToStdoutKeepsWhatArrived(t *testing.T) {
	useBatchServer(t, endedOpenAI, map[string]string{"/v1/files/out/content": goodLine})
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	_, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", batchInput(t))
	partial, _ := filepath.Glob(filepath.Join(tmp, "*", "*.partial"))
	if len(partial) != 1 || err == nil || !strings.Contains(err.Error(), partial[0]) {
		t.Fatalf("error should name the file with what arrived (%v), got %v", partial, err)
	}
	if data, _ := os.ReadFile(partial[0]); string(data) != goodLine {
		t.Errorf("the good answer should be kept, got %q", data)
	}
}

func TestResults_KeepsEarlierAnswers(t *testing.T) {
	for _, tt := range []struct {
		name, provider, batch string
		files                 map[string]string
		partial               string
	}{
		{"openai error lines", "openai", endedOpenAI, openAIFiles("", errorFileLine), errorFileLine},
		{"anthropic error lines", "anthropic", endedAnthropic, anthropicFiles(erroredAnthropic), erroredAnthropic},
		{"no line at all", "openai", `{"id":"b1","status":"failed"}`, nil, ""},
		{"download breaks off", "openai", endedOpenAI, map[string]string{"/v1/files/out/content": goodLine}, goodLine},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useBatchServer(t, tt.batch, tt.files)
			if _, err := runCommand(t, NewSubmitCmd(), "-p", tt.provider, "-i", batchInput(t)); err != nil {
				t.Fatal(err)
			}
			output := writeFile(t, "paid")
			results := func() error {
				_, err := runCommand(t, NewResultsCmd(), "-p", tt.provider, "-b", "b1", "-o", output)
				return err
			}

			if err := results(); err == nil {
				t.Error("expected an error")
			}
			if data, _ := os.ReadFile(output); string(data) != "paid" {
				t.Errorf("the earlier answers should survive, got %q", data)
			}
			data, err := os.ReadFile(output + ".partial")
			if string(data) != tt.partial || (err == nil) != (tt.partial != "") {
				t.Errorf(".partial = %q (%v), want %q", data, err, tt.partial)
			}
			if tt.partial == "" {
				return
			}
			if err := results(); err == nil || !strings.Contains(err.Error(), output+".partial") {
				t.Errorf("a download that finds a .partial file should refuse and name it, got %v", err)
			}
		})
	}
}

func TestRun_BatchIsNotSubmittedWhenItsOutputIsRefused(t *testing.T) {
	submissions := useBatchServer(t, endedOpenAI, openAIFiles(goodLine, ""))
	output := filepath.Join(t.TempDir(), "out.jsonl")
	if err := os.WriteFile(output+".partial", []byte("paid"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", batchInput(t), "-o", output)
	if err == nil || !strings.Contains(err.Error(), output+".partial") {
		t.Errorf("error should name the .partial file, got %v", err)
	}
	if n := submissions.Load(); n != 0 {
		t.Errorf("nothing should be submitted, got %d requests", n)
	}
	if data, _ := os.ReadFile(output + ".partial"); string(data) != "paid" {
		t.Errorf("the .partial file should be untouched, got %q", data)
	}
}

func TestSubmit_RefusesWhatDirectModeRefuses(t *testing.T) {
	submissions := useBatchServer(t, endedOpenAI, nil)
	for name, input := range map[string]string{
		"repeated id": `{"custom_id":"a","body":{},"params":{}}` + "\n" + `{"custom_id":"a","body":{},"params":{}}`,
		"null body":   `{"custom_id":"a","body":{},"params":{}}` + "\n" + `{"custom_id":"b","body":null,"params":null}`,
	} {
		for _, provider := range []string{"openai", "anthropic"} {
			_, err := runCommand(t, NewSubmitCmd(), "-p", provider, "-i", writeFile(t, input))
			if err == nil || !strings.Contains(err.Error(), "2") {
				t.Errorf("%s, %s: error should name line 2, got %v", provider, name, err)
			}
		}
	}
	if n := submissions.Load(); n != 0 {
		t.Errorf("nothing should be submitted, got %d requests", n)
	}
}

func TestRun_PollIntervalBelowOneSecond(t *testing.T) {
	var polls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/files/out/content":
			_, _ = io.WriteString(w, goodLine)
		case r.Method == http.MethodGet && polls.Add(1) == 1:
			_, _ = io.WriteString(w, `{"id":"b1","status":"in_progress"}`)
		default:
			_, _ = io.WriteString(w, `{"id":"b1","status":"completed","output_file_id":"out"}`)
		}
	}))
	defer srv.Close()
	useConfig(t, "")
	t.Setenv("OPENAI_API_KEY", "test")
	t.Setenv("OPENAI_BASE_URL", srv.URL)

	start := time.Now()
	if _, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", writeFile(t, `{"custom_id":"good","body":{}}`), "--poll-interval", "10ms"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("a poll interval of 10ms was not used: the run took %s", took)
	}
}

func TestPrepare_UnknownProfileFails(t *testing.T) {
	useConfig(t, "providers: {stub: {model: m}}")
	input := writeFile(t, "hello")
	_, err := runCommand(t, NewPrepareCmd(), "-p", "stbu", "-m", "m", "-i", input)
	if err == nil || !strings.Contains(err.Error(), `"stbu"`) || !strings.Contains(err.Error(), "stub") {
		t.Errorf("error should name the unknown profile and the known ones, got %v", err)
	}
	if _, err := runCommand(t, NewPrepareCmd(), "-p", "anthropic", "-m", "m", "--max-tokens", "5", "-i", input); err != nil {
		t.Errorf("a format name needs no profile, got %v", err)
	}
}

func TestPrepare_ExtraBodyMustBeJSON(t *testing.T) {
	useConfig(t, "providers: {stub: {model: m}}")
	for value, wantErr := range map[string]bool{"stop=END": true, `stop="END"`: false, `k={"a":}`: true} {
		_, err := runCommand(t, NewPrepareCmd(), "-p", "stub", "-i", writeFile(t, "x"), "--extra-body", value)
		if (err != nil) != wantErr || (wantErr && !strings.Contains(err.Error(), "not JSON")) {
			t.Errorf("%s: want an error: %v, got %v", value, wantErr, err)
		}
	}
}

func TestPrepare_TextAndFileTogetherAreRefused(t *testing.T) {
	useConfig(t, "providers: {stub: {model: m}}")
	file := writeFile(t, "{{.text}}")
	for _, flag := range []string{"system", "template"} {
		_, err := runCommand(t, NewPrepareCmd(), "-p", "stub", "-i", writeFile(t, "x"), "--"+flag, "{{.text}}", "--"+flag+"-file", file)
		if err == nil || !strings.Contains(err.Error(), flag+"-file") {
			t.Errorf("--%s with --%s-file should be refused, got %v", flag, flag, err)
		}
	}
}

func TestBatch_PollRefusedByTheProviderEnds(t *testing.T) {
	for _, name := range []string{"openai", "anthropic"} {
		for _, code := range []int{http.StatusUnauthorized, http.StatusNotFound} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.WriteHeader(code)
				}
				_, _ = io.WriteString(w, `{"id":"b1"}`)
			}))
			t.Cleanup(srv.Close)
			useConfig(t, "")
			t.Setenv(strings.ToUpper(name)+"_API_KEY", "test")
			t.Setenv(strings.ToUpper(name)+"_BASE_URL", srv.URL)

			// Interrupts a run that polls for ever.
			limit := time.AfterFunc(3*time.Second, func() {
				self, _ := os.FindProcess(os.Getpid())
				_ = self.Signal(os.Interrupt)
			})
			_, err := runCommand(t, NewRunCmd(), "-p", name, "-i", batchInput(t), "--poll-interval", "10ms")
			limit.Stop()
			if want := "HTTP " + strconv.Itoa(code); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: want %s, got %v", name, want, err)
			}
		}
	}
}

func TestBatch_UsesTheKeyAndAddressOfTheProfile(t *testing.T) {
	for _, name := range []string{"openai", "anthropic"} {
		var keys sync.Map
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			keys.Store(r.Header.Get("Authorization")+r.Header.Get("x-api-key"), true)
			_, _ = io.WriteString(w, `{"id":"b1","status":"failed","processing_status":"ended"}`)
		}))
		t.Cleanup(srv.Close)
		useConfig(t, "providers: {"+name+": {base_url: '"+srv.URL+"', api_key_env: OTHER_KEY}}")
		t.Setenv(strings.ToUpper(name)+"_API_KEY", "standard")
		t.Setenv(strings.ToUpper(name)+"_BASE_URL", "http://127.0.0.1:1")
		t.Setenv("OTHER_KEY", "named")

		if _, err := runCommand(t, NewSubmitCmd(), "-p", name, "-i", batchInput(t)); err != nil {
			t.Errorf("%s submit: %v", name, err)
		}
		if _, err := runCommand(t, NewRunCmd(), "-p", name, "-i", batchInput(t)); err == nil || strings.Contains(err.Error(), "127.0.0.1:1") {
			t.Errorf("%s run: want the failed batch's error from the profile's address, got %v", name, err)
		}
		keys.Range(func(key, _ any) bool {
			if !strings.HasSuffix(key.(string), "named") {
				t.Errorf("%s: a request carried the key %q", name, key)
			}
			return true
		})
	}
}

// changeDB runs one statement on the local database, behind the back of the commands.
func changeDB(t *testing.T, statement string) {
	t.Helper()
	db, err := sql.Open("sqlite", config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // best-effort cleanup
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

func TestBatch_AcceptedButNotRecordedCanStillBeFetched(t *testing.T) {
	useBatchServer(t, endedOpenAI, openAIFiles(goodLine, ""))
	if _, err := runCommand(t, NewListCmd()); err != nil { // creates the tables
		t.Fatal(err)
	}
	changeDB(t, `CREATE TRIGGER refuse BEFORE INSERT ON batches BEGIN SELECT RAISE(ABORT, 'disk full'); END`)

	stdout, err := runCommand(t, NewSubmitCmd(), "-p", "openai", "-i", batchInput(t))
	if !strings.Contains(stdout, `"batch_id": "b1"`) {
		t.Errorf("submit should print the id of the batch, got %q", stdout)
	}
	_, runErr := runCommand(t, NewRunCmd(), "-p", "openai", "-i", batchInput(t))
	for name, err := range map[string]error{"submit": err, "run": runErr} {
		if err == nil || !strings.Contains(err.Error(), "disk full") || !strings.Contains(err.Error(), "cheapshot results -p openai -b b1") {
			t.Errorf("%s: error should say what failed and how to fetch the batch, got %v", name, err)
		}
	}

	output := writeFile(t, "earlier")
	summary, err := runCommand(t, NewResultsCmd(), "-p", "openai", "-b", "b1", "-o", output)
	if err == nil || !strings.Contains(err.Error(), "does not know batch b1") || !strings.Contains(summary, `"succeeded": 1`) {
		t.Errorf("results should count the answer and say that the batch is unknown, got %s, %v", summary, err)
	}
	if data, _ := os.ReadFile(output); string(data) != goodLine {
		t.Errorf("the answer should take the name of the file, got %q", data)
	}
}

func TestBatch_MoreAnswersThanRequestsExitsNonZero(t *testing.T) {
	three := func(good string) string {
		return good + strings.Replace(good, "good", "bad", 1) + strings.Replace(good, "good", "stranger", 1)
	}
	for name, use := range map[string]func(){
		"openai":    func() { useBatchServer(t, endedOpenAI, openAIFiles(three(goodLine), "")) },
		"anthropic": func() { useBatchServer(t, endedAnthropic, anthropicFiles(three(goodAnthropic))) },
	} {
		use()
		_, err := runCommand(t, NewRunCmd(), "-p", name, "-i", batchInput(t))
		if err == nil || !strings.Contains(err.Error(), "1 of 3 requests") {
			t.Errorf("%s run: want 1 of 3, got %v", name, err)
		}
		_, err = runCommand(t, NewResultsCmd(), "-p", name, "-b", "b1", "-o", filepath.Join(t.TempDir(), "out"))
		if err == nil || !strings.Contains(err.Error(), "1 of 3 requests") {
			t.Errorf("%s results: want 1 of 3, got %v", name, err)
		}
	}
}

func TestBatch_AnswerWithoutAnIDIsNoSuccess(t *testing.T) {
	useBatchServer(t, endedOpenAI, openAIFiles(goodLine+strings.Replace(goodLine, `"custom_id":"good",`, "", 1), ""))
	_, err := runCommand(t, NewRunCmd(), "-p", "openai", "-i", batchInput(t))
	if err == nil || !strings.Contains(err.Error(), "1 of 2 requests") {
		t.Errorf("want 1 of 2, got %v", err)
	}
}

func submitted(t *testing.T, batch string) {
	t.Helper()
	useBatchServer(t, batch, openAIFiles(goodLine, errorFileLine))
	if _, err := runCommand(t, NewSubmitCmd(), "-p", "openai", "-i", batchInput(t)); err != nil {
		t.Fatal(err)
	}
}

func TestStatus_FailedBatchExitsNonZero(t *testing.T) {
	for batch, want := range map[string]string{
		`{"id":"b1","status":"failed"}`: "2 of 2 requests",
		`{"id":"b1","status":"completed","request_counts":{"total":2,"completed":1,"failed":1}}`: "1 of 2 requests",
		`{"id":"b1","status":"completed","request_counts":{"total":2,"completed":2}}`:            "",
		`{"id":"b1","status":"in_progress","request_counts":{"total":2}}`:                        "",
	} {
		submitted(t, batch)
		_, err := runCommand(t, NewStatusCmd(), "-p", "openai", "-b", "b1")
		if (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", batch, want, err)
		}
	}
}

func TestStatus_InterruptedWatchExitsNonZero(t *testing.T) {
	submitted(t, `{"id":"b1","status":"in_progress"}`)
	interrupt := time.AfterFunc(300*time.Millisecond, func() {
		if self, err := os.FindProcess(os.Getpid()); err != nil || self.Signal(os.Interrupt) != nil {
			t.Error("could not send the interrupt")
		}
	})
	defer interrupt.Stop()
	_, err := runCommand(t, NewStatusCmd(), "-p", "openai", "-b", "b1", "--watch")
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("want the interruption, got %v", err)
	}
}

func TestStatus_LeavesADownloadedBatchAsItIs(t *testing.T) {
	submitted(t, `{"id":"b1","status":"completed","output_file_id":"out","error_file_id":"err","request_counts":{"total":2,"completed":2}}`)
	_, _ = runCommand(t, NewResultsCmd(), "-p", "openai", "-b", "b1", "-o", filepath.Join(t.TempDir(), "out"))
	_, _ = runCommand(t, NewStatusCmd(), "-p", "openai", "-b", "b1")

	list, err := runCommand(t, NewListCmd(), "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"status": "downloaded"`, `"succeeded": 1`, `"failed": 1`} {
		if !strings.Contains(list, want) {
			t.Errorf("the list should still show %s, got %s", want, list)
		}
	}
	if out, _ := runCommand(t, NewRecoverCmd()); !strings.Contains(out, `"recovered": 0`) {
		t.Errorf("recover should not take the batch up again, got %s", out)
	}
}

func TestStatus_LeavesACancelledBatchAsItIs(t *testing.T) {
	submitted(t, `{"id":"b1","status":"cancelled"}`)
	if _, err := runCommand(t, NewCancelCmd(), "-p", "openai", "-b", "b1"); err != nil {
		t.Fatal(err)
	}
	_, _ = runCommand(t, NewStatusCmd(), "-p", "openai", "-b", "b1")

	if list, _ := runCommand(t, NewListCmd(), "--json"); !strings.Contains(list, `"status": "cancelled"`) {
		t.Errorf("the batch should stay cancelled, got %s", list)
	}
	if out, _ := runCommand(t, NewRecoverCmd()); !strings.Contains(out, `"recovered": 0`) {
		t.Errorf("recover should not take the batch up again, got %s", out)
	}
}

func TestRecover_TakesUpOnlyWhatCanBePolled(t *testing.T) {
	submitted(t, `{"id":"b1","status":"in_progress"}`)
	for _, status := range []string{"pending", "uploaded", "failed"} {
		changeDB(t, `INSERT INTO batches (provider, input_file, request_count, status, remote_batch_id)
			VALUES ('openai', 'in', 1, '`+status+`', 'old-`+status+`'), ('openai', 'in', 1, '`+status+`', NULL)`)
	}
	changeDB(t, `INSERT INTO batches (provider, input_file, request_count, status, remote_batch_id)
		VALUES ('openai', 'in', 1, 'submitted', NULL), ('openai', 'in', 1, 'submitted', '')`)

	out, err := runCommand(t, NewRecoverCmd())
	if err != nil || !strings.Contains(out, `"recovered": 1`) || !strings.Contains(out, `"batch_id": "b1"`) {
		t.Errorf("only b1 can be polled, got %s, %v", out, err)
	}
}

func TestRecover_FailedPollExitsNonZero(t *testing.T) {
	submitted(t, "")
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("OPENAI_BASE_URL", srv.URL)
	stdout, err := runCommand(t, NewRecoverCmd())
	if err == nil || !strings.Contains(err.Error(), "1 of 1 batches") || !strings.Contains(stdout, "HTTP 404") {
		t.Errorf("want the poll error and a non-zero exit, got %s, %v", stdout, err)
	}
}

func TestResults_RefusesStdoutAsItsFile(t *testing.T) {
	submitted(t, endedOpenAI)
	t.Chdir(t.TempDir())
	if _, err := runCommand(t, NewResultsCmd(), "-p", "openai", "-b", "b1", "-o", "-"); err == nil || !strings.Contains(err.Error(), "needs a file") {
		t.Errorf("-o - should be refused, got %v", err)
	}
	if left, _ := filepath.Glob("*"); len(left) != 0 {
		t.Errorf("no file should be written, got %v", left)
	}
}

func TestStatusAndList_AFailedWriteIsAnError(t *testing.T) {
	submitted(t, `{"id":"b1","status":"in_progress"}`)
	useBrokenStdout(t)
	if err := execute(NewStatusCmd(), "-p", "openai", "-b", "b1"); err == nil {
		t.Error("status: expected an error")
	}
	if err := execute(NewListCmd(), "--json"); err == nil {
		t.Error("list --json: expected an error")
	}
}

func TestRun_TimeoutHelpNamesBothModes(t *testing.T) {
	usage := NewRunCmd().Flags().Lookup("timeout").Usage
	if !strings.Contains(usage, "direct mode") || !strings.Contains(usage, "batch mode") {
		t.Errorf("the help of --timeout should name both modes, got %q", usage)
	}
}

func TestCall_SameLineAndExitRuleWithAndWithoutAFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "bad") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, goodAnswer)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	lineup := writeFile(t, "default: l\nlineups: {l: {extraction: big, judgement: big}}\nprofiles: {big: {model: m, call: openai-compatible, connection: my-server}}")
	input := writeFile(t, `{"id":"a","prompt":"p","input":"good"}`+"\n"+`{"id":"b","prompt":"p","input":"bad"}`)
	output := filepath.Join(t.TempDir(), "out")

	stdout, err := runCommand(t, NewCallCmd(), "--lineup", lineup, "--tier", "judgement", "-i", input, "-c", "1")
	want := `{"id":"a","model":"m","text":"fine"}` + "\n" + `{"id":"b","model":"m","error":"HTTP 400: "}` + "\n"
	if stdout != want || err == nil || !strings.Contains(err.Error(), "1 of 2 requests") {
		t.Errorf("got %q, %v", stdout, err)
	}

	summary, err := runCommand(t, NewCallCmd(), "--lineup", lineup, "--profile", "big", "-i", input, "-c", "1", "-o", output)
	if data, _ := os.ReadFile(output); string(data) != want || err == nil || !strings.Contains(summary, `"provider": "big"`) {
		t.Errorf("got %q, summary %q, %v", data, summary, err)
	}
}

func TestCall_NeedsATierOrAProfile(t *testing.T) {
	useConfig(t, "")
	for _, args := range [][]string{{}, {"--tier", "a", "--profile", "b"}} {
		if _, err := runCommand(t, NewCallCmd(), append(args, "--lineup", "x")...); err == nil || !strings.Contains(err.Error(), "[tier profile") {
			t.Errorf("%v: want an error naming both flags, got %v", args, err)
		}
	}
}

func TestCall_RunsAStepOnItsTier(t *testing.T) {
	answer := `{"lines":[{"order_line":"o1","state":"short","remark":"2 shelves","first_words":"Only 10","last_words":"knew nothing"},{"order_line":"o2","state":"complete","remark":"","first_words":"Lamps all","last_words":"there"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content, _ := json.Marshal(answer)
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":`+string(content)+`}}]}`)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	lineup := writeFile(t, "default: l\nlineups: {l: {extraction: small, judgement: big}, spare: {extraction: big, judgement: big, delivery-note: spare}}\nprofiles:\n"+
		"  spare: {model: m-spare, call: openai-compatible, connection: my-server}\n"+
		"  small: {model: m-small, call: openai-compatible, connection: my-server}\n"+
		"  big: {model: m-big, call: openai-compatible, connection: my-server}")
	args := []string{"--step", "../../examples/delivery-note", "--form", "new", "--lineup", lineup, "-i", "../../examples/delivery-note/input.jsonl"}

	stdout, err := runCommand(t, NewCallCmd(), args...)
	if err != nil || !strings.HasPrefix(stdout, `{"id":"n1","model":"m-small","draw":1,"sealed":true,"text":`) || !strings.Contains(stdout, `"recorded_faults":[]`) {
		t.Errorf("got %q, %v", stdout, err)
	}
	if stdout, err = runCommand(t, NewCallCmd(), append(args, "--profile", "big")...); err != nil || !strings.Contains(stdout, `"m-big"`) {
		t.Errorf("got %q, %v", stdout, err)
	}

	unsealed := filepath.Join(t.TempDir(), "delivery-note")
	if err = os.CopyFS(unsealed, os.DirFS("../../examples/delivery-note")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(unsealed, "sealed.yaml")); err != nil {
		t.Fatal(err)
	}
	if stdout, err = runCommand(t, NewCallCmd(), append(args, "--step", unsealed)...); err != nil || !strings.Contains(stdout, `"sealed":false`) {
		t.Errorf("an unsealed step: got %q, %v", stdout, err)
	}

	for _, refused := range [][]string{{"--tier", "extraction"}, {"--form", "old"}, {"--profile", "big", "--use", "l"}, {"--use", "other"}} {
		if stdout, err = runCommand(t, NewCallCmd(), append(args, refused...)...); err == nil || stdout != "" {
			t.Errorf("%v should be refused, got %q", refused, stdout)
		}
	}
	if _, err = runCommand(t, NewCallCmd(), "--step", "", "--form", "new", "--profile", "big", "--lineup", lineup); err == nil || !strings.Contains(err.Error(), "--step") {
		t.Errorf("an empty --step should be refused, got %v", err)
	}
	if _, err = runCommand(t, NewCallCmd(), "--form", "new", "--profile", "big", "--lineup", lineup); err == nil || !strings.Contains(err.Error(), "--form goes with --step") {
		t.Errorf("a form without a step should be refused, got %v", err)
	}
	if _, err = runCommand(t, NewCallCmd(), "--step", "../../examples/delivery-note"); err == nil || !strings.Contains(err.Error(), "--lineup is needed") {
		t.Errorf("no line-up and no project: got %v", err)
	}

	bare := append([]string{"--use", "spare"}, args[:2]...)
	if stdout, err = runCommand(t, NewCallCmd(), append(bare, args[4:]...)...); err != nil || !strings.Contains(stdout, `"m-spare"`) {
		t.Errorf("a step's only form on a named line-up: got %q, %v", stdout, err)
	}
	settings, err := os.ReadFile(filepath.Join(unsealed, "step.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(unsealed, "step.yaml"), []byte(strings.Replace(string(settings), "forms:\n", "forms:\n  again: {prompt: [prompt.md], input: input.new.json}\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = runCommand(t, NewCallCmd(), append(bare, append(args[4:], "--step", unsealed)...)...); err == nil || !strings.Contains(err.Error(), "it has: again, new") {
		t.Errorf("two forms and none named: got %v", err)
	}
}

func TestCall_StoreDrawAndData(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"lines\":[{\"order_line\":\"o1\",\"state\":\"complete\",\"remark\":\"\",\"first_words\":\"\",\"last_words\":\"\"}]}"}}]}`)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")

	stepDir := filepath.Join(t.TempDir(), "delivery-note")
	if err := os.CopyFS(stepDir, os.DirFS("../../examples/delivery-note")); err != nil {
		t.Fatal(err)
	}
	settings, err := os.ReadFile(filepath.Join(stepDir, "step.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(stepDir, "step.yaml"), append([]byte("reads_raw_articles: true\n"), settings...), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles := "default: l\nlineups: {l: {extraction: barred, judgement: free}}\nmakers: {a: {country: xx}, b: {country: yy}}\nprofiles:\n" +
		"  barred: {maker: a, runs: maker, model: m, call: openai-compatible, connection: my-server}\n" +
		"  free: {maker: b, runs: maker, model: m, call: openai-compatible, connection: my-server}\n"
	noRule := writeFile(t, profiles)
	lineup := writeFile(t, profiles+"raw_articles: {refuse: [{maker_country: xx, runs: [maker]}]}")
	input := writeFile(t, `{"id":"a","input":{"order":[{"id":"o1","goods":"lamps"}],"note":""}}`)
	workTree := t.TempDir()
	if err = os.Mkdir(filepath.Join(workTree, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	inTree, outside := filepath.Join(workTree, "answers"), filepath.Join(t.TempDir(), "answers")
	run := func(lineup string, more ...string) (string, error) {
		return runCommand(t, NewCallCmd(), append([]string{"--step", stepDir, "--form", "new", "--lineup", lineup, "-i", input}, more...)...)
	}

	for want, args := range map[string][]string{
		"maker_country: xx":     {lineup},
		"maker_country: xx, ru": {lineup, "--data", "real"},
		"no rule":               {noRule, "--profile", "free"},
		"git work tree":         {lineup, "--profile", "free", "--store", inTree},
		"names no folder":       {lineup, "--profile", "free", "--store", ""},
		"--data must be":        {lineup, "--profile", "free", "--data", "fake"},
		"--draw 0":              {lineup, "--profile", "free", "--draw", "0"},
	} {
		if stdout, err := run(args[0], args[1:]...); err == nil || !strings.Contains(err.Error(), want) || stdout != "" || calls != 0 {
			t.Errorf("%v: want a refusal with %q and no call, got %q, %v after %d calls", args, want, stdout, err, calls)
		}
	}
	for _, flag := range [][]string{{"--store", outside}, {"--draw", "2"}, {"--data", "real"}} {
		if _, err := runCommand(t, NewCallCmd(), append(flag, "--lineup", lineup, "--profile", "free", "-i", input)...); err == nil || !strings.Contains(err.Error(), "goes with --step") {
			t.Errorf("%v without --step should be refused, got %v", flag, err)
		}
	}

	for i, args := range [][]string{
		{lineup, "--profile", "free"},
		{lineup, "--data", "invented"},
		{noRule, "--data", "invented"},
		{lineup, "--data", "invented", "--store", inTree},
		{lineup, "--profile", "free", "--store", outside, "--draw", "2"},
	} {
		if stdout, err := run(args[0], args[1:]...); err != nil || calls != i+1 || strings.Contains(stdout, "from_store") {
			t.Errorf("%v: got %q, %v after %d calls", args, stdout, err, calls)
		}
	}
	if stdout, err := run(lineup, "--profile", "free", "--store", outside, "--draw", "2"); err != nil || calls != 5 ||
		!strings.Contains(stdout, `"draw":2`) || !strings.Contains(stdout, `"from_store":true`) {
		t.Errorf("a stored answer: got %q, %v after %d calls", stdout, err, calls)
	}
}

func TestSeal(t *testing.T) {
	stepDir := filepath.Join(t.TempDir(), "delivery-note")
	if err := os.CopyFS(stepDir, os.DirFS("../../examples/delivery-note")); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewSealCmd(), stepDir); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(filepath.Join(stepDir, "new.md"), []byte("Another text."), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, NewSealCmd(), stepDir); err == nil || !strings.Contains(err.Error(), "raise the version") {
		t.Errorf("a changed text under the same version should be refused, got %v", err)
	}
	if _, err := runCommand(t, NewSealCmd()); err == nil {
		t.Error("seal without a folder should be refused")
	}
}

func TestCall_AChangedWordThatARuleSendsIsRefused(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	lineup := writeFile(t, "default: l\nlineups: {l: {extraction: free, judgement: free}}\nprofiles: {free: {model: m, call: openai-compatible, connection: my-server}}")
	stepDir := filepath.Join(t.TempDir(), "delivery-note")
	if err := os.CopyFS(stepDir, os.DirFS("../../examples/delivery-note")); err != nil {
		t.Fatal(err)
	}
	settings, err := os.ReadFile(filepath.Join(stepDir, "step.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(stepDir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("step.yaml", strings.Replace(string(settings), "\nversion: 1 ", "\nsealed_with: [words.md]\nversion: 2 ", 1))
	put("words.md", "The shelves are short.")
	if _, err := runCommand(t, NewSealCmd(), stepDir); err != nil {
		t.Fatal(err)
	}
	args := []string{"--step", stepDir, "--form", "new", "--lineup", lineup, "--profile", "free", "-i", "../../examples/delivery-note/input.jsonl"}
	if _, _ = runCommand(t, NewCallCmd(), args...); calls == 0 {
		t.Fatal("as sealed, the step should make its calls")
	}
	calls = 0
	put("words.md", "The shelves are too short.")
	if _, err := runCommand(t, NewCallCmd(), args...); err == nil || calls != 0 || !strings.Contains(err.Error(), "is not the one sealed as version 2: raise the version") {
		t.Errorf("got %v after %d calls", err, calls)
	}
}

func TestCall_OutputOfRealDataStaysOutOfAWorkTree(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	useConfig(t, "providers: {my-server: {base_url: '"+srv.URL+"'}}")
	lineup := writeFile(t, "default: l\nlineups: {l: {extraction: small, judgement: small}}\nprofiles: {small: {model: m, call: openai-compatible, connection: my-server}}")
	workTree := t.TempDir()
	if err := os.Mkdir(filepath.Join(workTree, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"--step", "../../examples/delivery-note", "--form", "new", "--lineup", lineup, "-i", "../../examples/delivery-note/input.jsonl", "-o"}
	inTree := filepath.Join(workTree, "out.jsonl")

	if _, err := runCommand(t, NewCallCmd(), append(args, inTree)...); err == nil || !strings.Contains(err.Error(), "git work tree") || calls != 0 {
		t.Errorf("want a refusal without a call, got %v after %d calls", err, calls)
	}
	if left, err := filepath.Glob(inTree + "*"); err != nil || left != nil {
		t.Errorf("a refused run left %v, %v", left, err)
	}
	for i, allowed := range [][]string{{inTree, "--data", "invented"}, {"-"}, {filepath.Join(t.TempDir(), "out.jsonl")}} {
		if _, err := runCommand(t, NewCallCmd(), append(args, allowed...)...); err == nil || !strings.Contains(err.Error(), "did not succeed") || calls != i+1 {
			t.Errorf("%v: should reach the service, got %v after %d calls", allowed, err, calls)
		}
	}
}
