package step

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// looseShape describes baskets; whatever is not in required may be left out.
const looseShape = `{"type":"object","additionalProperties":false,"required":["fruits"],"properties":{
  "fruits":{"type":"array","items":{"type":"string"}},
  "before":{"type":["object","null"],"additionalProperties":false,"required":["text"],"properties":{"text":{"type":"string"},"note":{"type":["string","null"]}}},
  "kind":{"type":["null","string"],"enum":["ripe","green",null]},
  "baskets":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["id"],"properties":{
    "id":{"type":"string"},"note":{"type":["string","null"]},"tags":{"type":"array","items":{"type":"string"}},"count":{"type":"integer"}}}}}}`

func TestInput_AKeyLeftOutAndANull(t *testing.T) {
	s, err := Load(t.Context(), stepFolder(t, map[string]string{"in.json": looseShape}), "new")
	if err != nil {
		t.Fatal(err)
	}
	for input, want := range map[string]string{
		`{"fruits":[]}`: "",
		`{"fruits":[],"before":null,"kind":null}`:            "",
		`{"fruits":[],"before":{"text":"x","note":null}}`:    "",
		`{"fruits":[],"kind":"ripe","baskets":[{"id":"a"}]}`: "",
		`{"before":null}`:                                           "`fruits` is missing",
		`{"fruits":null}`:                                           "$.fruits: null is not of type array",
		`{"fruits":[],"before":{"note":"x"}}`:                       "$.before: `text` is missing",
		`{"fruits":[],"kind":"rotten"}`:                             `"rotten" is not one of ["ripe","green"]`,
		`{"fruits":[],"baskets":[{"id":"a","count":null}]}`:         "count: null is not of type integer",
		`{"fruits":[],"later":1}`:                                   "`later` is not in the description",
		`{"fruits":[],"baskets":[{"id":"a","tags":["x"],"no":[]}]}`: "`no` is not in the description",
	} {
		if err := s.CheckInput([]byte(input)); (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", input, want, err)
		}
	}
}

func TestInput_WhatADescriptionMayNotSay(t *testing.T) {
	for name, tt := range map[string]struct{ old, changed, want string }{
		"no required":            {`"required":["fruits"],`, "", "$: required must be there"},
		"required that is null":  {`["fruits"]`, "null", "$: required must be there"},
		"a key nobody describes": {`["fruits"]`, `["fruits","nuts"]`, "name properties alone"},
		"a key twice":            {`["fruits"]`, `["fruits","fruits"]`, "each once"},
		"null at the top":        {`{"type":"object"`, `{"type":["object","null"]`, "the top must be an object"},
		"null alone":             {`["string","null"]`, `["null","null"]`, `type "null"`},
		"two types":              {`["string","null"]`, `["string","integer"]`, "in.json"},
		"an enum without null":   {`"green",null]`, `"green"]`, "enum must list"},
		"null in an enum alone":  {`"type":["null","string"]`, `"type":"string"`, "enum must list"},
	} {
		if !strings.Contains(looseShape, tt.old) {
			t.Fatalf("%s: the description should hold %q", name, tt.old)
		}
		changed := map[string]string{"in.json": strings.Replace(looseShape, tt.old, tt.changed, 1)}
		if _, err := Load(t.Context(), stepFolder(t, changed), "new"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
}

func TestAnswer_StaysStrict(t *testing.T) {
	for name, tt := range map[string]struct{ out, want string }{
		"a key that may be left out": {strings.Replace(looseShape, `"type":["object","null"]`, `"type":"object"`, 1), "required must name every property once"},
		"a null":                     {strings.Replace(testShape, `"type":"string"`, `"type":["string","null"]`, 1), "$.fruits[]: the description of an answer may not allow null"},
		"a null in an enum":          {strings.Replace(testShape, `"type":"string"`, `"type":["string","null"],"enum":["a",null]`, 1), "may not allow null"},
	} {
		if _, err := Load(t.Context(), stepFolder(t, map[string]string{"in.json": looseShape, "out.json": tt.out}), "new"); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tt.want, err)
		}
	}
}

func TestCheck_WhatAnInputLeavesOutIsFoundByNoPath(t *testing.T) {
	const without = `{"fruits":["fig"]}`
	const nulls = `{"fruits":["fig"],"before":null,"kind":null,"baskets":[{"id":"a","note":null},{"id":"fig"}]}`
	const whole = `{"fruits":["fig"],"before":{"text":"fig","note":"null"},"kind":"ripe","baskets":[{"id":"a","note":"fig","tags":["fig"],"count":2}]}`
	for row, fails := range map[string]map[string]bool{
		"count: input.before, is: 1":                                                                         {without: true, nulls: true},
		"count: input.before.note, is: 1":                                                                    {without: true, nulls: true},
		"count: 'input.baskets[note=null]', is: 0":                                                           {},
		"count: 'input.baskets[note=empty]', is: 2":                                                          {without: true, whole: true},
		"count: 'input.baskets[count=2]', is: 1":                                                             {without: true, nulls: true},
		"count: 'input.baskets[].tags[]', is: 1":                                                             {without: true, nulls: true},
		"each: 'fruits[]', must: {in: input.before.text}":                                                    {without: true, nulls: true},
		"each: 'input.baskets[]', must: {note: {contains: fig}}":                                             {nulls: true},
		"each: 'input.baskets[]', must: {tags: {lacks: fig}}":                                                {whole: true},
		"each: 'input.baskets[]', must: {note: {in: 'fruits[]'}}":                                            {nulls: true},
		"count: 'input.baskets[]', per: note, is: {max: 1}":                                                  {nulls: true},
		"each: 'input.baskets[]', must: {note: not_empty}":                                                   {nulls: true},
		"count: 'input.baskets[]', where: {id: {in: 'item.tags[]'}}, is: 0":                                  {},
		"each: 'input.baskets[]', must: {tags: empty}":                                                       {whole: true},
		"count: 'input.baskets[]', where: {note: {in: 'item.note'}}, is: 0":                                  {whole: true},
		"count: 'input.baskets[]', where: {note: {equals: 'null'}}, is: 0":                                   {},
		"each: 'input.baskets[]', must: {tags: {contains_any: [fig, apple]}}":                                {nulls: true},
		"each: 'input.baskets[]', must: {find_quote: {first_words: note, last_words: note, in: 'fruits[]'}}": {nulls: true},
	} {
		settings := testStep + "  - {name: tested, on_fail: record, " + row + "}\n"
		s, err := Load(t.Context(), stepFolder(t, map[string]string{"in.json": looseShape, "step.yaml": settings}), "new")
		if err != nil {
			t.Errorf("%s: %v", row, err)
			continue
		}
		for _, input := range []string{without, nulls, whole} {
			judged, err := s.Judge(t.Context(), []byte(input), `{"fruits":["fig"]}`)
			if err != nil || (len(judged.Recorded) > 0) != fails[input] {
				t.Errorf("%s on %s: want a fault: %v, got %+v, %v", row, input, fails[input], judged, err)
			}
		}
	}
}

func TestRetryTexts_OfAnInputThatLeavesOutEverything(t *testing.T) {
	loose := strings.Replace(testShape, `"required":["fruits"]`, `"required":[]`, 1)
	settings := strings.Replace(testStep, "input: in.json}", "input: loose.json}", 1)
	s, err := Load(t.Context(), stepFolder(t, map[string]string{"loose.json": loose, "step.yaml": settings}), "new")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CheckInput([]byte(`{ }`)); err != nil {
		t.Fatal(err)
	}
	if _, text := s.RetryTexts([]byte(`{ }`), []string{"x"}, `{}`); text != `{"faults_in_last_answer":["x"],"last_answer":{}}` {
		t.Errorf("got %s", text)
	}
}

const (
	oldNote   = "\"unread\": {\n      \"type\": \"boolean\"\n     }\n    },\n    \"required\": [\n     \"bed\",\n     \"text\",\n     \"unread\"\n    ]"
	looseNote = "\"unread\": {\n      \"type\": [\"boolean\", \"null\"]\n     }\n    },\n    \"required\": [\n     \"bed\",\n     \"text\"\n    ]"
)

func TestRecord_AKeyLeftOutAndANull(t *testing.T) {
	dir := changedProject(t, "garden/records.json", oldNote, looseNote)
	c, err := LoadChain(t.Context(), dir, "garden")
	if err != nil {
		t.Fatal(err)
	}
	for note, want := range map[string]string{
		`{"bed":1,"text":"x"}`:                 "",
		`{"bed":1,"text":"x","unread":null}`:   "",
		`{"bed":null,"text":"x"}`:              "notes[0].bed: null is not of type integer",
		`{"bed":1,"unread":true}`:              "notes[0]: `text` is missing",
		`{"bed":1,"text":"x","unread":"true"}`: "notes[0].unread: ",
	} {
		var given records
		if err := json.Unmarshal([]byte(strings.Replace(taken, `"notes":[]`, `"notes":[`+note+`]`, 1)), &given); err != nil {
			t.Fatal(err)
		}
		if err := c.check(given); (err == nil) != (want == "") || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", note, want, err)
		}
	}

	dir = changedProject(t, "garden/records.json", "  \"last_sheet\",\n  \"advice\"\n", "  \"last_sheet\"\n")
	if _, err := LoadChain(t.Context(), dir, "garden"); err == nil || !strings.Contains(err.Error(), "required must name every record") {
		t.Errorf("a record left out of required: got %v", err)
	}
}

func TestShape_TrimKeepsWhatMayBeLeftOut(t *testing.T) {
	s, err := loadShape(filepath.Join(stepFolder(t, map[string]string{"in.json": looseShape}), "in.json"))
	if err != nil {
		t.Fatal(err)
	}
	for given, want := range map[string]string{
		`{"x":1,"kind":null,"before":null,"fruits":["fig"]}`:          `{"fruits":["fig"],"before":null,"kind":null}`,
		`{"baskets":[{"tags":[],"x":1,"count":3,"id":"a"}]}`:          `{"baskets":[{"id":"a","count":3,"tags":[]}]}`,
		`{"before":{"note":null,"text":"x"},"fruits":[],"kind":"ok"}`: `{"fruits":[],"before":{"text":"x","note":null},"kind":"ok"}`,
	} {
		if got := s.trim(json.RawMessage(given)); string(got) != want {
			t.Errorf("%s: want %s, got %s", given, want, got)
		}
	}
}

func TestShape_FitsIntoOneThatAllowsAsMuch(t *testing.T) {
	strict := strings.Replace(looseShape, `"required":["fruits"]`, `"required":["fruits","kind"]`, 1)
	noNull := strings.Replace(looseShape, `["string","null"]`, `"string"`, 1)
	dir := stepFolder(t, map[string]string{"in.json": looseShape, "strict.json": strict, "no-null.json": noNull, "fewer.json": testShape})
	shapes := make(map[string]*shape)
	for _, name := range []string{"in.json", "strict.json", "no-null.json", "fewer.json"} {
		var err error
		if shapes[name], err = loadShape(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct{ from, into, want string }{
		{"in.json", "in.json", ""},
		{"strict.json", "in.json", ""},
		{"no-null.json", "in.json", ""},
		{"fewer.json", "in.json", ""},
		{"in.json", "strict.json", `x: "kind" may be left out`},
		{"in.json", "no-null.json", "x.before.note may be null"},
		{"in.json", "fewer.json", `x: "baskets" is not asked for`},
	} {
		if err := shapes[tt.from].fitsInto(shapes[tt.into], "x"); (err == nil) != (tt.want == "") || (err != nil && err.Error() != tt.want) {
			t.Errorf("%s into %s: want %q, got %v", tt.from, tt.into, tt.want, err)
		}
	}
}

func TestDifference_AKeyThatIsNotThereIsNoNull(t *testing.T) {
	for _, tt := range []struct{ made, want, said string }{
		{`{"a":null}`, `{}`, `after.a is null, not "not there"`},
		{`{}`, `{"a":null}`, `after.a is "not there", not null`},
		{`{"a":null}`, `{"a":null}`, ""},
	} {
		err := difference([]byte(tt.made), []byte(tt.want), "after")
		if (err == nil) != (tt.said == "") || (err != nil && err.Error() != tt.said) {
			t.Errorf("%s against %s: want %q, got %v", tt.made, tt.want, tt.said, err)
		}
	}
}
