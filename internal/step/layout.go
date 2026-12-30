package step

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/jsonl"
)

// layout is a file that says how lists of items are printed as texts, and which of their items have a name.
type layout struct {
	Reads      map[string][]string            `yaml:"reads"`
	Sets       map[string]string              `yaml:"sets"`
	Statements []namedItems                   `yaml:"statements"`
	Texts      map[string][]block             `yaml:"texts"`
	Parts      map[string]map[string][]choice `yaml:"parts"`
}

type namedItems struct {
	Of        string   `yaml:"of"`
	Name      string   `yaml:"name"`
	ChangedBy []string `yaml:"changed_by"`
	OnUpdate  struct {
		Send string `yaml:"send"`
		Only string `yaml:"only"`
	} `yaml:"on_update"`
}

type block struct {
	Each    string         `yaml:"each"`
	As      string         `yaml:"as"`
	Where   map[string]any `yaml:"where"`
	OncePer []string       `yaml:"once_per"`
	Line    string         `yaml:"line"`
	Slots   string         `yaml:"slots"`
	Blocks  []block        `yaml:"blocks"`
}

type choice struct {
	When map[string]any `yaml:"when"`
	Text string         `yaml:"text"`
}

// filled is what a layout step writes.
type filled struct {
	Texts       map[string]string `json:"texts"`
	UpdateTexts map[string]string `json:"update_texts"`
	Statements  []map[string]any  `json:"statements"`
	New         []string          `json:"new"`
	Changed     []string          `json:"changed"`
	Gone        []string          `json:"gone"`
}

func readLayout(raw []byte) (*layout, error) {
	var l layout
	if err := jsonl.DecodeYAML(raw, &l); err != nil {
		return nil, err
	}
	if err := l.check(); err != nil {
		return nil, err
	}
	f := filler{layout: &l}
	for _, kind := range l.Statements {
		reads := l.Reads[f.listOf(kind.Of)]
		if f.err != nil {
			return nil, f.err
		}
		if slices.Contains(reads, "name") || slices.Contains(reads, "list") {
			return nil, fmt.Errorf("statements of %s: reads has name or list, which every statement is given here", kind.Of)
		}
		if l.Texts[kind.OnUpdate.Send] == nil {
			return nil, fmt.Errorf("statements of %s: on_update sends %q, which is no text of the file", kind.Of, kind.OnUpdate.Send)
		}
	}
	return &l, nil
}

// check refuses a set or a slot that leads back to itself, and slots that no part defines.
func (l *layout) check() error {
	starts := make(map[string][]string)
	for _, name := range slices.Sorted(maps.Keys(l.Sets)) {
		hops, err := parsePath(l.Sets[name])
		if err != nil {
			return fmt.Errorf("sets: %s: %w", name, err)
		}
		starts[name] = []string{hops[0].field}
	}
	if err := refuseCircle(starts); err != nil {
		return fmt.Errorf("sets: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(l.Parts)) {
		used := make(map[string][]string)
		for slot, choices := range l.Parts[name] {
			for _, one := range choices {
				used[slot] = append(used[slot], l.slotsIn(one)...)
			}
		}
		if err := refuseCircle(used); err != nil {
			return fmt.Errorf("parts: %s: %w", name, err)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(l.Texts)) {
		if err := l.checkSlots(l.Texts[name]); err != nil {
			return fmt.Errorf("texts: %s: %w", name, err)
		}
	}
	return nil
}

// slotsIn returns every name a choice fills in: in its text, and in a path of its test and the sets that path starts from.
func (l *layout) slotsIn(one choice) (names []string) {
	texts := []string{one.Text}
	path, _ := one.When["has_none"].(string)
	for path != "" {
		texts = append(texts, path)
		hops, err := parsePath(path)
		if err != nil {
			break // said when the test is made
		}
		path = l.Sets[hops[0].field]
	}
	for _, text := range texts {
		for _, slot := range slotPattern.FindAllStringSubmatch(text, -1) {
			name, _, _ := strings.Cut(slot[1], "|")
			names = append(names, name)
		}
	}
	return names
}

// refuseCircle names the first name, in order, from which next leads to one it has passed.
func refuseCircle(next map[string][]string) error {
	var walk func(name string, passed []string) error
	walk = func(name string, passed []string) error {
		if slices.Contains(passed, name) {
			return fmt.Errorf("%s leads in a circle: %s", passed[0], strings.Join(append(passed, name), ", "))
		}
		for _, one := range next[name] {
			if err := walk(one, append(passed, name)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(next)) {
		if err := walk(name, nil); err != nil {
			return err
		}
	}
	return nil
}

func (l *layout) checkSlots(blocks []block) error {
	for i := range blocks {
		b := &blocks[i]
		if b.Slots != "" && l.Parts[b.Slots] == nil {
			return fmt.Errorf("slots names %q, which parts does not have (it has: %s)", b.Slots, strings.Join(slices.Sorted(maps.Keys(l.Parts)), ", "))
		}
		if err := l.checkSlots(b.Blocks); err != nil {
			return err
		}
	}
	return nil
}

// fill prints the lists of now, whole and once more cut to what is new, changed or gone since the statements before.
func (l *layout) fill(nowText, beforeText json.RawMessage) (*filled, error) {
	nowValue, _ := decode(nowText)
	now, isObject := nowValue.(map[string]any)
	beforeValue, _ := decode(beforeText)
	before, isList := beforeValue.([]any)
	if !isObject || !isList {
		return nil, errors.New("a layout is given now, an object of lists, and before, a list of statements")
	}
	f := filler{layout: l, data: now}
	f.checkData()
	if f.err != nil {
		return nil, f.err
	}
	all, is := f.statements(false)
	out := &filled{Texts: f.texts(), Statements: all, New: []string{}, Changed: []string{}, Gone: []string{}}
	if f.err != nil {
		return nil, f.err
	}

	last := filler{layout: l, data: maps.Clone(now)}
	last.setLists(before)
	last.checkData()
	if last.err != nil {
		return nil, fmt.Errorf("before: %w", last.err)
	}
	taken, was := last.statements(true)
	for _, one := range before {
		if !slices.ContainsFunc(taken, func(item map[string]any) bool { return same(one, item) }) {
			last.fail("no kind of statement gives %s of %s that name now", show(last.field(one, "name")), textOf(last.field(one, "list")))
		}
	}
	if last.err != nil {
		return nil, fmt.Errorf("before: %w", last.err)
	}
	var touched []*statement
	for _, name := range slices.Sorted(maps.Keys(is)) {
		switch {
		case was[name] == nil:
			out.New = append(out.New, name)
		case !slices.Equal(is[name].shown, was[name].shown):
			out.Changed = append(out.Changed, name)
		default:
			continue
		}
		touched = append(touched, is[name])
	}
	for _, name := range slices.Sorted(maps.Keys(was)) {
		if is[name] == nil {
			out.Gone = append(out.Gone, name)
			touched = append(touched, was[name])
		}
	}
	out.UpdateTexts = f.cutTexts(touched)
	return out, f.err
}

// statement is a name and what the lines of that name show, whatever their order.
type statement struct {
	kind  *namedItems
	item  map[string]any // the first of the lines
	shown []string       // of each line, the values that make it changed when they differ
}

// filler prints from data. It keeps its first error and goes on with empty values.
type filler struct {
	layout *layout
	data   map[string]any
	err    error
}

// scope is what a line can name: the items by their `as`, the item of the nearest each, and the slots of a part.
type scope struct {
	items   map[string]any
	current any
	slots   map[string][]choice
}

func (f *filler) fail(format string, args ...any) {
	if f.err == nil {
		f.err = fmt.Errorf(format, args...)
	}
}

func (f *filler) checkData() {
	if err := sameNames(slices.Collect(maps.Keys(f.layout.Reads)), f.data); err != nil {
		f.fail("the lists under reads: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(f.layout.Reads)) {
		for _, item := range f.list(f.data[name], name) {
			for _, field := range f.layout.Reads[name] {
				f.field(item, field)
			}
		}
	}
}

func (f *filler) list(value any, name string) []any {
	list, ok := value.([]any)
	if !ok {
		f.fail("%s is not a list", name)
	}
	return list
}

func (f *filler) field(item any, name string) any {
	fields, _ := item.(map[string]any)
	value, ok := fields[name]
	if !ok {
		f.fail("%s has no %q", show(item), name)
	}
	return value
}

func (f *filler) values(item any, names []string) string {
	values := make([]any, len(names))
	for i, name := range names {
		values[i] = f.field(item, name)
	}
	return string(encode(values))
}

// setLists puts the statements in the place of the lists they came from.
func (f *filler) setLists(statements []any) {
	for _, kind := range f.layout.Statements {
		f.data[f.listOf(kind.Of)] = []any{}
	}
	for _, one := range statements {
		name := textOf(f.field(one, "list"))
		if !slices.ContainsFunc(f.layout.Statements, func(kind namedItems) bool { return f.listOf(kind.Of) == name }) {
			f.fail("a statement came from the list %q, and none does now", name)
			return
		}
		f.data[name] = append(f.data[name].([]any), one)
	}
}

// listOf returns the name of the list a path starts from, by a set or itself.
func (f *filler) listOf(path string) string {
	hops, err := parsePath(path)
	if err != nil {
		f.fail("%w", err)
		return ""
	}
	if set, ok := f.layout.Sets[hops[0].field]; ok {
		return f.listOf(set)
	}
	return hops[0].field
}

func (f *filler) texts() map[string]string {
	texts := make(map[string]string)
	for _, name := range slices.Sorted(maps.Keys(f.layout.Texts)) {
		var lines []string
		for i := range f.layout.Texts[name] {
			lines = append(lines, f.block(&f.layout.Texts[name][i], &scope{})...)
		}
		texts[name] = strings.Join(lines, "\n")
	}
	return texts
}

// statements returns every line that has a name, as read, with that name and the list it came from. An item that two
// kinds select stands in before twice, once under each name, and counts only for the kind that gave it its name.
func (f *filler) statements(isBefore bool) (all []map[string]any, byName map[string]*statement) {
	all, byName = []map[string]any{}, make(map[string]*statement)
	for i := range f.layout.Statements {
		kind := &f.layout.Statements[i]
		for _, one := range f.path(kind.Of, &scope{}) {
			name := f.line(kind.Name, &scope{current: one})
			if isBefore && f.field(one, "name") != name {
				continue
			}
			item := make(map[string]any)
			fields, _ := one.(map[string]any)
			maps.Copy(item, fields)
			item["name"], item["list"] = name, f.listOf(kind.Of)
			all = append(all, item)
			if byName[name] == nil {
				byName[name] = &statement{kind: kind, item: item}
			}
			byName[name].shown = append(byName[name].shown, f.values(one, kind.ChangedBy))
		}
	}
	for _, named := range byName {
		slices.Sort(named.shown)
	}
	return all, byName
}

// cutTexts prints the texts the touched statements send, from the items they name; a text no statement sends is empty.
func (f *filler) cutTexts(touched []*statement) map[string]string {
	isSent := make(map[string]bool)
	kept := make(map[string][]any)
	for _, one := range touched {
		send := one.kind.OnUpdate
		isSent[send.Send] = true
		if send.Only != "" {
			name := f.listOf(send.Only)
			kept[name] = append(kept[name], f.path(send.Only, &scope{current: one.item})...)
		}
	}
	cut := filler{layout: f.layout, data: maps.Clone(f.data), err: f.err}
	for name, items := range kept {
		cut.data[name] = slices.DeleteFunc(slices.Clone(f.list(f.data[name], name)), func(item any) bool {
			return !slices.ContainsFunc(items, func(one any) bool { return same(one, item) })
		})
	}
	texts := cut.texts()
	for name := range texts {
		if !isSent[name] {
			texts[name] = ""
		}
	}
	f.err = cut.err
	return texts
}

// block prints a line, and the blocks under it, for every item.
func (f *filler) block(b *block, outer *scope) []string {
	var lines []string
	seen := make(map[string]bool)
	for _, item := range f.path(b.Each, outer) {
		inner := &scope{items: maps.Clone(outer.items), current: item, slots: f.layout.Parts[b.Slots]}
		if inner.items == nil {
			inner.items = make(map[string]any)
		}
		inner.items[b.As] = item
		if !f.holds(b.Where, inner) {
			continue
		}
		if b.OncePer != nil {
			key := f.values(item, b.OncePer)
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		lines = append(lines, f.line(b.Line, inner))
		for i := range b.Blocks {
			lines = append(lines, f.block(&b.Blocks[i], inner)...)
		}
	}
	return lines
}

var (
	slotPattern  = regexp.MustCompile(`\{([^{}]+)\}`)
	breakPattern = regexp.MustCompile(`[\s\p{Z}]*[\r\n]+[\s\p{Z}]*`)
)

// line fills the slots of a text, {name} or {name|words for an empty value}.
func (f *filler) line(text string, in *scope) string {
	return slotPattern.ReplaceAllStringFunc(text, func(slot string) string {
		name, words, hasWords := strings.Cut(slot[1:len(slot)-1], "|")
		value := f.value(name, in)
		if hasWords && isEmpty(value) {
			return words
		}
		return breakPattern.ReplaceAllString(textOf(value), " ")
	})
}

// value reads a slot of a part, a field of a named item (dots go deeper), or a field of the current item.
func (f *filler) value(name string, in *scope) any {
	for _, one := range in.slots[name] {
		if f.holds(one.When, in) {
			return f.line(one.Text, in)
		}
	}
	if in.slots[name] != nil {
		f.fail("%s: no choice holds", name)
		return ""
	}
	first, rest, isDeeper := strings.Cut(name, ".")
	value, ok := in.items[first]
	if !ok {
		value = f.field(in.current, first)
	}
	for isDeeper {
		first, rest, isDeeper = strings.Cut(rest, ".")
		value = f.field(value, first)
	}
	return value
}

// path returns the items a path finds. It starts at a set, a named item or a list of the data.
func (f *filler) path(path string, in *scope) []any {
	hops, err := parsePath(path)
	if err != nil {
		f.fail("%w", err)
		return nil
	}
	var value any
	first := hops[0].field
	if set, ok := f.layout.Sets[first]; ok {
		value = f.path(set, in)
	} else if value, ok = in.items[first]; !ok {
		value = f.field(f.data, first)
	}
	for _, h := range hops[1:] {
		if h.field != "" {
			value = f.field(value, h.field)
			continue
		}
		pairs, err := filterPairs(h.filter)
		if err != nil {
			f.fail("%s: %w", path, err)
		}
		value = slices.DeleteFunc(slices.Clone(f.list(value, path)), func(item any) bool {
			return slices.ContainsFunc(pairs, func(pair [2]string) bool { return !f.isMatch(f.field(item, pair[0]), pair[1], in) })
		})
	}
	return f.list(value, path)
}

func (f *filler) isMatch(value any, want string, in *scope) bool {
	switch {
	case want == wordEmpty || want == wordNotEmpty:
		return isEmpty(value) == (want == wordEmpty)
	case strings.HasPrefix(want, "{") && strings.HasSuffix(want, "}"):
		return same(value, f.value(want[1:len(want)-1], in))
	default:
		return textOf(value) == want
	}
}

func (f *filler) holds(tests map[string]any, in *scope) bool {
	for _, name := range slices.Sorted(maps.Keys(tests)) {
		isPassed, err := false, errors.New("a test is empty, not_empty, {equals: VALUE} or has_none: PATH")
		switch test := tests[name].(type) {
		case string:
			if name == "has_none" {
				isPassed, err = len(f.path(test, in)) == 0, nil
			} else if test == wordEmpty || test == wordNotEmpty {
				isPassed, err = f.isMatch(f.field(in.current, name), test, in), nil
			}
		case map[string]any:
			if wanted, ok := test["equals"]; ok && len(test) == 1 {
				var value any
				value, err = jsonValue(wanted)
				isPassed = same(f.field(in.current, name), value)
			}
		}
		if err != nil {
			f.fail("%s: %w", name, err)
		}
		if !isPassed {
			return false
		}
	}
	return true
}
