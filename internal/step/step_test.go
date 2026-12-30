package step

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const testStep = `
step: weigh
reads_raw_articles: true
version: 1
tier: sorting
forms:
  new: {prompt: [rules.md, new.md], input: in.json}
  update: {prompt: [rules.md], input: in.json}
answer: out.json
retry: {text: retry.md, times: 1}
checks:
  - {name: the fruit was given, on_fail: retry, each: 'fruits[]', must: {in: 'input.fruits[]'}}
  - {name: two at most, on_fail: record, count: 'fruits[]', is: {max: 2}}
  - {name: no plum, on_fail: record, each: 'fruits[]', must: {lacks: plum}}
  - {name: one at least, on_fail: retry, form: update, count: 'fruits[]', is: {min: 1}}
`

const testShape = `{"type":"object","properties":{"fruits":{"type":"array","items":{"type":"string"}}},"required":["fruits"],"additionalProperties":false}`

// stepFolder writes a good folder with some files changed; an empty text leaves the file out.
func stepFolder(t *testing.T, changed map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "weigh")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"step.yaml": testStep, "rules.md": "Rules.\n\n", "new.md": "First time.\n", "retry.md": "Again.\n",
		"in.json": testShape, "out.json": testShape,
	}
	for name, text := range changed {
		files[name] = text
	}
	for name, text := range files {
		if text == "" {
			continue
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func loadStep(t *testing.T, form string) *Step {
	t.Helper()
	s, err := Load(t.Context(), stepFolder(t, nil), form)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLoad_RefusesAFaultInTheFolder(t *testing.T) {
	in := func(old, changed string) map[string]string {
		return map[string]string{"step.yaml": strings.Replace(testStep, old, changed, 1)}
	}
	out := func(old, changed string) map[string]string {
		return map[string]string{"out.json": strings.Replace(testShape, old, changed, 1)}
	}
	for name, tt := range map[string]struct {
		changed map[string]string
		want    string
	}{
		"no settings":              {map[string]string{"step.yaml": ""}, "step.yaml"},
		"misspelt key":             {in("checks:", "cheks:"), "cheks"},
		"unknown key":              {in("tier: sorting", "tier: sorting\nsome_rule: true"), "some_rule"},
		"a seal in the settings":   {in("version: 1", "version: 1\nsealed: {version: 1}"), "sealed"},
		"a name that is no text":   {in("step: weigh", "step: [weigh]"), "step.yaml"},
		"another folder's name":    {in("step: weigh", "step: count"), `step is "count", not the name of its folder, "weigh"`},
		"a key nobody reads":       {in("version: 1", "version: 1\nstage: 1-fruit"), "stage"},
		"no tier":                  {in("tier: sorting", ""), "tier is missing"},
		"no times":                 {in(", times: 1", ""), "retry.times is missing"},
		"no name of a retry text":  {in("text: retry.md, ", ""), "retry.text is missing"},
		"no file of words":         {in("checks:", "sealed_with: [words.md]\nchecks:"), "step.yaml: sealed_with: open "},
		"a text never sent":        {in("times: 1", "times: 0"), "step.yaml: retry.text is never sent at retry.times 0: take retry.text out"},
		"times below zero":         {in("times: 1", "times: -1"), "retry.times is -1"},
		"unknown key in retry":     {in("times: 1", "times: 1, pause: 3"), "pause"},
		"no file of a form":        {map[string]string{"new.md": ""}, "new.md"},
		"no retry text":            {map[string]string{"retry.md": ""}, "retry.md"},
		"check without a name":     {in("name: no plum, ", ""), "check 3 has no name"},
		"an empty check":           {in("checks:\n", "checks:\n  -\n"), "line 12: an item of a list is empty"},
		"unknown on_fail":          {in("no plum, on_fail: record", "no plum, on_fail: ignore"), `"no plum": on_fail`},
		"check of an unknown form": {in("form: update", "form: updated"), `no form "updated"`},
		"check on an unknown key":  {in("count: 'fruits[]', is: {max", "count: 'fruit[]', is: {max"), `"two at most"`},

		"another word":          {out(`"type":"string"`, `"type":"string","pattern":"a"`), `"pattern"`},
		"a word in capitals":    {out(`"items"`, `"Items"`), `"Items"`},
		"a word of other types": {out(`"type":"string"`, `"type":"integer","enum":["1"]`), `"enum" may not be used with type integer`},
		"nullable":              {out(`"type":"string"`, `"type":["string","null"]`), "out.json"},
		"null":                  {out(`"type":"string"`, `"type":"null"`), `type "null"`},
		"a list without items":  {out(`,"items":{"type":"string"}`, ""), "$.fruits[] is not described"},
		"extra keys allowed":    {out("false", "true"), "additionalProperties"},
		"an optional key":       {out(`"required":["fruits"]`, `"required":[]`), "required must name every property"},
		"no properties":         {map[string]string{"out.json": `{"type":"object","properties":{},"required":[],"additionalProperties":false}`}, "no properties"},
		"a list at the top":     {map[string]string{"out.json": `{"type":"array","items":{"type":"string"}}`}, "the top must be an object"},
		"no values":             {out(`"type":"string"`, `"type":"string","enum":[]`), "enum must list"},
		"values that are null":  {out(`"type":"string"`, `"type":"string","enum":null`), "enum must list"},
		"a null among values":   {out(`"type":"string"`, `"type":"string","enum":["a",null]`), "enum must list"},
		"a null description":    {out(`"type":"string"`, `"type":"string","description":null`), "description must be"},
		"values alike":          {out(`"type":"string"`, `"type":"string","enum":["a","A"]`), "capitals"},
		"a key named thinking":  {map[string]string{"out.json": strings.ReplaceAll(testShape, `"fruits"`, `"thinking"`)}, `"thinking"`},
		"a key named item":      {map[string]string{"out.json": strings.ReplaceAll(testShape, `"fruits"`, `"item"`)}, `"item" is the item of a check`},
	} {
		if _, err := Load(t.Context(), stepFolder(t, tt.changed), "new"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
	if _, err := Load(t.Context(), stepFolder(t, nil), "old"); err == nil || !strings.Contains(err.Error(), "new, update") {
		t.Errorf("an unknown form should be refused with the forms there are, got %v", err)
	}
}

func TestLoad_TenLevels(t *testing.T) {
	for levels, want := range map[int]string{10: "", 11: "deeper than 10"} {
		lists := levels - 3 // beside the top, the list of fruits and the text
		deep := strings.Repeat(`{"type":"array","items":`, lists) + `{"type":"string"}` + strings.Repeat("}", lists)
		changed := map[string]string{"in.json": strings.Replace(testShape, `{"type":"string"}`, deep, 1)}
		if _, err := Load(t.Context(), stepFolder(t, changed), "new"); (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%d levels: want %q, got %v", levels, want, err)
		}
	}
}

func TestLoad_NamesOfInputKeys(t *testing.T) {
	for name, isFine := range map[string]bool{
		"thinking": true, "reasoning": true, "trace": true, "faults_in_last_answer": false, "last_answer": false,
	} {
		changed := map[string]string{
			"in.json":   strings.ReplaceAll(testShape, `"fruits"`, `"`+name+`"`),
			"step.yaml": strings.ReplaceAll(testStep, "input.fruits", "input."+name),
		}
		if _, err := Load(t.Context(), stepFolder(t, changed), "new"); isFine != (err == nil) || (err != nil && !strings.Contains(err.Error(), name)) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestCheckInput(t *testing.T) {
	s := loadStep(t, "new")
	for input, want := range map[string]string{
		`{"fruits":["fig"]}`:                       "",
		`{"fruits":"fig"}`:                         `$.fruits: "fig" is not of type array`,
		`{"fruits":[],"last_answer":"x"}`:          "`last_answer` is not in the description",
		`{"fruits":[],"faults_in_last_answer":[]}`: "`faults_in_last_answer` is not in the description",
		`null`: "not of type object",
	} {
		err := s.CheckInput(json.RawMessage(input))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", input, want, err)
		}
	}
}

func TestTexts(t *testing.T) {
	s := loadStep(t, "new")
	input := json.RawMessage(`{ "fruits": ["fig <b>", "груша"] }`)
	prompt, text := s.Texts(input)
	if prompt != "Rules.\n\nFirst time." || text != `{"fruits":["fig <b>","груша"]}` {
		t.Errorf("got %q and %q", prompt, text)
	}

	for last, want := range map[string]string{
		`{ "fruits": [] }`: `{"fruits":[]}`,
		`I think "fig" <`:  `"I think \"fig\" <"`,
	} {
		prompt, text = s.RetryTexts(input, []string{"no plum"}, last)
		if prompt != "Rules.\n\nFirst time.\n\nAgain." ||
			text != `{"fruits":["fig <b>","груша"],"faults_in_last_answer":["no plum"],"last_answer":`+want+`}` {
			t.Errorf("got %q and %q", prompt, text)
		}
	}
}

func TestJudge(t *testing.T) {
	input := json.RawMessage(`{"fruits":["fig","plum","pear"]}`)
	for _, tt := range []struct {
		form, answer string
		faults       []string
		recorded     []RecordedFault
	}{
		{"new", `{"fruits":["fig"]}`, nil, []RecordedFault{}},
		{"new", `{"fruits":["plum","fig","plum"]}`, nil, []RecordedFault{{Check: "two at most", Items: 1}, {Check: "no plum", Items: 2}}},
		{"new", `{"fruits":["plum","kiwi"]}`, []string{"the fruit was given"}, nil},
		{"new", `{"fruits":[]}`, nil, []RecordedFault{}},
		{"update", `{"fruits":[]}`, []string{"one at least"}, nil},
		{"new", `{"fruits":["fig"]`, []string{"the answer was not readable JSON"}, nil},
		{"new", `{"fruits":["fig",1],"more":true}`, []string{
			"the answer did not have the agreed shape: $.fruits[1]: 1 is not of type string",
			"the answer did not have the agreed shape: $: `more` is not in the description",
		}, nil},
		{"new", `{}`, []string{"the answer did not have the agreed shape: $: `fruits` is missing"}, nil},
	} {
		got, err := loadStep(t, tt.form).Judge(t.Context(), input, tt.answer)
		if err != nil || !slices.Equal(got.Faults, tt.faults) || !reflect.DeepEqual(got.Recorded, tt.recorded) {
			t.Errorf("%s %s: got %+v, %v", tt.form, tt.answer, got, err)
		}
	}
}

const (
	quoteEnds  = `{"type":"object","additionalProperties":false,"required":["first","last"],"properties":{"first":{"type":"string"},"last":{"type":"string"}}}`
	quoteShape = `{"type":"object","additionalProperties":false,"required":["top","more"],"properties":{"top":` + quoteEnds + `,"more":{"type":"array","items":` + quoteEnds + `}}}`
	quoteInput = `{"ends":{"first":"","last":""},"text":"He said: “It’s <b>an ÖLD</b> lamp”, twice. Старая — «Ёлка»."}`
)

// judgeQuote runs one find_quote check on the paths of each, with a space between them, that writes into the field sentence.
func judgeQuote(t *testing.T, each, answer string) Judged {
	t.Helper()
	s, err := Load(t.Context(), quoteFolder(t, each, "sentence"), "new")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Judge(t.Context(), json.RawMessage(quoteInput), answer)
	if err != nil || got.Faults != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	return got
}

func quoteFolder(t *testing.T, each, field string) string {
	t.Helper()
	head, _, _ := strings.Cut(testStep, "checks:")
	return stepFolder(t, map[string]string{
		"step.yaml": head + "checks:\n  - {name: the words are there, on_fail: record, each: ['" + strings.ReplaceAll(each, " ", "', '") +
			"'], must: {find_quote: {first_words: first, last_words: last, in: input.text}}, write_into: " + field + "}\n",
		"in.json":  `{"type":"object","additionalProperties":false,"required":["ends","text"],"properties":{"ends":` + quoteEnds + `,"text":{"type":"string"}}}`,
		"out.json": quoteShape,
	})
}

func TestWriteInto_FoundInTheTextsOwnCharacters(t *testing.T) {
	for _, tt := range []struct{ first, last, want string }{
		{"it's an", "öld lamp", "It’s <b>an ÖLD</b> lamp"},
		{"an öld lamp", "LAMP", "an ÖLD</b> lamp"},
		{"said it's", "it's an", "said: “It’s <b>an"},
		{"СТАРАЯ", "елка", "Старая — «Ёлка"},
		{"twice", "twice", "twice"},
		{"lamp twice", "", "lamp”, twice"},
	} {
		got := judgeQuote(t, "top", `{"top":{"first":"`+tt.first+`","last":"`+tt.last+`"},"more":[]}`)
		if !strings.Contains(got.Text, `"sentence":"`+tt.want+`"`) || len(got.Recorded) != 0 {
			t.Errorf("%q to %q: want %q, got %+v", tt.first, tt.last, tt.want, got)
		}
	}
}

func TestWriteInto_NeverFromInsideAWordOrToInsideOne(t *testing.T) {
	for name, tt := range map[string]struct{ text, first, last, want string }{
		"a prefixed word before the opening":           {"Unarmed police left. Armed police stayed.", "armed police", "stayed", "Armed police stayed"},
		"Cyrillic: a prefixed word before the opening": {"Неофициально источники молчат. Официально источники подтвердили.", "официально источники", "подтвердили", "Официально источники подтвердили"},
		"a longer word before the opening":             {"The lamplight fell. The lamp is old.", "the lamp", "old", "The lamp is old"},
		"a prefixed word before the closing":           {"The guard saw a disarmed man, then one armed.", "the guard", "armed", "The guard saw a disarmed man, then one armed"},
		"Cyrillic: a prefixed word before the closing": {"Он сказал, что невиновен сын, а сосед виновен.", "он сказал", "виновен", "Он сказал, что невиновен сын, а сосед виновен"},
		"the closing begins a longer word":             {"The guard was disarmed.", "the guard", "dis", ""},
		"the closing inside a word of the opening":     {"The guard was disarmed.", "guard was disarmed", "disarm", ""},
		"an opening that only a longer word holds":     {"Неофициально источники молчат.", "официально источники", "молчат", ""},
		"a hyphen before the opening":                  {"The vice-president left. President Orr stayed.", "president", "stayed", "President Orr stayed"},
		"Cyrillic: a hyphen before the opening":        {"Экс‑президент молчал. Президент ответил.", "президент", "ответил", "Президент ответил"},
		"a hyphen after the closing":                   {"The harbour is state-owned, says the state.", "the harbour", "state", "The harbour is state-owned, says the state"},
		"a closing at the next word":                   {"The vice-president left.", "the vice-president", "left", "The vice-president left"},
		"an opening that ends at a hyphen":             {"The vice-president left.", "the vice", "left", ""},
		"a closing that starts at a hyphen":            {"The rule applies to non-residents.", "the rule", "residents", ""},
		"a compound before the opening's word":         {"In state-owned mills, state inspectors arrived.", "state", "arrived", "state inspectors arrived"},
		"a compound before the closing's word":         {"The policy excludes non-residents, while residents qualify.", "the policy", "residents", "The policy excludes non-residents, while residents"},
		"the opening ends inside a word":               {"The harbour is state-owned.", "harbour is state", "is", ""},
		"compounds given whole, one with a space":      {"State-owned mills pay non-residents.", "state-owned", "non residents", "State-owned mills pay non-residents"},
		"Russian: a stress mark in the opening":        {"Сгорела бо\u0301льшая часть склада.", "большая часть", "склада", "бо\u0301льшая часть склада"},
		"Ukrainian: a stress mark in the opening":      {"Пожежу загасили пі\u0301сля полудня.", "після полудня", "", "пі\u0301сля полудня"},
		"a stress mark on the last letter":             {"Склад открыт уже\u0301.", "склад", "уже", "Склад открыт уже\u0301"},
		"a stress mark in the words looked for":        {"Сгорела большая часть склада.", "бо\u0301льшая", "склада", "большая часть склада"},
		"a soft hyphen is not the start of a word":     {"Не\u00adофициально источники молчат.", "официально источники", "молчат", ""},
		"a soft hyphen in the opening":                 {"Не\u00adофициально источники молчат.", "неофициально источники", "молчат", "Не\u00adофициально источники молчат"},
		"one word with two apostrophes: its end":       {"Стежка через між’яр’я до річки.", "я до", "річки", ""},
		"one word with two apostrophes: its start":     {"Стежка через між’яр’я до річки.", "стежка", "між'яр", ""},
		"one word with two apostrophes: whole":         {"Стежка через між’яр’я до річки.", "стежка", "між'яр'я", "Стежка через між’яр’я"},
		"Hindi: words that differ in a vowel mark":     {"उसने कहा कि पानी की कमी है।", "उसने कहा", "की", "उसने कहा कि पानी की"},
	} {
		s, err := Load(t.Context(), quoteFolder(t, "top", "sentence"), "new")
		if err != nil {
			t.Fatal(err)
		}
		input := encode(map[string]any{"ends": map[string]string{"first": "", "last": ""}, "text": tt.text})
		answer := encode(map[string]any{"top": map[string]string{"first": tt.first, "last": tt.last}, "more": []any{}})
		got, err := s.Judge(t.Context(), input, string(answer))
		if err != nil || !strings.Contains(got.Text, `"sentence":"`+tt.want+`"`) || (len(got.Recorded) == 0) != (tt.want != "") {
			t.Errorf("%s: want %q, got %+v, %v", name, tt.want, got, err)
		}
	}
}

func TestWriteInto_EachItemOfAList(t *testing.T) {
	got := judgeQuote(t, "more[]", `{"top":{"first":"","last":""},"more":[{"first":"he","last":"said"},{"first":"she","last":"said"}]}`)
	want := `{"more":[{"first":"he","last":"said","sentence":"He said"},{"first":"she","last":"said","sentence":""}],"top":{"first":"","last":""}}`
	if got.Text != want || !reflect.DeepEqual(got.Recorded, []RecordedFault{{Check: "the words are there", Items: 1}}) {
		t.Errorf("got %+v, want %s", got, want)
	}
}

func TestWriteInto_EveryPathOfEach(t *testing.T) {
	got := judgeQuote(t, "top more[]", `{"top":{"first":"an","last":"lamp"},"more":[{"first":"he","last":"said"},{"first":"she","last":"said"}]}`)
	want := `{"more":[{"first":"he","last":"said","sentence":"He said"},{"first":"she","last":"said","sentence":""}],"top":{"first":"an","last":"lamp","sentence":"an ÖLD</b> lamp"}}`
	if got.Text != want || !reflect.DeepEqual(got.Recorded, []RecordedFault{{Check: "the words are there", Items: 1}}) {
		t.Errorf("got %+v, want %s", got, want)
	}
}

func TestWriteInto_Refused(t *testing.T) {
	for name, tt := range map[string]struct{ each, field, want string }{
		"a field output.json declares": {"top", "last", `description has "last" in top`},
		"one it declares in a list":    {"more[]", "first", `description has "first" in more[]`},
		"a path":                       {"top", "a.b", "name of one new field"},
		"an item of the input":         {"input.ends", "sentence", "input.ends is of the input"},
		"a second path of the input":   {"top input.ends", "sentence", "input.ends is of the input"},
	} {
		if _, err := Load(t.Context(), quoteFolder(t, tt.each, tt.field), "new"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
	const quote = "find_quote: {first_words: a, last_words: b, in: input.fruits}"
	for row, want := range map[string]string{
		"each: 'fruits[]', must: {lacks: plum}":             "find_quote as the only test",
		"each: 'fruits[]', must: {" + quote + ", a: empty}": "find_quote as the only test",
		"count: 'fruits[]', is: 1":                          "find_quote as the only test",
	} {
		changed := strings.Replace(testStep, "each: 'fruits[]', must: {lacks: plum}", row+", write_into: x", 1)
		if _, err := Load(t.Context(), stepFolder(t, map[string]string{"step.yaml": changed}), "new"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error with %q, got %v", row, want, err)
		}
	}
}

func TestShape_Faults(t *testing.T) {
	var s *shape
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{"n":{"type":"integer"},"x":{"type":"number"},"k":{"type":"string","enum":["a","b"]},"f":{"type":"boolean"}}}`), &s); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]int{
		`{"n":1,"x":1.5,"k":"a","f":true}`: 0,
		`{"n":1.5}`:                        1,
		`{"n":true}`:                       1,
		`{"x":2,"k":"A"}`:                  1,
		`{"f":0,"k":null}`:                 2,
	} {
		value, err := decode([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if got := s.faults(value, "$"); len(got) != want {
			t.Errorf("%s: want %d faults, got %q", text, want, got)
		}
	}
}

func TestLoad_AnEmptyLinkedFolderSaysWhatToDo(t *testing.T) {
	dir := stepFolder(t, map[string]string{"step.yaml": strings.Replace(testStep, "rules.md", "linked/texts/rules.md", 1)})
	linked := filepath.Join(dir, "linked")
	if _, err := Load(t.Context(), dir, "new"); err == nil || strings.Contains(err.Error(), "submodule") {
		t.Errorf("a folder that is not there: got %v", err)
	}
	if err := os.Mkdir(linked, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(t.Context(), dir, "new"); err == nil || !strings.Contains(err.Error(), "the folder "+linked+" is empty; if it is linked to another repository, fetch it with: git submodule update --init") {
		t.Errorf("an empty folder: got %v", err)
	}
}

func TestPointers(t *testing.T) {
	const list, text = `{"type":"array","items":{"$ref":"more.json#/kinds/text"}}`, `{"type":"string"}`
	refTo := func(ref string) string { return strings.Replace(testShape, `{"type":"string"}`, ref, 1) }
	for name, tt := range map[string]struct{ file, shape, more, want string }{
		"a block":                {"in.json", refTo(`{"$ref":"out.json#/properties/fruits/items"}`), "", ""},
		"a block with a pointer": {"in.json", strings.Replace(testShape, `{"type":"array","items":{"type":"string"}}`, `{"$ref":"more.json#/kinds/list"}`, 1), `{"kinds":{"list":` + list + `,"text":` + text + `}}`, ""},
		"out of the folder":      {"in.json", refTo(`{"$ref":"../other/out.json#/properties/fruits"}`), "", `in.json: $ref "../other/out.json#/properties/fruits": "../other/out.json" is no path of a project file: it leads out of `},
		"a missing file":         {"in.json", refTo(`{"$ref":"none.json#/properties/fruits"}`), "", `in.json: $ref "none.json#/properties/fruits": open `},
		"a missing block":        {"in.json", refTo(`{"$ref":"out.json#/properties/nuts"}`), "", `in.json: $ref "out.json#/properties/nuts": `},
		"no block":               {"in.json", refTo(`{"$ref":"out.json"}`), "", "it must name a block of another file"},
		"a word beside it":       {"in.json", refTo(`{"$ref":"out.json#/properties/fruits/items","description":"x"}`), "", "no other word may stand beside it"},
		"a circle":               {"in.json", refTo(`{"$ref":"more.json#/a"}`), `{"a":{"$ref":"more.json#/b"},"b":{"type":"array","items":{"$ref":"more.json#/a"}}}`, `more.json: $ref "more.json#/a": it leads in a circle`},
		"in the answer's":        {"out.json", refTo(`{"$ref":"in.json#/properties/fruits/items"}`), "", "out.json: $ref may not be used here: the description of an answer is sent to a model whole"},
	} {
		s, err := Load(t.Context(), stepFolder(t, map[string]string{tt.file: tt.shape, "more.json": tt.more}), "new")
		if tt.want != "" {
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
			}
			continue
		}
		if err != nil || s.CheckInput([]byte(`{"fruits":["fig"]}`)) != nil || s.CheckInput([]byte(`{"fruits":[1]}`)) == nil {
			t.Errorf("%s: the block should hold as if it stood there, got %v", name, err)
		}
	}
}

func TestPointers_StayInTheProject(t *testing.T) {
	const advice = `"advice": {
   "type": "string"
  }`
	for name, tt := range map[string]struct{ file, old, ref, workflow, want string }{
		"another workflow's file": {"afterwards/3-second-look/look/input.json", advice, "garden/2-advice/advise/output.json#/properties/advice", "afterwards/3-second-look", ""},
		"from a group's records":  {"garden/records.json", advice, "garden/2-advice/advise/output.json#/properties/advice", "garden/2-advice", ""},
		"a prompt's to the group's": {"garden/2-advice/advise/input.json", `"sheet": {
   "type": "string"
  }`, "garden/records.json#/properties/advice", "garden/2-advice", ""},
		"out of the project": {"garden/records.json", advice, "../../out.json#/properties/advice", "garden/2-advice", `"../../out.json" is no path of a project file: it leads out of `},
		"a missing block":    {"garden/records.json", advice, "garden/2-advice/advise/output.json#/properties/none", "garden/2-advice", "has no such block"},
		"from an answer's":   {"garden/2-advice/advise/output.json", advice, "garden/records.json#/properties/advice", "garden/2-advice", "$ref may not be used here"},
	} {
		field, _, _ := strings.Cut(tt.old, ":")
		dir := changedProject(t, tt.file, tt.old, field+`: {"$ref": "`+tt.ref+`"}`)
		if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "out.json"), []byte(`{"properties":{"advice":{"type":"string"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadWorkflow(t.Context(), filepath.Join(dir, tt.workflow)); (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
}

func TestLoad_TheFilesOfAStepStayInTheProject(t *testing.T) {
	const file, rule = "garden/2-advice/advise/step.yaml", "rule: advice_is_short"
	for name, tt := range map[string]struct{ old, changed, want string }{
		"a script":                 {rule, rule + ", script: ../rules/rules.py", `check "the advice is short": a check names its function alone: take script out`},
		"an upward path":           {"[prompt.md]", "[../advise/prompt.md]", `"../advise/prompt.md" is no path of a project file: write prompt.md, the name of a file in the same folder`},
		"a longer one":             {"input: input.json", "input: ../../../shared/beds/input.json", "write shared/beds/input.json, the path from the top folder"},
		"one to the top folder":    {"checks:", "sealed_with: [../../../lineup.yaml]\nchecks:", "which only a file beside it can name"},
		"one that is rooted":       {"[prompt.md]", "[/prompt.md]", "write a path from "},
		"a file the cases rest on": {"checks:", "cases_rest_on: [../../../../out.py]\nchecks:", "cases_rest_on: \"../../../../out.py\" is no path of a project file: it leads out of "},
		"a file of words":          {"checks:", "sealed_with: [../../../../out.py]\nchecks:", "sealed_with: \"../../../../out.py\" is no path of a project file: it leads out of "},
		"a file of words, inside":  {"checks:", "sealed_with: [shared/retry.md]\nchecks:", ""},
		"a file of the project":    {"checks:", "cases_rest_on: [rules/advice.py]\nchecks:", ""},
	} {
		dir := changedProject(t, file, tt.old, tt.changed)
		if _, err := Load(t.Context(), filepath.Join(dir, "garden", "2-advice", "advise"), "only"); (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
}

func TestLoad_TheFilesOfAStepInNoProjectStayInItsFolder(t *testing.T) {
	const (
		rule   = "def is_ripe(input, answer):\n    \"\"\"The fruit is ripe.\"\"\"\n    return {'faults': ['it is green']}\n"
		byRule = testStep + "  - {name: ripe, on_fail: record, rule: is_ripe}\n"
	)
	for name, tt := range map[string]struct {
		file, text string
		recorded   int
		want       string
	}{
		"a rule":                       {"step.yaml", byRule, 1, ""},
		"the cases rest on a subfile":  {"step.yaml", testStep + "cases_rest_on: [rules/weigh.py]\n", 0, ""},
		"the cases rest on one beyond": {"step.yaml", testStep + "cases_rest_on: [../out.py]\n", 0, "cases_rest_on: \"../out.py\" is no path of a project file: it leads out of "},
		"a pointer there and back":     {"in.json", strings.Replace(testShape, `{"type":"string"}`, `{"$ref":"sub/more.json#/fruit"}`, 1), 0, ""},
	} {
		dir := stepFolder(t, map[string]string{
			tt.file: tt.text, "workflow.yaml": "rules: rules/weigh.py", "rules/weigh.py": rule, "../out.py": rule,
			"sub/more.json": `{"fruit":{"$ref":"sub/fruit.json#/items"}}`, "sub/fruit.json": `{"items":{"type":"string"}}`,
		})
		s, err := Load(t.Context(), dir, "new")
		if tt.want != "" {
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got, err := s.Judge(t.Context(), []byte(`{"fruits":["fig"]}`), `{"fruits":["fig"]}`); err != nil || len(got.Recorded) != tt.recorded {
			t.Errorf("%s: want %d recorded, got %+v, %v", name, tt.recorded, got, err)
		}
	}
}

func TestLoad_RefusesACheckOfWhatNoFormIsGiven(t *testing.T) {
	const given = "each: 'fruits[]', must: {in: 'input.fruits[]'}}"
	for name, tt := range map[string]struct{ changed, want string }{
		"another form has it":        {"each: 'fruits[]', must: {in: 'input.nuts[]'}}", ""},
		"the check's own form lacks": {"form: update, each: 'fruits[]', must: {in: 'input.nuts[]'}}", `check "the fruit was given": input.nuts[] is in the input of no form the check is for`},
		"no form has it":             {"each: 'fruits[]', must: {in: 'input.figs[]'}}", "input.figs[] is in the input of no form"},
		"no form has what it picks":  {"each: 'fruits[]', must: {in: 'input.crates[ripe=yes].fruit'}}", "input.crates[ripe=yes].fruit is in the input of no form"},
	} {
		settings := strings.Replace(testStep, "new.md], input: in.json", "new.md], input: nuts.json", 1)
		settings = strings.Replace(settings, given, tt.changed, 1)
		nuts := `{"type":"object","required":["nuts","crates"],"additionalProperties":false,"properties":{"nuts":{"type":"array","items":{"type":"string"}},` +
			`"crates":{"type":"array","items":{"type":"object","required":["fruit"],"additionalProperties":false,"properties":{"fruit":{"type":"string"}}}}}}`
		_, err := Load(t.Context(), stepFolder(t, map[string]string{"step.yaml": settings, "nuts.json": nuts}), "new")
		if (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: want %q, got %v", name, tt.want, err)
		}
	}
}
