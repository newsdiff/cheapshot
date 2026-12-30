package step

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/paths"
)

// shape describes an input, a record or an answer in the one part of JSON Schema that every maker's strict mode
// accepts and enforces.
type shape struct {
	Type                 string            `json:"type"`
	Properties           map[string]*shape `json:"properties"`
	Required             []string          `json:"required"`
	AdditionalProperties *bool             `json:"additionalProperties"`
	Items                *shape            `json:"items"`
	Enum                 []string          `json:"enum"`
	Description          string            `json:"description"`

	isNullable bool // "type": [TYPE, "null"]
}

// anyType is how a description of an input says that a value may be anything: it lists every type, so that a forgotten
// one is not read as that.
var anyType = []string{typeList, "boolean", typeNull, "number", typeObject, typeString}

const (
	typeObject = "object"
	typeList   = "array"
	typeString = "string"
	typeNull   = "null"
	typeAny    = "any" // in the code alone

	maxLevels = 10

	wordPointer = "$ref"
)

// wordsOf holds the words each type may use, beside type and description.
var wordsOf = map[string][]string{
	typeObject: {"properties", "required", "additionalProperties"},
	typeList:   {"items"},
	typeString: {"enum"},
	"boolean":  nil, "integer": nil, "number": nil,
}

// UnmarshalJSON checks the words itself: encoding/json would take "Items" for "items".
func (s *shape) UnmarshalJSON(data []byte) error {
	var words map[string]json.RawMessage
	if err := json.Unmarshal(data, &words); err != nil {
		return err
	}
	var types []string
	_ = json.Unmarshal(words["type"], &types) // one type alone is no list
	isAny := slices.Equal(slices.Sorted(slices.Values(types)), anyType)
	if isAny || (len(types) == 2 && slices.Contains(types, typeNull)) {
		s.isNullable = true
		words["type"] = encode(typeAny)
		if !isAny {
			words["type"] = encode(types[1-slices.Index(types, typeNull)])
		}
		data = encode(words)
	}
	type plain shape
	if err := json.Unmarshal(data, (*plain)(s)); err != nil {
		return err
	}
	if _, ok := words[wordPointer]; ok {
		return fmt.Errorf("%s may not be used here: the description of an answer is sent to a model whole", wordPointer)
	}
	allowed, ok := wordsOf[s.Type]
	if !ok && !isAny {
		return fmt.Errorf("type %q is not one of %s", s.Type, strings.Join(slices.Sorted(maps.Keys(wordsOf)), ", "))
	}
	for _, word := range slices.Sorted(maps.Keys(words)) {
		if word != "type" && word != "description" && !slices.Contains(allowed, word) {
			return fmt.Errorf("%q may not be used with type %s", word, s.Type)
		}
	}
	// The description is sent as it was written, and encoding/json reads a null as an empty text or list.
	if string(words["description"]) == typeNull {
		return errors.New("description must be a string")
	}
	if enum, ok := words["enum"]; ok {
		var values []*string
		_ = json.Unmarshal(enum, &values) // read as strings above
		s.Enum = nil
		for _, value := range values {
			if value != nil {
				s.Enum = append(s.Enum, *value)
			}
		}
		if len(s.Enum) == 0 || slices.Contains(values, nil) != s.isNullable {
			return errors.New("enum must list one string or more, and null where the type has it and nowhere else")
		}
	}
	return nil
}

// loadShape reads the description of an input or of records, with the blocks its pointers name in their place.
func loadShape(path string) (*shape, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if data, err = followPointers(data, path); err != nil {
		return nil, err
	}
	return readShape(path, data, false)
}

// loadAnswerShape also returns the description as it is sent to a model.
func loadAnswerShape(path string) (*shape, json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	s, err := readShape(path, data, true)
	return s, compact(data), err
}

func readShape(path string, data []byte, isAnswer bool) (s *shape, err error) {
	if err = json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s == nil || s.Type != typeObject || s.isNullable {
		return nil, fmt.Errorf("%s: the top must be an object", path)
	}
	if err := s.check("$", 1, isAnswer); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// followPointers puts the block that a pointer names, {"$ref": "FILE#/properties/NAME"}, in the pointer's place. within
// holds the blocks that text is a part of.
func followPointers(text json.RawMessage, file string, within ...string) (json.RawMessage, error) {
	var words map[string]json.RawMessage
	if json.Unmarshal(text, &words) != nil {
		return text, nil //nolint:nilerr // no object holds no pointer, and readShape refuses what is not JSON
	}
	pointer, ok := words[wordPointer]
	if !ok {
		for _, word := range slices.Sorted(maps.Keys(words)) {
			var err error
			if words[word], err = followPointers(words[word], file, within...); err != nil {
				return nil, err
			}
		}
		return encode(words), nil
	}
	block, target, at, err := readPointer(pointer, file)
	switch {
	case err != nil:
	case len(words) > 1:
		err = errors.New("no other word may stand beside it")
	case slices.Contains(within, at):
		err = errors.New("it leads in a circle")
	default:
		return followPointers(block, target, append(within, at)...)
	}
	return nil, fmt.Errorf("%s: %s %s: %w", file, wordPointer, pointer, err)
}

// readPointer returns the block, the file it stands in, and its place, the same for every way to write the pointer.
func readPointer(pointer json.RawMessage, from string) (block json.RawMessage, file, at string, err error) {
	var ref string
	_ = json.Unmarshal(pointer, &ref) // what is no text is refused as an empty one
	name, path, _ := strings.Cut(ref, "#/")
	if name == "" || path == "" {
		return nil, "", "", errors.New("it must name a block of another file, as FILE#/properties/NAME")
	}
	if file, err = paths.Named(from, name); err == nil {
		err = checkSameProject(filepath.Dir(from), filepath.Dir(file))
	}
	if err != nil {
		return nil, "", "", err
	}
	if block, err = os.ReadFile(file); err != nil {
		return nil, "", "", err
	}
	for word := range strings.SplitSeq(path, "/") {
		var words map[string]json.RawMessage
		if err := json.Unmarshal(block, &words); err != nil || words[word] == nil {
			return nil, "", "", errors.Join(fmt.Errorf("%s has no such block", file), err)
		}
		block = words[word]
	}
	return block, file, file + "#/" + path, nil
}

// notInAnswer are names of keys that ask for the model's reasoning, which Anthropic names as a cause of refusal.
var notInAnswer = []string{"reasoning", "thinking", "trace"}

// check holds an answer's description to more, because makers refuse to answer in one with an optional key or a null.
func (s *shape) check(path string, level int, isAnswer bool) error {
	if s == nil {
		return fmt.Errorf("%s is not described", path)
	}
	if level > maxLevels {
		return fmt.Errorf("%s is deeper than %d levels", path, maxLevels)
	}
	if isAnswer && s.isNullable {
		return fmt.Errorf("%s: the description of an answer may not allow null", path)
	}
	switch s.Type {
	case typeList:
		return s.Items.check(path+"[]", level+1, isAnswer)
	case typeString:
		seen := make(map[string]bool)
		for _, value := range s.Enum {
			if seen[fold(value)] {
				return fmt.Errorf("%s: two values of enum differ at most in capitals: %q", path, value)
			}
			seen[fold(value)] = true
		}
	case typeObject:
		return s.checkKeys(path, level, isAnswer)
	}
	return nil
}

func (s *shape) checkKeys(path string, level int, isAnswer bool) error {
	if len(s.Properties) == 0 {
		return fmt.Errorf("%s lists no properties", path)
	}
	if s.AdditionalProperties == nil || *s.AdditionalProperties {
		return fmt.Errorf("%s must set additionalProperties to false", path)
	}
	keys := slices.Sorted(maps.Keys(s.Properties))
	required := slices.Sorted(slices.Values(s.Required))
	if isAnswer && !slices.Equal(keys, required) {
		return fmt.Errorf("%s: required must name every property once and nothing else", path)
	}
	isUnknown := func(name string) bool { return s.Properties[name] == nil }
	if s.Required == nil || len(slices.Compact(slices.Clone(required))) < len(required) || slices.ContainsFunc(required, isUnknown) {
		return fmt.Errorf("%s: required must be there, [] when every key may be left out, and name properties alone, each once", path)
	}
	for _, key := range keys {
		if isAnswer && slices.Contains(notInAnswer, key) {
			return fmt.Errorf("%s: a key may not be named %q", path, key)
		}
		if err := s.Properties[key].check(path+"."+key, level+1, isAnswer); err != nil {
			return err
		}
	}
	return nil
}

// faults says where a value differs from its description, each as "path: what is wrong".
func (s *shape) faults(value any, path string) []string {
	if s.Type == typeAny {
		return nil
	}
	if !s.fits(value) {
		return []string{fmt.Sprintf("%s: %s is not of type %s", path, show(value), s.Type)}
	}
	var faults []string
	switch value := value.(type) {
	case string:
		if s.Enum != nil && !slices.Contains(s.Enum, value) {
			faults = append(faults, fmt.Sprintf("%s: %s is not one of %s", path, show(value), show(s.Enum)))
		}
	case []any:
		for i, one := range value {
			faults = append(faults, s.Items.faults(one, fmt.Sprintf("%s[%d]", path, i))...)
		}
	case map[string]any:
		for _, key := range s.Required {
			if _, ok := value[key]; !ok {
				faults = append(faults, fmt.Sprintf("%s: `%s` is missing", path, key))
			}
		}
		for _, key := range slices.Sorted(maps.Keys(value)) {
			if known := s.Properties[key]; known != nil {
				faults = append(faults, known.faults(value[key], path+"."+key)...)
			} else {
				faults = append(faults, fmt.Sprintf("%s: `%s` is not in the description", path, key))
			}
		}
	}
	return faults
}

// hold names the first place where a JSON text differs from its description.
func (s *shape) hold(text json.RawMessage, name string) error {
	value, err := decode(text)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	switch faults := s.faults(value, name); len(faults) {
	case 0:
		return nil
	case 1:
		return errors.New(faults[0])
	default:
		return fmt.Errorf("%s (and %d more)", faults[0], len(faults)-1)
	}
}

// fitsInto names the first place where a value that fits s may not fit the other description.
func (s *shape) fitsInto(other *shape, path string) error {
	switch {
	case other.Type == typeAny:
		return nil
	case s.Type != other.Type && (s.Type != "integer" || other.Type != "number"):
		return fmt.Errorf("%s is of type %s, not %s", path, s.Type, other.Type)
	case s.isNullable && !other.isNullable:
		return fmt.Errorf("%s may be null", path)
	case s.Type == typeList:
		return s.Items.fitsInto(other.Items, path+"[]")
	case other.Enum != nil && (s.Enum == nil || slices.ContainsFunc(s.Enum, func(word string) bool { return !slices.Contains(other.Enum, word) })):
		return fmt.Errorf("%s may hold a word that is not one of %s", path, show(other.Enum))
	}
	for _, name := range other.Required {
		switch {
		case s.Properties[name] == nil:
			return fmt.Errorf("%s: %q is missing", path, name)
		case !slices.Contains(s.Required, name):
			return fmt.Errorf("%s: %q may be left out", path, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		if other.Properties[name] == nil {
			return fmt.Errorf("%s: %q is not asked for", path, name)
		}
		if err := s.Properties[name].fitsInto(other.Properties[name], path+"."+name); err != nil {
			return err
		}
	}
	return nil
}

// trim leaves out the fields the description does not name and writes the others in the order of required, then those
// that may be left out, by name. What is wrong otherwise is left for hold.
func (s *shape) trim(text json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	var items []json.RawMessage
	switch {
	case s.Type == typeObject && json.Unmarshal(text, &fields) == nil && fields != nil:
		for name, value := range fields {
			if described := s.Properties[name]; described != nil {
				fields[name] = described.trim(value)
			} else {
				delete(fields, name)
			}
		}
		optional := slices.DeleteFunc(slices.Sorted(maps.Keys(fields)), func(name string) bool { return slices.Contains(s.Required, name) })
		return object(slices.Concat(s.Required, optional), fields)
	case s.Type == typeList && json.Unmarshal(text, &items) == nil:
		for i, item := range items {
			items[i] = s.Items.trim(item)
		}
		return encode(items)
	default:
		return text
	}
}

// object writes the values under the names, in their order; one that is not there is left out.
func object(names []string, values map[string]json.RawMessage) json.RawMessage {
	var out bytes.Buffer
	for _, name := range names {
		value, ok := values[name]
		if !ok {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.Write(encode(name))
		out.WriteByte(':')
		out.Write(value)
	}
	return slices.Concat([]byte("{"), out.Bytes(), []byte("}"))
}

func (s *shape) fits(value any) bool {
	switch value := value.(type) {
	case nil:
		return s.isNullable
	case map[string]any:
		return s.Type == typeObject
	case []any:
		return s.Type == typeList
	case string:
		return s.Type == typeString
	case bool:
		return s.Type == "boolean"
	case json.Number:
		return s.Type == "number" || (s.Type == "integer" && !strings.ContainsAny(value.String(), ".eE"))
	default:
		return false
	}
}

// decode keeps numbers as they are written.
func decode(data []byte) (any, error) {
	if !json.Valid(data) {
		return nil, fmt.Errorf("not JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value any
	err := dec.Decode(&value)
	return value, err
}

func compact(data []byte) []byte {
	var out bytes.Buffer
	_ = json.Compact(&out, data) // the callers have read data as JSON
	return out.Bytes()
}

// encode leaves <, > and & as they are: the model reads this text.
func encode(value any) []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value) // strings, and values that came from JSON
	return bytes.TrimRight(out.Bytes(), "\n")
}

func show(value any) string {
	const limit = 160
	text := []rune(string(encode(value)))
	if len(text) <= limit {
		return string(text)
	}
	return string(text[:limit]) + "…"
}
