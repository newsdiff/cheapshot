package runner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/output"
	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/step"
)

type DirectRunner struct {
	apiKey      string
	baseURL     string
	format      string
	concurrency int
	client      *http.Client
	retry       provider.RetryConfig
	loggedURL   sync.Once
}

func NewDirectRunner(apiKey, baseURL, format string, concurrency int, timeout time.Duration) *DirectRunner {
	if timeout == 0 {
		timeout = 5 * time.Minute
	}
	return &DirectRunner{
		apiKey:      apiKey,
		baseURL:     strings.TrimRight(baseURL, "/"),
		format:      format,
		concurrency: concurrency,
		client:      &http.Client{Timeout: timeout},
		retry:       provider.DefaultRetryConfig(),
	}
}

func (r *DirectRunner) Run(ctx context.Context, inputPath, outputPath string, _ RunOpts) (*RunResult, error) {
	items, err := r.readInput(inputPath)
	if err != nil {
		return nil, err
	}

	fmt.Fprintf(os.Stderr, "Processing %d requests (concurrency=%d, format=%s, timeout=%s)...\n",
		len(items), r.concurrency, r.format, r.client.Timeout)

	return sendAll(ctx, len(items), r.concurrency, outputPath, func(i int) ([]byte, error) {
		return r.executeOne(ctx, items[i])
	})
}

// sendAll calls send once for each of count requests and writes each line it returns the moment it arrives.
func sendAll(ctx context.Context, count, concurrency int, outputPath string, send func(i int) (line []byte, err error)) (*RunResult, error) {
	out, err := openOutput(outputPath)
	if err != nil {
		return nil, err
	}

	// Apart from ctx: a write error, a failed rule or a store that takes nothing starts no new request, but those in
	// flight are paid for and finish.
	sending, stop := context.WithCancel(ctx)
	defer stop()
	var writeMu sync.Mutex
	var writeErr error
	var unwritten []byte
	var isUnserved atomic.Bool
	write := func(line []byte) {
		writeMu.Lock()
		defer writeMu.Unlock()
		line = append(line, '\n')
		if writeErr == nil {
			if _, writeErr = out.Write(line); writeErr == nil {
				return
			}
			stop()
		}
		unwritten = append(unwritten, line...)
	}

	s, f := forEach(sending, stop, "Processing", count, concurrency, func(i int) error {
		data, err := send(i)
		write(data)
		if errors.Is(err, ErrUnserved) {
			isUnserved.Store(true)
		}
		return err
	})

	if writeErr != nil {
		_, _ = finishOutput(out, outputPath, false, false)
		return nil, fmt.Errorf("writing output: %w; %s", writeErr, saveUnwritten(unwritten))
	}

	dest, err := finishOutput(out, outputPath, s+f == count, s > 0)
	if err != nil {
		return nil, err
	}
	unsent := ""
	if n := count - s - f; n > 0 {
		unsent = fmt.Sprintf(", %d not sent", n)
	}
	fmt.Fprintf(os.Stderr, "Done. %d succeeded, %d failed%s. Results: %s\n", s, f, unsent, cmp.Or(dest, "none"))

	return &RunResult{Succeeded: s, Failed: f, Total: count, OutputPath: dest, isUnserved: isUnserved.Load()}, nil
}

// forEach runs do for each of count indexes and starts no new one once ctx has ended, which a failed rule or a store
// that takes nothing brings about by stop. After a call that was not served it starts no new one either, and leaves ctx to
// the other profiles. Its progress lines begin with name.
func forEach(ctx context.Context, stop func(), name string, count, concurrency int, do func(i int) error) (s, f int) {
	var succeeded, failed atomic.Int64
	var isUnserved atomic.Bool
	var lastComplete atomic.Int64
	lastComplete.Store(time.Now().UnixMilli())

	work := make(chan int, count)
	for i := range count {
		work <- i
	}
	close(work)

	ticker := time.NewTicker(2 * time.Second)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				s, f := succeeded.Load(), failed.Load()
				total := s + f
				elapsed := time.Since(time.UnixMilli(lastComplete.Load())).Truncate(time.Second)
				if total < int64(count) {
					fmt.Fprintf(os.Stderr, "\r%s... %d/%d completed (%d failed) [%s since last]", name, total, count, f, elapsed)
				}
			case <-done:
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for range min(concurrency, count) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range work {
				if ctx.Err() != nil || isUnserved.Load() {
					return
				}
				if err := do(idx); err != nil {
					if errors.Is(err, ErrUnserved) {
						isUnserved.Store(true)
					}
					if errors.Is(err, step.ErrRule) || errors.Is(err, errUnstored) {
						stop()
					}
					failed.Add(1)
				} else {
					succeeded.Add(1)
				}
				lastComplete.Store(time.Now().UnixMilli())
				total := succeeded.Load() + failed.Load()
				fmt.Fprintf(os.Stderr, "\r%s... %d/%d completed (%d failed)                    ", name, total, count, failed.Load())
			}
		}()
	}

	wg.Wait()
	ticker.Stop()
	close(done)
	fmt.Fprintln(os.Stderr)
	return int(succeeded.Load()), int(failed.Load())
}

// saveUnwritten says where the lines went that the output did not take.
func saveUnwritten(lines []byte) string {
	f, err := os.CreateTemp("", "cheapshot-unwritten-*.jsonl")
	if err == nil {
		_, err = f.Write(lines)
		if err = errors.Join(err, f.Close()); err == nil {
			return "the lines it did not take are in " + f.Name()
		}
		_ = os.Remove(f.Name())
	}
	return fmt.Sprintf("the lines it did not take could not be saved either (%v), they are:\n%s", err, lines)
}

func openOutput(outputPath string) (*os.File, error) {
	if outputPath == "" || outputPath == "-" {
		return os.Stdout, nil
	}
	return output.Create(outputPath)
}

func finishOutput(out *os.File, outputPath string, complete, hasAnswer bool) (string, error) {
	if out == os.Stdout {
		return "stdout", nil
	}
	return output.Finish(out, outputPath, complete, hasAnswer)
}

func (r *DirectRunner) readInput(path string) ([]jsonl.Request, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return jsonl.ReadRequests(f, r.format)
}

func (r *DirectRunner) executeOne(ctx context.Context, item jsonl.Request) ([]byte, error) {
	start := time.Now()
	statusCode, body, err := r.post(ctx, item.Body)
	if err != nil {
		return r.wrapError(item.CustomID, err.Error()), err
	}
	return r.wrapSuccess(item.CustomID, statusCode, body, time.Since(start).Milliseconds()), nil
}

// post returns the body of an answer that is JSON; anything else is an error.
func (r *DirectRunner) post(ctx context.Context, body []byte) (statusCode int, respBody []byte, err error) {
	endpoint := r.chatEndpoint()
	r.loggedURL.Do(func() { fmt.Fprintf(os.Stderr, "→ POST %s\n", endpoint) })

	resp, err := provider.DoWithRetry(ctx, r.retry, func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(inFlight(ctx), http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		r.setHeaders(req)
		return r.client.Do(req)
	})
	var httpErr *provider.HTTPError
	if errors.As(err, &httpErr) {
		short := &provider.HTTPError{StatusCode: httpErr.StatusCode, Body: []byte(truncate(httpErr.Body))}
		return 0, nil, &step.QuotingError{Err: short, Plain: fmt.Sprintf("HTTP %d", short.StatusCode)}
	}
	if err != nil {
		return 0, nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err = io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("reading response: %w", err)
	}
	if !json.Valid(respBody) {
		return 0, nil, quoting(fmt.Sprintf("HTTP %d: answer is not JSON", resp.StatusCode), respBody)
	}
	return resp.StatusCode, respBody, nil
}

func (r *DirectRunner) chatEndpoint() string {
	if r.format == "anthropic" {
		return r.baseURL + "/v1/messages"
	}
	return r.baseURL + "/v1/chat/completions"
}

func (r *DirectRunner) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	if r.apiKey == "" {
		return
	}
	if r.format == "anthropic" {
		req.Header.Set("x-api-key", r.apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}
}

func (r *DirectRunner) wrapSuccess(customID string, statusCode int, body json.RawMessage, latencyMs int64) []byte {
	var out []byte
	if r.format == "anthropic" {
		out, _ = json.Marshal(map[string]any{
			"custom_id":  customID,
			"latency_ms": latencyMs,
			"result": map[string]any{
				"type":    "succeeded",
				"message": body,
			},
		})
	} else {
		out, _ = json.Marshal(map[string]any{
			"id":         customID,
			"custom_id":  customID,
			"latency_ms": latencyMs,
			"response": map[string]any{
				"status_code": statusCode,
				"body":        body,
			},
		})
	}
	return out
}

func (r *DirectRunner) wrapError(customID, msg string) []byte {
	var out []byte
	if r.format == "anthropic" {
		out, _ = json.Marshal(map[string]any{
			"custom_id": customID,
			"result": map[string]any{
				"type":  "errored",
				"error": map[string]string{"type": "api_error", "message": msg},
			},
		})
	} else {
		out, _ = json.Marshal(map[string]any{
			"id":        customID,
			"custom_id": customID,
			"response": map[string]any{
				"status_code": 500,
				"body":        nil,
			},
			"error": map[string]string{"code": "request_failed", "message": msg},
		})
	}
	return out
}

// unanswered quotes nothing: it can be shown whatever the data is.
func unanswered(why string) error {
	return &step.QuotingError{Err: errors.New(why), Plain: why}
}

// lateError is a call that was begun and had no answer in its time.
type lateError struct {
	error
	trace *trace // of a command that had written something
}

func (e lateError) Unwrap() error { return e.error }

// ErrUnserved is in the error of a call that failed for a reason every further call to the same profile would share, until
// a person signs in or the allowance is there again.
var ErrUnserved = errors.New("no call is served now")

const (
	notSignedIn     = "the sign-in is missing or not accepted"
	allowanceUsedUp = "the allowance is used up"
)

func unserved(why string, err error) error {
	return &step.QuotingError{Err: fmt.Errorf("%w, %s: %w", ErrUnserved, why, err), Plain: fmt.Sprintf("%v, %s", ErrUnserved, why)}
}

func quoting(why string, theirs []byte) error {
	return &step.QuotingError{Err: fmt.Errorf("%s: %s", why, truncate(theirs)), Plain: why}
}

func truncate(b []byte) string {
	const maxLen = 512
	if len(b) <= maxLen {
		return string(b)
	}
	return string(b[:maxLen]) + "..."
}
