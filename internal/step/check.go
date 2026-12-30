package step

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// compiler turns a check into a function. It reads the check against the descriptions of the answer and the
// input, so that a check that asks for what they do not have is refused before a call is paid for.
type compiler struct {
	answer, input *shape
	// item is what a path that starts at item reads: nil but in must and where.
	item *shape
	// writeInto names the field into which find_quote writes what it found, "" for none.
	writeInto string
	// lacks gathers the paths into the input that its description has not: a check may read what only another form's
	// input has, and who compiles knows the forms.
	lacks map[string]bool
}

func newCompiler(answer, input *shape) compiler {
	return compiler{answer: answer, input: input, lacks: make(map[string]bool)}
}

// data is what a check reads: one answer and the input it answers.
type data struct{ answer, input any }

type (
	selector func(d data, item any) []any
	itemTest func(d data, item any) bool
	// valueTest also gets the item the value belongs to, for {field}.
	valueTest func(d data, value, item any) bool
)

const (
	wordEmpty    = "empty"
	wordNotEmpty = "not_empty"
)

// row returns what counts the items or groups that fail the check.
func (c *compiler) row(row map[string]any) (func(d data) int, error) {
	has := func(key string) bool { _, ok := row[key]; return ok }
	if tests, _ := row["must"].(map[string]any); c.writeInto != "" && (tests["find_quote"] == nil || len(tests) != 1) {
		return nil, errors.New("write_into goes with find_quote as the only test in must")
	}
	for _, key := range slices.Sorted(maps.Keys(row)) {
		if !slices.Contains([]string{"each", "must", "count", "is", "per", "where"}, key) {
			return nil, fmt.Errorf("unknown key %q", key)
		}
	}
	switch {
	case has("each") && has("must") && len(row) == 2:
		return c.each(row["each"], row["must"])
	case has("count") && has("is") && !has("each") && !has("must"):
		failing, err := c.count(row, nil)
		return func(d data) int { return failing(d, nil) }, err
	default:
		return nil, errors.New("a check is each with must, or count with is and, if needed, where and per")
	}
}

func (c *compiler) each(paths, must any) (func(d data) int, error) {
	list, err := oneOrMore("each", paths)
	if err != nil {
		return nil, err
	}
	var counts []func(d data) int
	for _, path := range list {
		find, item, err := c.path(path, nil)
		if err != nil {
			return nil, err
		}
		if c.writeInto != "" {
			if err := c.checkField(path, item); err != nil {
				return nil, err
			}
		}
		if item == nil {
			continue
		}
		under := *c
		under.item = item
		passes, err := under.must(must, item)
		if err != nil {
			return nil, err
		}
		counts = append(counts, func(d data) int {
			failed := 0
			for _, one := range find(d, nil) {
				if !passes(d, one) {
					failed++
				}
			}
			return failed
		})
	}
	return func(d data) int {
		failed := 0
		for _, count := range counts {
			failed += count(d)
		}
		return failed
	}, nil
}

// count reads a row, or with an item the same words as a test inside that item.
func (c *compiler) count(row map[string]any, on *shape) (func(d data, on any) int, error) {
	low, high, err := bounds(row["is"])
	if err != nil {
		return nil, err
	}
	path, _ := row["count"].(string)
	find, item, err := c.path(path, on)
	if err != nil {
		return nil, err
	}
	counts := func(data, any) bool { return true }
	if where, ok := row["where"]; ok && item != nil {
		under := *c
		under.item, under.writeInto = item, ""
		if counts, err = under.must(where, item); err != nil {
			return nil, err
		}
	}
	var groupBy []func(item any) any
	per, isGrouped := row["per"]
	if isGrouped && item != nil {
		fields, err := oneOrMore("per", per)
		if err != nil {
			return nil, err
		}
		for _, path := range fields {
			get, _, err := field(item, path)
			if err != nil {
				return nil, err
			}
			groupBy = append(groupBy, get)
		}
	}
	return func(d data, on any) int {
		groups := make(map[string]int)
		if !isGrouped {
			groups[""] = 0
		}
		for _, one := range find(d, on) {
			key := ""
			for _, get := range groupBy {
				key += string(encode(get(one))) + "\n"
			}
			// A group none of whose items counts is still a group, of 0.
			groups[key] += 0
			if counts(d, one) {
				groups[key]++
			}
		}
		failed := 0
		for _, n := range groups {
			if n < low || n > high {
				failed++
			}
		}
		return failed
	}, nil
}

func bounds(is any) (low, high int, err error) {
	if n, ok := is.(int); ok {
		return n, n, nil
	}
	limits, _ := is.(map[string]any)
	low, high = 0, math.MaxInt
	for key, limit := range limits {
		n, ok := limit.(int)
		switch {
		case ok && key == "min":
			low = n
		case ok && key == "max":
			high = n
		default:
			limits = nil
		}
	}
	if len(limits) == 0 {
		return 0, 0, fmt.Errorf("is takes a whole number or {min:, max:}, not %v", is)
	}
	return low, high, nil
}

// must reads tests by field for an object, and one test for a plain value.
func (c *compiler) must(raw any, item *shape) (itemTest, error) {
	given, _ := raw.(map[string]any)
	_, isOneOf := given["one_of"]
	_, isCount := given["count"]
	if !isOneOf && !isCount && item.Type != typeObject {
		test, err := c.tests(raw, item, item)
		if err != nil {
			return nil, err
		}
		return func(d data, one any) bool { return test(d, one, one) }, nil
	}
	if len(given) == 0 {
		return nil, fmt.Errorf("an object is tested by field, not with %v", raw)
	}
	var all []itemTest
	for _, key := range slices.Sorted(maps.Keys(given)) {
		var test itemTest
		var err error
		switch {
		case key == "one_of":
			test, err = c.oneOf(given[key], item)
		case key == "find_quote":
			test, err = c.findQuote(given[key], item)
		case key == "count":
			test, err = c.countInside(given, item)
		case isCount && slices.Contains([]string{"is", "per", "where"}, key):
			continue
		default:
			test, err = c.fieldTest(key, given[key], item)
		}
		if err != nil {
			return nil, err
		}
		all = append(all, test)
	}
	return func(d data, one any) bool {
		return !slices.ContainsFunc(all, func(test itemTest) bool { return !test(d, one) })
	}, nil
}

func (c *compiler) countInside(given map[string]any, item *shape) (itemTest, error) {
	if !startsAtItem(given["count"]) {
		return nil, fmt.Errorf("count as a test takes a path that starts at item, not %v", given["count"])
	}
	failing, err := c.count(given, item)
	if err != nil {
		return nil, err
	}
	return func(d data, one any) bool { return failing(d, one) == 0 }, nil
}

func (c *compiler) fieldTest(path string, raw any, item *shape) (itemTest, error) {
	get, value, err := field(item, path)
	if err != nil {
		return nil, err
	}
	test, err := c.tests(raw, value, item)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return func(d data, one any) bool { return test(d, get(one), one) }, nil
}

func (c *compiler) oneOf(raw any, item *shape) (itemTest, error) {
	given, _ := raw.([]any)
	if len(given) == 0 {
		return nil, errors.New("one_of takes a list of alternatives")
	}
	alternatives := make([]itemTest, len(given))
	for i, alternative := range given {
		var err error
		if alternatives[i], err = c.must(alternative, item); err != nil {
			return nil, err
		}
	}
	return func(d data, one any) bool {
		passed := 0
		for _, test := range alternatives {
			if test(d, one) {
				passed++
			}
		}
		return passed == 1
	}, nil
}

// tests reads what one value must pass, all of it.
func (c *compiler) tests(raw any, value, item *shape) (valueTest, error) {
	if raw == wordEmpty || raw == wordNotEmpty {
		raw = map[string]any{raw.(string): true}
	}
	given, _ := raw.(map[string]any)
	if len(given) == 0 {
		return nil, fmt.Errorf("%v is not a test", raw)
	}
	var all []valueTest
	for _, name := range slices.Sorted(maps.Keys(given)) {
		test, err := c.test(name, given[name], value, item)
		if err != nil {
			return nil, err
		}
		all = append(all, test)
	}
	return func(d data, value, item any) bool {
		return !slices.ContainsFunc(all, func(test valueTest) bool { return !test(d, value, item) })
	}, nil
}

func (c *compiler) test(name string, wanted any, value, item *shape) (valueTest, error) {
	switch name {
	case "equals":
		want, err := jsonValue(wanted)
		if err != nil {
			return nil, err
		}
		return func(_ data, value, _ any) bool { return same(value, want) }, nil
	case "in":
		return c.in(wanted, item)
	case "contains", "contains_any", "lacks":
		if !value.canBeEmpty() {
			return nil, fmt.Errorf("%s tests a string or a list, not type %s", name, value.Type)
		}
		texts, err := oneOrMore(name, wanted)
		if _, isText := wanted.(string); err != nil || (isText && name == "contains_any") || (!isText && name == "contains") {
			return nil, fmt.Errorf("contains takes a text, contains_any a list of texts, lacks either; %s has %v", name, wanted)
		}
		return func(_ data, value, _ any) bool {
			found := slices.ContainsFunc(texts, func(text string) bool { return contains(value, text) })
			return found == (name != "lacks")
		}, nil
	case "stands_in":
		return c.standsIn(wanted, value, item)
	case wordEmpty, wordNotEmpty:
		if wanted != true {
			return nil, fmt.Errorf("%s stands alone", name)
		}
		if !value.canBeEmpty() {
			return nil, fmt.Errorf("%s tests a string or a list, not type %s", name, value.Type)
		}
		return func(_ data, value, _ any) bool { return isEmpty(value) == (name == wordEmpty) }, nil
	default:
		return nil, fmt.Errorf("unknown test %q", name)
	}
}

func (c *compiler) in(wanted any, item *shape) (valueTest, error) {
	list, isList := wanted.([]any)
	if !isList {
		if !c.isPath(wanted) {
			return nil, fmt.Errorf("in takes a list of values, a path or a list of paths, not %v", wanted)
		}
		list = []any{wanted}
	}
	var values []any
	var paths []selector
	for _, one := range list {
		if c.isPath(one) {
			find, _, err := c.path(one.(string), item)
			if err != nil {
				return nil, err
			}
			paths = append(paths, find)
			continue
		}
		value, err := jsonValue(one)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return func(d data, value, item any) bool {
		if value == nil {
			return false
		}
		equal := func(other any) bool { return same(value, other) }
		if slices.ContainsFunc(values, equal) {
			return true
		}
		for _, find := range paths {
			for _, found := range find(d, item) {
				if list, ok := found.([]any); (ok && slices.ContainsFunc(list, equal)) || (!ok && equal(found)) {
					return true
				}
			}
		}
		return false
	}, nil
}

// standsIn looks for the words of a text, whole and in their order, in every text and number of what the paths find,
// however deep: what is found may be of no known shape.
func (c *compiler) standsIn(wanted any, value, item *shape) (valueTest, error) {
	if value.Type != typeString {
		return nil, fmt.Errorf("stands_in tests a string, not type %s", value.Type)
	}
	paths, err := oneOrMore("stands_in", wanted)
	if err != nil {
		return nil, err
	}
	finds := make([]selector, len(paths))
	for i, path := range paths {
		if finds[i], _, err = c.path(path, item); err != nil {
			return nil, err
		}
	}
	return func(d data, value, item any) bool {
		text, _ := value.(string)
		words, _ := plainWords(text)
		return words != "" && slices.ContainsFunc(finds, func(find selector) bool {
			return slices.ContainsFunc(find(d, item), func(one any) bool { return holdsWords(one, words) })
		})
	}, nil
}

func holdsWords(value any, words string) bool {
	switch value := value.(type) {
	case string, json.Number:
		plain, places := plainWords(textOf(value))
		return findWords(words, plain, places, 0) >= 0
	case []any:
		return slices.ContainsFunc(value, func(one any) bool { return holdsWords(one, words) })
	case map[string]any:
		for _, one := range value {
			if holdsWords(one, words) {
				return true
			}
		}
	}
	return false
}

// checkField refuses a write_into that would change what the model or the caller wrote.
func (c *compiler) checkField(path string, item *shape) error {
	if hops, err := parsePath(c.writeInto); err != nil || len(hops) != 1 {
		return fmt.Errorf("write_into takes the name of one new field, not %q", c.writeInto)
	}
	if hops, _ := parsePath(path); hops[0].field == inputRoot {
		return fmt.Errorf("write_into writes into the answer, and %s is of the input", path)
	}
	if item.Properties[c.writeInto] != nil {
		return fmt.Errorf("write_into: the answer's description has %q in %s: the model would write it", c.writeInto, path)
	}
	return nil
}

// findQuote searches the first text that has the opening words, and no other.
func (c *compiler) findQuote(raw any, item *shape) (itemTest, error) {
	var spec struct{ first, last func(item any) any }
	given, _ := raw.(map[string]any)
	for key, get := range map[string]*func(item any) any{"first_words": &spec.first, "last_words": &spec.last} {
		path, _ := given[key].(string)
		found, value, err := field(item, path)
		if err != nil {
			return nil, fmt.Errorf("find_quote: %s: %w", key, err)
		}
		if value.Type != typeString {
			return nil, fmt.Errorf("find_quote: %s is not a string", path)
		}
		*get = found
	}
	places, err := oneOrMore("in", given["in"])
	if err != nil || len(given) != 3 {
		return nil, errors.New("find_quote takes first_words, last_words and in")
	}
	var texts []selector
	for _, path := range places {
		find, value, err := c.path(path, item)
		if err != nil {
			return nil, err
		}
		if value != nil && value.Type != typeString {
			return nil, fmt.Errorf("find_quote: %s is not a string", path)
		}
		texts = append(texts, find)
	}
	search := func(d data, one any) string {
		wordsAt := func(get func(item any) any) string {
			text, _ := get(one).(string)
			plain, _ := plainWords(text)
			return plain
		}
		first, last := wordsAt(spec.first), wordsAt(spec.last)
		if first == "" {
			return ""
		}
		for _, find := range texts {
			for _, text := range find(d, one) {
				if found, hasFirst := passage(text.(string), first, last); hasFirst {
					return found
				}
			}
		}
		return ""
	}
	return func(d data, one any) bool {
		found := search(d, one)
		if c.writeInto != "" {
			one.(map[string]any)[c.writeInto] = found
		}
		return found != ""
	}, nil
}

// passage returns the text's own characters from the first words to the last, "" when the last are not there.
func passage(text, first, last string) (found string, hasFirst bool) {
	plain, places := plainWords(text)
	start := findWords(first, plain, places, 0)
	if start < 0 {
		return "", false
	}
	end := start + len(first)
	if last == "" {
		return quoted(text, places, start, end), true
	}
	if after := findWords(last, plain, places, end); after >= 0 {
		end = after + len(last)
	} else {
		// The two ends of a short passage overlap: the closing counts from its last place inside the opening.
		inside := -1
		for at := findWords(last, plain, places, start); at >= 0; at = findWords(last, plain, places, at+1) {
			inside = at
		}
		if inside < 0 {
			return "", true
		}
		end = max(end, inside+len(last))
	}
	return quoted(text, places, start, end), true
}

func quoted(text string, places []int, start, end int) string {
	_, size := utf8.DecodeRuneInString(text[places[end-1]:])
	past := places[end-1] + size
	for { // a stress mark on the last letter has no place in places
		mark, size := utf8.DecodeRuneInString(text[past:])
		if !unicode.Is(unicode.M, mark) {
			return text[places[start]:past]
		}
		past += size
	}
}

// findWords returns the first place at or after from where the words stand whole, -1 for none: "armed" is not in
// "unarmed", nor "president" in "vice-president".
func findWords(words, plain string, places []int, from int) int {
	isBetween := func(at int) bool { return plain[at] == ' ' && places[at] != atHyphen }
	for at := from; ; at++ {
		next := strings.Index(plain[at:], words)
		if next < 0 {
			return -1
		}
		at += next
		if end := at + len(words); (at == 0 || isBetween(at-1)) && (end == len(plain) || isBetween(end)) {
			return at
		}
	}
}

var (
	tagPattern  = regexp.MustCompile(`<[^>]+>`)
	wordPattern = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{M}\p{N}]*(?:'[\p{L}\p{M}\p{N}]+)*`)
)

// atHyphen is the place of a space that stands for a hyphen inside a word.
const atHyphen = -1

// plainWords returns the words of a text as they are compared, and for each byte of them the place in the text of
// the letter it stands for.
func plainWords(text string) (plain string, places []int) {
	blanked := tagPattern.ReplaceAllStringFunc(text, func(tag string) string { return strings.Repeat(" ", len(tag)) })
	var letters []byte
	var from []int
	for at, letter := range blanked {
		switch letter = unicode.ToLower(letter); letter {
		case '’', 'ʼ', '‘':
			letter = '\''
		case 'ё':
			letter = 'е'
		case '\u2010', '\u2011': // a hyphen, and one that does not break
			letter = '-'
		case '\u00ad', '\u0301': // a soft hyphen, and a stress mark: one text has them and another not
			continue
		}
		letters = utf8.AppendRune(letters, letter)
		for len(from) < len(letters) {
			from = append(from, at)
		}
	}
	var words []byte
	lastEnd := 0
	for _, word := range wordPattern.FindAllIndex(letters, -1) {
		if len(words) > 0 {
			place := 0
			if string(letters[lastEnd:word[0]]) == "-" {
				place = atHyphen
			}
			words, places = append(words, ' '), append(places, place)
		}
		lastEnd = word[1]
		words, places = append(words, letters[word[0]:word[1]]...), append(places, from[word[0]:word[1]]...)
	}
	return string(words), places
}

var hopPattern = regexp.MustCompile(`^(?:\.?([A-Za-z_][A-Za-z0-9_]*)|\[([^\]]*)\])`)

// hop is one part of a path: a field, or without one the items of a list that pass the filter.
type hop struct{ field, filter string }

func parsePath(path string) ([]hop, error) {
	var hops []hop
	for rest := path; rest != ""; {
		m := hopPattern.FindStringSubmatch(rest)
		if m == nil || (len(hops) == 0 && strings.ContainsAny(rest[:1], ".[")) {
			return nil, fmt.Errorf("%q is not a path", path)
		}
		hops = append(hops, hop{m[1], m[2]})
		rest = rest[len(m[0]):]
	}
	if len(hops) == 0 {
		return nil, errors.New("a path is missing")
	}
	return hops, nil
}

const (
	inputRoot = "input"
	itemRoot  = "item"
)

// startsAtItem is false for the word item alone, which stays a value: a list of values may hold it.
func startsAtItem(raw any) bool {
	text, _ := raw.(string)
	return strings.HasPrefix(text, itemRoot+".") || strings.HasPrefix(text, itemRoot+"[")
}

// isPath tells a path from a value by its first segment.
func (c *compiler) isPath(raw any) bool {
	text, _ := raw.(string)
	first := text
	if end := strings.IndexAny(text, ".["); end >= 0 {
		first = text[:end]
	}
	return first == inputRoot || startsAtItem(raw) || c.answer.Properties[first] != nil
}

// path returns what finds the values, and their description. A key the input's description lacks finds
// nothing, the description is nil, and the path is noted in lacks. A key that an input leaves out, and a null, find nothing
// either.
func (c *compiler) path(path string, item *shape) (selector, *shape, error) {
	hops, err := parsePath(path)
	if err != nil {
		return nil, nil, err
	}
	isInput, isItem := hops[0].field == inputRoot, hops[0].field == itemRoot
	at, whose := c.answer, "the answer"
	switch {
	case isInput:
		at, hops = c.input, hops[1:]
	case isItem && c.item == nil:
		return nil, nil, fmt.Errorf("%s: item stands only in must and where", path)
	case isItem:
		at, hops, whose = c.item, hops[1:], "the item"
	}
	var walk []func(value, item any) []any
	for _, h := range hops {
		if h.field != "" {
			if at = at.Properties[h.field]; at == nil {
				if isInput {
					c.lacks[path] = true
					return func(data, any) []any { return nil }, nil, nil
				}
				return nil, nil, fmt.Errorf("%s: %s has no %q there", path, whose, h.field)
			}
			walk = append(walk, func(value, _ any) []any { return []any{value.(map[string]any)[h.field]} })
			continue
		}
		if at.Type != typeList {
			return nil, nil, fmt.Errorf("%s: [] on something that is not a list", path)
		}
		at = at.Items
		keep, err := filter(h.filter, at, item)
		if isInput && errors.Is(err, errNoField) {
			c.lacks[path] = true
			return func(data, any) []any { return nil }, nil, nil
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		walk = append(walk, func(value, item any) []any {
			var kept []any
			for _, one := range value.([]any) {
				if keep(one, item) {
					kept = append(kept, one)
				}
			}
			return kept
		})
	}
	return func(d data, item any) []any {
		found := []any{d.answer}
		switch {
		case isInput:
			found[0] = d.input
		case isItem:
			found[0] = item
		}
		for _, next := range walk {
			var reached []any
			for _, value := range found {
				reached = append(reached, next(value, item)...)
			}
			found = slices.DeleteFunc(reached, func(value any) bool { return value == nil })
		}
		return found
	}, at, nil
}

// filterPairs reads the inside of [key=value, key=value].
func filterPairs(inside string) ([][2]string, error) {
	if strings.TrimSpace(inside) == "" {
		return nil, nil
	}
	var pairs [][2]string
	for pair := range strings.SplitSeq(inside, ",") {
		key, want, _ := strings.Cut(pair, "=")
		key, want = strings.TrimSpace(key), strings.TrimSpace(want)
		if key == "" || want == "" {
			return nil, fmt.Errorf("[%s] is not [key=value]", inside)
		}
		pairs = append(pairs, [2]string{key, want})
	}
	return pairs, nil
}

var errNoField = errors.New("the answer has no")

func filter(inside string, value, item *shape) (func(value, item any) bool, error) {
	pairs, err := filterPairs(inside)
	if err != nil {
		return nil, err
	}
	var all []func(value, item any) bool
	for _, pair := range pairs {
		key, want := pair[0], pair[1]
		have := value.Properties[key]
		if have == nil {
			return nil, fmt.Errorf("%w %q there", errNoField, key)
		}
		test, err := filterTest(key, want, have, item)
		if err != nil {
			return nil, err
		}
		all = append(all, func(value, item any) bool { return test(value.(map[string]any)[key], item) })
	}
	return func(value, item any) bool {
		return !slices.ContainsFunc(all, func(test func(value, item any) bool) bool { return !test(value, item) })
	}, nil
}

func filterTest(key, want string, have, item *shape) (func(value, item any) bool, error) {
	if want == wordEmpty || want == wordNotEmpty {
		if !have.canBeEmpty() {
			return nil, fmt.Errorf("%s tests a string or a list, and %q is of type %s", want, key, have.Type)
		}
		return func(value, _ any) bool { return isEmpty(value) == (want == wordEmpty) }, nil
	}
	if have.Type == typeList || have.Type == typeObject {
		return nil, fmt.Errorf("[key=value] compares one plain value, and %q is of type %s", key, have.Type)
	}
	if strings.HasPrefix(want, "{") && strings.HasSuffix(want, "}") {
		get, _, err := field(item, want[1:len(want)-1])
		if err != nil {
			return nil, err
		}
		return func(value, item any) bool { return value != nil && same(value, get(item)) }, nil
	}
	return func(value, _ any) bool { return value != nil && textOf(value) == want }, nil
}

// textOf writes a value as it stands in a text: a string without its quotation marks.
func textOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return string(encode(value))
}

// field reads one field of an item; dots go deeper.
func field(item *shape, path string) (get func(item any) any, value *shape, err error) {
	if item == nil {
		return nil, nil, fmt.Errorf("{%s}: there is no item here to take a field of", path)
	}
	hops, err := parsePath(path)
	if err != nil {
		return nil, nil, err
	}
	for _, h := range hops {
		if h.field == "" {
			return nil, nil, fmt.Errorf("%q must be one field, without []", path)
		}
		if item = item.Properties[h.field]; item == nil {
			return nil, nil, fmt.Errorf("%q is not a field of the item checked", path)
		}
	}
	return func(one any) any {
		for _, h := range hops {
			fields, _ := one.(map[string]any) // of an input it may be left out or null
			one = fields[h.field]
		}
		return one
	}, item, nil
}

func (s *shape) canBeEmpty() bool { return s.Type == typeString || s.Type == typeList }

// isEmpty is false for a number and a flag, which are never empty, and true for a null and what is not there.
func isEmpty(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(value) == ""
	case []any:
		return len(value) == 0
	default:
		return false
	}
}

func contains(value any, text string) bool {
	if have, ok := value.(string); ok {
		return strings.Contains(fold(have), fold(text))
	}
	list, _ := value.([]any)
	return slices.ContainsFunc(list, func(one any) bool {
		have, ok := one.(string)
		return ok && fold(have) == fold(text)
	})
}

// fold makes letters that differ only in case the same.
func fold(text string) string {
	return strings.Map(func(r rune) rune {
		low := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			low = min(low, next)
		}
		return low
	}, text)
}

func same(a, b any) bool {
	x, isNumber := a.(json.Number)
	y, areNumbers := b.(json.Number)
	if !isNumber || !areNumbers {
		return reflect.DeepEqual(a, b)
	}
	// As whole numbers first: a float does not hold a long id exactly.
	m, errX := x.Int64()
	n, errY := y.Int64()
	if errX == nil && errY == nil {
		return m == n
	}
	f, _ := x.Float64()
	g, _ := y.Float64()
	return f == g
}

// jsonValue brings a value of the settings file to the form decode gives the same value.
func jsonValue(raw any) (any, error) {
	switch raw := raw.(type) {
	case string, bool:
		return raw, nil
	case int:
		return json.Number(strconv.Itoa(raw)), nil
	case float64:
		return json.Number(strconv.FormatFloat(raw, 'g', -1, 64)), nil
	case []any:
		list := make([]any, len(raw))
		for i, one := range raw {
			var err error
			if list[i], err = jsonValue(one); err != nil {
				return nil, err
			}
		}
		return list, nil
	default:
		return nil, fmt.Errorf("%v is no text, number, flag or list; a text that YAML reads as something else needs quotes", raw)
	}
}

func oneOrMore(key string, raw any) ([]string, error) {
	if text, ok := raw.(string); ok {
		return []string{text}, nil
	}
	list, _ := raw.([]any)
	texts := make([]string, len(list))
	isAllText := len(list) > 0
	for i, one := range list {
		text, ok := one.(string)
		texts[i], isAllText = text, isAllText && ok
	}
	if !isAllText {
		return nil, fmt.Errorf("%s takes one text or a list of them, not %v", key, raw)
	}
	return texts, nil
}
