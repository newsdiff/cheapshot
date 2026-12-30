package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/step"
)

// caller is one way of reaching a model: a service or a command on this machine.
type caller interface {
	call(ctx context.Context, req jsonl.Call) (answer, error)
}

type answer struct {
	Text          string      `json:"text,omitempty"`
	ReportedModel string      `json:"reported_model,omitempty"`
	Usage         *step.Usage `json:"usage,omitempty"`
	CostUSD       *float64    `json:"cost_usd,omitempty"`
	Version       string      `json:"command_version,omitempty"`
	FromStore     bool        `json:"from_store,omitempty"`

	// fault says that the model stopped before a whole answer. Only a step looks at it.
	fault string

	// unserved says why a command serves no call now, where its output says so.
	unserved string

	// Known for an answer that went through a store.
	arrivedAt   time.Time
	latencyMs   int64
	maker, call string
}

type callLine struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Draw   int    `json:"draw,omitempty"`
	Sealed *bool  `json:"sealed,omitempty"`
	answer
	RecordedFaults []step.RecordedFault `json:"recorded_faults,omitzero"` // written when empty: kept, and clean
	Tries          []try                `json:"tries,omitempty"`
	Error          string               `json:"error,omitempty"`

	// err is the failed call the line ended on; nil when it ended on an answer, accepted or not.
	err error
}

func (l *callLine) failure() error {
	if l.err == nil && l.Error != "" {
		return errors.New(l.Error)
	}
	return l.err
}

// RunCalls sends every line of the input to one target. Input, output and exit rule are the same for every target.
func RunCalls(ctx context.Context, target *config.Target, inputPath, outputPath string) (*RunResult, error) {
	return runLines(ctx, target, nil, inputPath, outputPath, jsonl.ReadCalls, func(c caller, req jsonl.Call) callLine {
		a, err := c.call(ctx, req)
		line := callLine{ID: req.ID, answer: a, err: err}
		if err != nil {
			line.Error = err.Error()
		}
		return line
	})
}

// runLines holds the model to the shape, when there is one.
func runLines[T any](ctx context.Context, target *config.Target, shape json.RawMessage, inputPath, outputPath string,
	read func(io.Reader) ([]T, error), answerOne func(caller, T) callLine,
) (*RunResult, error) {
	c, err := newCaller(target, shape, fenceFault(), new(versions))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(inputPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := read(f)
	if err != nil {
		return nil, err
	}

	fmt.Fprintf(os.Stderr, "Processing %d requests (profile=%s, model=%s, concurrency=%d, timeout=%s)...\n",
		len(items), target.Name, target.Model, target.Concurrency, target.Timeout)

	return sendAll(ctx, len(items), target.Concurrency, outputPath, func(i int) ([]byte, error) {
		line := answerOne(c, items[i])
		line.Model = target.Model
		out, _ := json.Marshal(line)
		return out, line.failure()
	})
}

// newCaller refuses agy where a fence is not to be had; noFence says why.
func newCaller(t *config.Target, shape json.RawMessage, noFence error, versions *versions) (caller, error) {
	switch t.Call {
	case config.CallClaude:
		return &commandCaller{target: t, shape: string(shape), versions: versions, build: claudeCommand, parse: parseClaude, unserved: claudeUnserved}, nil
	case config.CallAgy:
		if noFence != nil {
			return nil, fmt.Errorf("%s is refused here: agy can read and write files whatever it is told, and cheapshot cannot fence it off from yours: %w", t.Call, noFence)
		}
		return &commandCaller{target: t, shape: string(shape), versions: versions, build: agyCommand, parse: parseAgy, unserved: agyUnserved}, nil
	default:
		return &serviceCaller{target: t, shape: shape, http: NewDirectRunner(t.APIKey, t.BaseURL, t.Format, t.Concurrency, t.Timeout)}, nil
	}
}

// readAnswer holds the rule for all formats: an answer without text is none.
func readAnswer(raw []byte, parse func([]byte) (answer, error)) (answer, error) {
	a, err := parse(raw)
	if err == nil && strings.TrimSpace(a.Text) == "" {
		err = quoting("no answer text in", raw)
	}
	return a, err
}

type serviceCaller struct {
	target *config.Target
	shape  json.RawMessage
	http   *DirectRunner
}

func (s *serviceCaller) call(ctx context.Context, req jsonl.Call) (answer, error) {
	if ctx.Err() != nil {
		return answer{}, context.Cause(ctx)
	}
	body := make(map[string]any)
	if s.target.MaxTokens != nil {
		body["max_tokens"] = s.target.MaxTokens
	}
	maps.Copy(body, s.target.Settings)
	body["model"] = s.target.Model
	messages := []map[string]string{{"role": "user", "content": req.Input}}
	parse := parseOpenAI
	if s.target.Format == "anthropic" {
		body["system"] = req.Prompt
		parse = parseAnthropic
	} else {
		messages = append([]map[string]string{{"role": "system", "content": req.Prompt}}, messages...)
	}
	body["messages"] = messages
	if s.shape != nil {
		s.holdToShape(body)
	}

	data, err := json.Marshal(body)
	if err != nil {
		return answer{}, err
	}
	_, raw, err := s.http.post(ctx, data)
	if dial := (*net.OpError)(nil); errors.Is(err, context.DeadlineExceeded) && (!errors.As(err, &dial) || dial.Op != "dial") {
		err = lateError{error: err}
	}
	if err != nil {
		if why := serviceUnserved(err); why != "" {
			err = unserved(why, err)
		}
		return answer{}, err
	}
	return readAnswer(raw, parse)
}

// serviceUnserved leaves any other 429 alone: it is a limit on the pace, and gone in a moment.
func serviceUnserved(err error) string {
	var refused *provider.HTTPError
	switch {
	case !errors.As(err, &refused):
		return ""
	case refused.StatusCode == http.StatusUnauthorized:
		return notSignedIn
	case refused.StatusCode == http.StatusPaymentRequired,
		refused.StatusCode == http.StatusTooManyRequests && bytes.Contains(refused.Body, []byte(`"insufficient_quota"`)):
		return allowanceUsedUp
	}
	return ""
}

func (s *serviceCaller) holdToShape(body map[string]any) {
	if s.target.Format != "anthropic" {
		body["response_format"] = map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "answer", "strict": true, "schema": s.shape},
		}
		return
	}
	// output_config also holds settings the profile may have. They are copied: every request shares them.
	outputConfig := make(map[string]any)
	if given, ok := body["output_config"].(map[string]any); ok {
		maps.Copy(outputConfig, given)
	}
	outputConfig["format"] = map[string]any{"type": "json_schema", "schema": s.shape}
	body["output_config"] = outputConfig
}

// stopFault takes an answer as whole only when the model stopped at its own end.
func stopFault(reason, whole string, cut ...string) string {
	switch {
	case reason == whole:
		return ""
	case slices.Contains(cut, reason):
		return step.FaultCut
	default:
		return step.FaultNoAnswer
	}
}

func parseOpenAI(raw []byte) (answer, error) {
	var r struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails *struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return answer{}, err
	}
	a := answer{ReportedModel: r.Model}
	if len(r.Choices) > 0 {
		choice := r.Choices[0]
		a.Text = choice.Message.Content
		a.fault = stopFault(choice.FinishReason, "stop", "length")
		if a.fault == "" && (choice.Message.Refusal != "" || strings.TrimSpace(a.Text) == "") {
			a.fault = step.FaultNoAnswer
		}
	}
	if r.Usage != nil {
		var cached, thinking int
		if r.Usage.PromptTokensDetails != nil {
			cached = r.Usage.PromptTokensDetails.CachedTokens
		}
		if r.Usage.CompletionTokensDetails != nil {
			thinking = r.Usage.CompletionTokensDetails.ReasoningTokens
		}
		a.Usage = &step.Usage{
			InputTokens:     r.Usage.PromptTokens,
			CacheReadTokens: cached,
			OutputTokens:    r.Usage.CompletionTokens,
			ThinkingTokens:  thinking,
		}
	}
	return a, nil
}

// anthropicUsage is also what the claude command reports.
type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

func (u *anthropicUsage) total() *step.Usage {
	if u == nil {
		return nil
	}
	return &step.Usage{
		InputTokens:      u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens,
		CacheReadTokens:  u.CacheReadInputTokens,
		CacheWriteTokens: u.CacheCreationInputTokens,
		OutputTokens:     u.OutputTokens,
	}
}

func parseAnthropic(raw []byte) (answer, error) {
	var r struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string          `json:"stop_reason"`
		Usage      *anthropicUsage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return answer{}, err
	}
	a := answer{ReportedModel: r.Model, Usage: r.Usage.total()}
	for _, block := range r.Content {
		if block.Type == "text" {
			a.Text += block.Text
		}
	}
	if r.StopReason == "" && len(r.Content) == 0 {
		return a, nil // no answer of the model: an error body
	}
	a.fault = stopFault(r.StopReason, "end_turn", "max_tokens", "model_context_window_exceeded", "stop_sequence")
	if a.fault == "" && strings.TrimSpace(a.Text) == "" {
		a.fault = step.FaultNoAnswer
	}
	return a, nil
}

func parseClaude(raw []byte) (answer, error) {
	var a answer
	class := "" // of the failed request that the last message stands for
	scanner := jsonl.NewScannerFromBytes(raw)
	for scanner.Scan() {
		var event struct {
			Type    string          `json:"type"`
			Subtype string          `json:"subtype"`
			Model   string          `json:"model"`
			IsError bool            `json:"is_error"`
			Result  string          `json:"result"`
			Stop    string          `json:"stop_reason"`
			Usage   *anthropicUsage `json:"usage"`
			Cost    *float64        `json:"total_cost_usd"`
			Shaped  json.RawMessage `json:"structured_output"`
			Error   any             `json:"error"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		switch event.Type {
		case "system":
			if event.Model != "" {
				a.ReportedModel = event.Model
			}
		case "assistant":
			class, _ = event.Error.(string)
		case "result":
			a.Usage, a.CostUSD = event.Usage.total(), event.Cost
			isError := event.IsError || event.Subtype != "success"
			if isError || class != "" { // in any other result the words are the model's
				a.unserved = claudeUnserved(class, event.Result)
				isError = isError || a.unserved != ""
			}
			a.fault = claudeFault(event.Subtype, event.Stop, isError, isGiven(event.Shaped))
			if isError {
				return a, fmt.Errorf("the command reports an error (%s): %s", event.Subtype, event.Result)
			}
			a.Text = event.Result
			if isGiven(event.Shaped) {
				a.Text = string(event.Shaped)
			}
			return a, nil
		}
	}
	return a, errors.Join(quoting("no result in the output", raw), scanner.Err())
}

// isGiven is needed because encoding/json keeps a null in a RawMessage as the text null.
func isGiven(shaped json.RawMessage) bool { return shaped != nil && string(shaped) != "null" }

// claudeFault leaves an error that is no answer of the model, such as a missing sign-in, to the caller.
func claudeFault(subtype, stop string, isError, isShaped bool) string {
	isWhole := !isError && subtype == "success"
	switch {
	case stop == "max_tokens" || stop == "model_context_window_exceeded":
		return step.FaultCut
	case stop == "refusal", subtype == "error_max_structured_output_retries", isWhole && !isShaped:
		return step.FaultNoAnswer
	default:
		return ""
	}
}

// claudeUnserved goes by the class claude gives a failed request, and by its words where it failed before one.
func claudeUnserved(class, words string) string {
	isThrottle := strings.Contains(words, "temporarily limiting requests") || strings.Contains(words, "Request rejected (429)")
	switch {
	case slices.Contains([]string{"authentication_failed", "oauth_org_not_allowed", "account_on_hold", "cloud_credential_error"}, class),
		strings.Contains(words, "run /login"):
		return notSignedIn
	case class == "billing_error", class == "rate_limit" && !isThrottle, strings.Contains(words, "You've hit your "):
		return allowanceUsedUp
	}
	return ""
}

// agyUnserved goes by the words alone: agy gives a used-up allowance the status and the code of a passing lack of
// capacity, and calls both retryable.
func agyUnserved(_, words string) string {
	says := func(phrases ...string) bool {
		return slices.ContainsFunc(phrases, func(one string) bool { return strings.Contains(strings.ToLower(words), one) })
	}
	switch {
	case says("authentication required", "not logged into antigravity", "unauthenticated (code"):
		return notSignedIn
	case says("quota reached", "exhausted your quota", "balance is insufficient"):
		return allowanceUsedUp
	}
	return ""
}

func parseAgy(raw []byte) (answer, error) {
	var r struct {
		Status   string          `json:"status"`
		Response string          `json:"response"`
		Shaped   json.RawMessage `json:"structured_output"`
		Error    any             `json:"error"`
		Usage    *struct {
			InputTokens     int `json:"input_tokens"`
			CacheReadTokens int `json:"cache_read_tokens"`
			OutputTokens    int `json:"output_tokens"`
			ThinkingTokens  int `json:"thinking_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return answer{}, quoting("no result in the output", raw)
	}
	var a answer
	if r.Usage != nil {
		// agy counts thinking inside output_tokens, and cached input neither in input_tokens nor in its total.
		a.Usage = &step.Usage{
			InputTokens:     r.Usage.InputTokens + r.Usage.CacheReadTokens,
			CacheReadTokens: r.Usage.CacheReadTokens,
			OutputTokens:    r.Usage.OutputTokens,
			ThinkingTokens:  r.Usage.ThinkingTokens,
		}
	}
	a.unserved = agyUnserved("", fmt.Sprint(r.Error))
	if r.Status != "SUCCESS" || a.unserved != "" && !isGiven(r.Shaped) {
		return a, fmt.Errorf("the command reports status %q: %v", r.Status, r.Error)
	}
	a.Text = r.Response
	if isGiven(r.Shaped) {
		a.Text = string(r.Shaped)
	} else {
		a.fault = step.FaultNoAnswer
	}
	return a, nil
}
