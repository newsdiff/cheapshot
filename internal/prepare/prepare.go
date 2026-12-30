package prepare

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type Options struct {
	Provider    string
	Model       string
	MaxTokens   any // nil when not given; see CheckLengthLimit
	System      string
	Template    string
	FileInput   bool
	JSONMode    bool
	JSONSchema  json.RawMessage
	ExtraBody   map[string]any
	Temperature *float64
}

var reservedKeys = map[string]bool{
	"extra_body": true, "temperature": true, "top_p": true, "top_k": true,
	"seed": true, "stop": true, "max_tokens": true, "presence_penalty": true,
	"frequency_penalty": true, "min_p": true,
}

func DeepMerge(dst, src map[string]any) {
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, ok := dst[k].(map[string]any); ok {
				DeepMerge(dstMap, srcMap)
				continue
			}
		}
		dst[k] = v
	}
}

func Run(input io.Reader, output io.Writer, opts Options) error { //nolint:gocritic // opts passed by value intentionally for public API stability
	var parsedSchema *schemaInfo
	if opts.JSONSchema != nil {
		var schema map[string]any
		if err := json.Unmarshal(opts.JSONSchema, &schema); err != nil {
			return fmt.Errorf("invalid JSON schema: %w", err)
		}
		name, _ := schema["title"].(string)
		parsedSchema = &schemaInfo{name: name, schema: schema}
	}

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 0, 1024*1024), 10*1024*1024)

	// Held back until every line is good: behind a pipe, run would send the lines before a bad one.
	var prepared bytes.Buffer
	lineNum := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lineNum++

		content, customID, perLine, err := parseLine(line, lineNum, &opts)
		if err != nil {
			return err
		}

		jsonLine, err := formatLine(customID, content, &opts, parsedSchema, perLine)
		if err != nil {
			return fmt.Errorf("line %d: %w", lineNum, err)
		}

		prepared.Write(jsonLine)
		prepared.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("after line %d: %w", lineNum, err)
	}
	if lineNum == 0 {
		return fmt.Errorf("empty input")
	}

	if _, err := prepared.WriteTo(output); err != nil {
		return fmt.Errorf("writing output: %w", err)
	}
	return nil
}

type schemaInfo struct {
	name   string
	schema map[string]any
}

func formatOpenAI(customID, content string, opts *Options, si *schemaInfo, perLine map[string]any) ([]byte, error) {
	messages := []map[string]string{}
	if opts.System != "" {
		messages = append(messages, map[string]string{"role": "system", "content": opts.System})
	}
	messages = append(messages, map[string]string{"role": "user", "content": content})

	body := map[string]any{
		"model":    opts.Model,
		"messages": messages,
	}
	if opts.MaxTokens != nil {
		body["max_tokens"] = opts.MaxTokens
	}

	if si != nil {
		name := si.name
		if name == "" {
			name = "response"
		}
		body["response_format"] = map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   name,
				"strict": true,
				"schema": si.schema,
			},
		}
	} else if opts.JSONMode {
		body["response_format"] = map[string]any{"type": "json_object"}
	}

	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.ExtraBody != nil {
		DeepMerge(body, opts.ExtraBody)
	}
	applyPerLine(body, perLine)
	if limit := body["max_tokens"]; limit != nil {
		if err := CheckLengthLimit(limit); err != nil {
			return nil, fmt.Errorf("max_tokens %w", err)
		}
	}

	req := map[string]any{
		"custom_id": customID,
		"method":    "POST",
		"url":       "/v1/chat/completions",
		"body":      body,
	}
	return json.Marshal(req)
}

func formatAnthropic(customID, content string, opts *Options, si *schemaInfo, perLine map[string]any) ([]byte, error) {
	params := map[string]any{
		"model": opts.Model,
		"messages": []map[string]string{
			{"role": "user", "content": content},
		},
	}
	if opts.MaxTokens != nil {
		params["max_tokens"] = opts.MaxTokens
	}

	sys := opts.System
	if si != nil {
		name := si.name
		if name == "" {
			name = "structured_output"
		}
		params["tools"] = []map[string]any{{
			"name":         name,
			"description":  "Record the structured response",
			"input_schema": si.schema,
		}}
		params["tool_choice"] = map[string]string{"type": "tool", "name": name}
	} else if opts.JSONMode {
		if sys == "" {
			sys = "Respond with valid JSON only."
		} else if !strings.Contains(strings.ToLower(sys), "json") {
			sys += "\n\nRespond with valid JSON only."
		}
	}

	if sys != "" {
		params["system"] = sys
	}

	if opts.Temperature != nil {
		params["temperature"] = *opts.Temperature
	}
	if opts.ExtraBody != nil {
		DeepMerge(params, opts.ExtraBody)
	}
	applyPerLine(params, perLine)
	limit := params["max_tokens"]
	if limit == nil {
		return nil, fmt.Errorf("the anthropic format needs a length limit: pass --max-tokens or set max_tokens in the profile")
	}
	if err := CheckLengthLimit(limit); err != nil {
		return nil, fmt.Errorf("max_tokens %w", err)
	}

	req := map[string]any{
		"custom_id": customID,
		"params":    params,
	}
	return json.Marshal(req)
}

// CheckLengthLimit takes the value as the flag, YAML or JSON gave it: turning it into an int first
// would cut a fraction off without a word.
func CheckLengthLimit(limit any) error {
	valid := false
	switch n := limit.(type) {
	case int:
		valid = n > 0
	case int64:
		valid = n > 0
	case uint64:
		valid = n > 0
	case float64:
		valid = n > 0 && n == math.Trunc(n) && !math.IsInf(n, 0)
	}
	if !valid {
		return fmt.Errorf("%#v is not a whole number above zero", limit)
	}
	return nil
}

func parseLine(line string, lineNum int, opts *Options) (content, customID string, perLine map[string]any, err error) {
	var fields map[string]string
	switch {
	case opts.FileInput:
		path := line
		data, err := os.ReadFile(path)
		if err != nil {
			return "", "", nil, fmt.Errorf("line %d: reading file %s: %w", lineNum, path, err)
		}
		fields = map[string]string{
			"Name":    filepath.Base(path),
			"Path":    path,
			"Content": string(data),
		}
		customID = sanitizeID(path)
	case isJSON(line):
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			return "", "", nil, fmt.Errorf("line %d: invalid JSON: %w", lineNum, err)
		}
		fields = make(map[string]string)
		for k, v := range obj {
			if !reservedKeys[k] {
				fields[k] = fieldText(v)
			}
		}
		customID = fmt.Sprintf("line-%d", lineNum)
		if id, ok := fields["id"]; ok {
			customID = sanitizeID(id)
			if customID == "" || string(obj["id"]) == "null" {
				return "", "", nil, fmt.Errorf("line %d: the id is null or empty", lineNum)
			}
		}
		if perLine, err = extractPerLine(obj); err != nil {
			return "", "", nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
	default:
		fields = map[string]string{
			"text":    line,
			"Content": line,
		}
		customID = fmt.Sprintf("line-%d", lineNum)
	}

	content, err = applyTemplate(opts.Template, fields)
	if err != nil {
		return "", "", nil, fmt.Errorf("line %d: %w", lineNum, err)
	}
	return content, customID, perLine, nil
}

func formatLine(customID, content string, opts *Options, si *schemaInfo, perLine map[string]any) ([]byte, error) {
	switch opts.Provider {
	case "openai":
		return formatOpenAI(customID, content, opts, si, perLine)
	case "anthropic":
		return formatAnthropic(customID, content, opts, si, perLine)
	default:
		return nil, fmt.Errorf("unknown provider: %s", opts.Provider)
	}
}

func fieldText(raw json.RawMessage) string {
	if raw[0] == '"' {
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	}
	var buf bytes.Buffer
	_ = json.Compact(&buf, raw)
	return buf.String()
}

func extractPerLine(obj map[string]json.RawMessage) (map[string]any, error) {
	pl := make(map[string]any)
	for k, raw := range obj {
		if reservedKeys[k] {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil { // a number too large for a float64
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			if _, isObject := v.(map[string]any); k == "extra_body" && !isObject {
				return nil, fmt.Errorf("extra_body %s is not a JSON object", raw)
			}
			pl[k] = v
		}
	}
	return pl, nil
}

func applyPerLine(body, perLine map[string]any) {
	if perLine == nil {
		return
	}
	for k, v := range perLine {
		if k == "extra_body" {
			DeepMerge(body, v.(map[string]any))
			continue
		}
		body[k] = v
	}
}

var placeholder = regexp.MustCompile(`(?s)\{\{.*?(?:\}\}|$)`)

func applyTemplate(tmpl string, fields map[string]string) (string, error) {
	if tmpl == "" {
		if v, ok := fields["Content"]; ok {
			return v, nil
		}
		if v, ok := fields["text"]; ok {
			return v, nil
		}
		if len(fields) == 1 {
			for name, v := range fields {
				if name != "id" {
					return v, nil
				}
			}
		}
		return "", fmt.Errorf("cannot tell which field is the prompt (fields: %s); name one \"text\" or use --template", fieldNames(fields))
	}

	unknown := ""
	content := placeholder.ReplaceAllStringFunc(tmpl, func(p string) string {
		name, closed := strings.CutSuffix(p[2:], "}}")
		name, dotted := strings.CutPrefix(name, ".")
		value, ok := fields[name]
		if (!closed || !dotted || !ok) && unknown == "" {
			unknown = p
		}
		return value
	})
	if unknown != "" {
		return "", fmt.Errorf("unknown placeholder %.80s (fields: %s)", unknown, fieldNames(fields))
	}
	return content, nil
}

func fieldNames(fields map[string]string) string {
	if len(fields) == 0 {
		return "none"
	}
	return strings.Join(slices.Sorted(maps.Keys(fields)), ", ")
}

func sanitizeID(s string) string {
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, "\\", "-")
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.ReplaceAll(s, ".", "-")
	if len(s) > 64 {
		s = s[len(s)-64:]
	}
	return s
}

func isJSON(s string) bool {
	return s != "" && s[0] == '{'
}
