package jsonl

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

func NewScanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, 1024*1024), 10*1024*1024)
	return s
}

func NewScannerFromBytes(data []byte) *bufio.Scanner {
	return NewScanner(bytes.NewReader(data))
}

type Request struct {
	CustomID string
	Body     json.RawMessage
}

func ReadRequests(r io.Reader, format string) ([]Request, error) {
	return readLines(r, func(line []byte) (request Request, id string, err error) {
		var parsed struct {
			CustomID string          `json:"custom_id"`
			Body     json.RawMessage `json:"body"`
			Params   json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &parsed); err != nil {
			return request, "", fmt.Errorf("invalid JSON: %w", err)
		}
		if parsed.CustomID == "" {
			return request, "", errors.New("missing custom_id")
		}

		field, body := "body", parsed.Body
		if format == "anthropic" {
			field, body = "params", parsed.Params
		}
		if len(body) == 0 || string(body) == "null" {
			return request, "", fmt.Errorf("no %q, which the %s format needs; was it prepared for another format?", field, format)
		}
		return Request{CustomID: parsed.CustomID, Body: body}, parsed.CustomID, nil
	})
}

// Call is an input line of the call command.
type Call struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt"`
	Input  string `json:"input"`
}

func ReadCalls(r io.Reader) ([]Call, error) {
	return readLines(r, func(line []byte) (call Call, id string, err error) {
		if err := DecodeStrict(line, &call); err != nil {
			return call, "", err
		}
		if call.ID == "" || call.Prompt == "" || call.Input == "" {
			return call, "", errors.New("id, prompt and input must all be there and not empty")
		}
		return call, call.ID, nil
	})
}

// StepInput is an input line of the call command when it runs a step.
type StepInput struct {
	ID    string          `json:"id"`
	Input json.RawMessage `json:"input"`
}

func ReadStepInputs(r io.Reader) ([]StepInput, error) {
	return readLines(r, func(line []byte) (item StepInput, id string, err error) {
		if err := DecodeStrict(line, &item); err != nil {
			return item, "", err
		}
		if item.ID == "" || len(item.Input) == 0 {
			return item, "", errors.New("id and input must both be there")
		}
		return item, item.ID, nil
	})
}

// DecodeStrict reads one JSON value and refuses a field that into does not have.
func DecodeStrict(data []byte, into any) error {
	if !json.Valid(data) {
		return errors.New("invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(into)
}

// DecodeYAML reads one YAML document and refuses a field that into does not have, and what the decoder would leave out
// without a word: an empty item of a list, and a second document.
func DecodeYAML(data []byte, into any) error {
	if err := RefuseSecondDocument(data); err != nil {
		return err
	}
	var document yaml.Node
	err := yaml.Unmarshal(data, &document)
	if err == nil {
		err = refuseEmptyItem(&document)
	}
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	return dec.Decode(into)
}

func RefuseSecondDocument(data []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var first, second yaml.Node
	err := dec.Decode(&first)
	if err == nil {
		err = dec.Decode(&second)
	}
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return err
	default:
		return fmt.Errorf("line %d: a second document begins here, and a file holds one", second.Line)
	}
}

func refuseEmptyItem(node *yaml.Node) error {
	for _, one := range node.Content {
		if node.Kind == yaml.SequenceNode && one.Tag == "!!null" {
			return fmt.Errorf("line %d: an item of a list is empty", one.Line)
		}
		if err := refuseEmptyItem(one); err != nil {
			return err
		}
	}
	return nil
}

// readLines refuses the whole input at its first bad line, at a repeated id and when there is no line.
func readLines[T any](r io.Reader, parse func(line []byte) (item T, id string, err error)) ([]T, error) {
	var items []T
	lineOf := make(map[string]int)
	scanner := NewScanner(r)
	lineNum := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		lineNum++

		item, id, err := parse(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
		if first, ok := lineOf[id]; ok {
			return nil, fmt.Errorf("lines %d and %d have the same id %q", first, lineNum, id)
		}
		lineOf[id] = lineNum
		items = append(items, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("after line %d: %w", lineNum, err)
	}
	if len(items) == 0 {
		return nil, errors.New("empty input")
	}
	return items, nil
}
