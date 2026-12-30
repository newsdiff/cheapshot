package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/spf13/cobra"
)

func NewExtractCmd() *cobra.Command {
	var (
		inputFile     string
		field         string
		tag           string
		withID        bool
		jsonParse     bool
		meta          bool
		stripThinking bool
	)

	cmd := &cobra.Command{
		Use:   "extract",
		Short: "Extract text content from batch results",
		Long: `Pull the response text out of provider-native result JSONL.
Auto-detects OpenAI vs Anthropic format. One line of output per result.
A line without an answer is named on stderr; the other lines are still written
and the exit code is non-zero. An empty or null answer counts as none, and so
does one that is not JSON with --json, or that lacks the field with --field.
Input without a single line is an error.

Piping between stages:
  cheapshot run ... -o stage1.jsonl
  cheapshot extract -i stage1.jsonl | cheapshot prepare ... | cheapshot run ...

Flags compose freely:
  (default)    Plain text, one line per result.
  --with-id    JSONL with custom_id: {"id": "...", "text": "..."}
  --json       Parse JSON responses and promote fields to top-level JSONL keys.
               The raw response is kept in the "text" key alongside promoted fields.
  --meta       Add model, input_tokens, output_tokens, finish_reason.
               latency_ms is included for direct mode results only (not batch).
  --field X    Extract a single JSON field from the response text.
  --tag NAME   Add a "tag" field, to label providers in comparisons. By itself, as --meta by
               itself: JSONL with "text".
  --strip-thinking  Remove <think>...</think> blocks from reasoning models.

Set extract_meta: true in config to enable --meta without the flag.`,
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := config.LoadConfig()
			if err != nil {
				return err
			}

			var input *os.File
			if inputFile == "" || inputFile == "-" {
				input = os.Stdin
			} else {
				f, err := os.Open(inputFile)
				if err != nil {
					return err
				}
				defer f.Close() //nolint:errcheck // best-effort cleanup
				input = f
			}

			return runExtract(input, extractOpts{
				field:         field,
				tag:           tag,
				withID:        withID,
				jsonParse:     jsonParse,
				meta:          meta || cfg.ExtractMeta,
				stripThinking: stripThinking,
			})
		},
	}

	cmd.Flags().StringVarP(&inputFile, "input", "i", "-", "Input results JSONL (default: stdin)")
	cmd.Flags().StringVar(&field, "field", "", "Extract a specific JSON field from the response text")
	cmd.Flags().BoolVar(&withID, "with-id", false, "Output as JSONL with custom_id preserved: {\"id\": \"...\", \"text\": \"...\"}")
	cmd.Flags().BoolVar(&jsonParse, "json", false, "Parse JSON responses and promote fields to top-level JSONL")
	cmd.Flags().BoolVar(&meta, "meta", false, "Include model, tokens, finish_reason, and latency_ms in output")
	cmd.Flags().StringVar(&tag, "tag", "", "Add a \"tag\" field with this name, as JSONL (e.g. provider name for comparisons)")
	cmd.Flags().BoolVar(&stripThinking, "strip-thinking", false, "Remove <think>...</think> blocks from responses (Qwen, DeepSeek reasoning models)")

	return cmd
}

type extractOpts struct {
	field         string
	tag           string
	withID        bool
	jsonParse     bool
	meta          bool
	stripThinking bool
}

func runExtract(input *os.File, opts extractOpts) error {
	scanner := jsonl.NewScanner(input)
	writer := bufio.NewWriter(os.Stdout)
	defer func() { _ = writer.Flush() }()

	total, failed := 0, 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}

		total++
		customID, text, err := answerText(line, opts)
		if err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
			continue
		}

		var metaFields map[string]any
		if opts.meta {
			metaFields = extractMeta(line)
		}

		switch {
		case opts.jsonParse:
			out := parseStructured(customID, text)
			mergeMeta(out, metaFields)
			mergeTag(out, opts.tag)
			b, _ := json.Marshal(out)
			_, _ = writer.Write(b)
		case opts.withID:
			out := map[string]any{"id": customID, "text": text}
			mergeMeta(out, metaFields)
			mergeTag(out, opts.tag)
			b, _ := json.Marshal(out)
			_, _ = writer.Write(b)
		default:
			if opts.meta || opts.tag != "" {
				out := map[string]any{"text": compactLine(text)}
				mergeMeta(out, metaFields)
				mergeTag(out, opts.tag)
				b, _ := json.Marshal(out)
				_, _ = writer.Write(b)
			} else {
				_, _ = writer.WriteString(compactLine(text))
			}
		}
		_, _ = writer.WriteString("\n")
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if total == 0 {
		return fmt.Errorf("empty input")
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d lines hold no answer to extract", failed, total)
	}
	return nil
}

func answerText(line []byte, opts extractOpts) (customID, text string, err error) {
	customID, text, err = extractContent(line)
	if err != nil {
		return customID, "", err
	}
	if opts.stripThinking {
		text = stripThinkingBlocks(text)
	}
	answer := strings.TrimSpace(text)
	if answer == "" {
		return customID, "", fmt.Errorf("the answer is null or empty (custom_id=%s)", customID)
	}
	if opts.jsonParse && (answer == "null" || !json.Valid([]byte(text))) {
		return customID, "", fmt.Errorf("the answer is not JSON, or is null (custom_id=%s)", customID)
	}
	if opts.field != "" {
		if text, err = extractField(text, opts.field); err != nil {
			return customID, "", fmt.Errorf("%w (custom_id=%s)", err, customID)
		}
	}
	return customID, text, nil
}

func extractContent(line []byte) (customID, text string, err error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return "", "", fmt.Errorf("invalid JSON: %w", err)
	}

	if cid, ok := raw["custom_id"]; ok {
		_ = json.Unmarshal(cid, &customID)
	}

	if resp, ok := raw["response"]; ok {
		text, err := extractOpenAI(resp)
		if err == nil {
			return customID, text, nil
		}
	}

	if result, ok := raw["result"]; ok {
		text, err := extractAnthropic(result)
		if err == nil {
			return customID, text, nil
		}
	}

	return customID, "", fmt.Errorf("could not extract content from line (custom_id=%s)", customID)
}

func extractOpenAI(resp json.RawMessage) (string, error) {
	var r struct {
		Body struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		} `json:"body"`
	}
	if err := json.Unmarshal(resp, &r); err != nil {
		return "", err
	}
	if len(r.Body.Choices) == 0 {
		return "", fmt.Errorf("no choices")
	}
	return r.Body.Choices[0].Message.Content, nil
}

func extractAnthropic(result json.RawMessage) (string, error) {
	var r struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type  string          `json:"type"`
				Text  string          `json:"text"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return "", err
	}
	if r.Type != "succeeded" {
		return "", fmt.Errorf("result type: %s", r.Type)
	}
	for _, c := range r.Message.Content {
		if c.Type == "text" {
			return c.Text, nil
		}
		if c.Type == "tool_use" && c.Input != nil {
			return string(c.Input), nil
		}
	}
	return "", fmt.Errorf("no text content")
}

func compactLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	var buf bytes.Buffer
	if json.Compact(&buf, []byte(s)) == nil {
		return buf.String()
	}
	return strings.Join(strings.Fields(s), " ")
}

func parseStructured(customID, text string) map[string]any {
	out := map[string]any{"id": customID}

	var parsed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		out["text"] = text
		return out
	}

	for k, v := range parsed {
		if k == "id" {
			out["_"+k] = v
		} else {
			out[k] = v
		}
	}
	out["text"] = text
	return out
}

func extractMeta(line []byte) map[string]any {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return nil
	}

	meta := make(map[string]any)

	if v, ok := raw["latency_ms"]; ok {
		var ms json.Number
		if json.Unmarshal(v, &ms) == nil {
			meta["latency_ms"] = ms
		}
	}

	if resp, ok := raw["response"]; ok {
		extractOpenAIMeta(resp, meta)
	}
	if result, ok := raw["result"]; ok {
		extractAnthropicMeta(result, meta)
	}

	return meta
}

func extractOpenAIMeta(resp json.RawMessage, meta map[string]any) {
	var r struct {
		Body struct {
			Model   string `json:"model"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		} `json:"body"`
	}
	if json.Unmarshal(resp, &r) != nil {
		return
	}
	if r.Body.Model != "" {
		meta["model"] = r.Body.Model
	}
	meta["input_tokens"] = r.Body.Usage.PromptTokens
	meta["output_tokens"] = r.Body.Usage.CompletionTokens
	if len(r.Body.Choices) > 0 {
		meta["finish_reason"] = r.Body.Choices[0].FinishReason
	}
}

func extractAnthropicMeta(result json.RawMessage, meta map[string]any) {
	var r struct {
		Type    string `json:"type"`
		Message struct {
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
			Usage      struct {
				InputTokens              int `json:"input_tokens"`
				OutputTokens             int `json:"output_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(result, &r) != nil || r.Type != "succeeded" {
		return
	}
	if r.Message.Model != "" {
		meta["model"] = r.Message.Model
	}
	meta["input_tokens"] = r.Message.Usage.InputTokens
	meta["output_tokens"] = r.Message.Usage.OutputTokens
	if r.Message.Usage.CacheReadInputTokens > 0 {
		meta["cache_read_tokens"] = r.Message.Usage.CacheReadInputTokens
	}
	if r.Message.Usage.CacheCreationInputTokens > 0 {
		meta["cache_write_tokens"] = r.Message.Usage.CacheCreationInputTokens
	}
	if r.Message.StopReason != "" {
		meta["finish_reason"] = r.Message.StopReason
	}
}

func mergeMeta(out, meta map[string]any) {
	for k, v := range meta {
		out[k] = v
	}
}

func mergeTag(out map[string]any, tag string) {
	if tag != "" {
		out["tag"] = tag
	}
}

var thinkingRe = regexp.MustCompile(`(?s)<think>.*?</think>\s*`)

func stripThinkingBlocks(text string) string {
	return strings.TrimSpace(thinkingRe.ReplaceAllString(text, ""))
}

func extractField(text, field string) (string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &obj); err != nil {
		return "", fmt.Errorf("the answer is not a JSON object, so it has no field %q", field)
	}
	val, ok := obj[field]
	if !ok {
		return "", fmt.Errorf("the answer has no field %q", field)
	}
	if val[0] != '"' {
		return string(val), nil
	}
	var s string
	err := json.Unmarshal(val, &s)
	return s, err
}
