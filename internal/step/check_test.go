package step

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const testAnswerShape = `{"type":"object","additionalProperties":false,"required":["parcels","spare"],"properties":{
  "parcels":{"type":"array","items":{"type":"object","additionalProperties":false,
    "required":["box","lid","note","size","open","tags","ends","sheet"],
    "properties":{"box":{"type":"string"},"lid":{"type":"string"},"note":{"type":"string"},"size":{"type":"integer"},
      "open":{"type":"boolean"},"tags":{"type":"array","items":{"type":"string"}},"sheet":{"type":"string"},
      "ends":{"type":"object","additionalProperties":false,"required":["first","last"],
        "properties":{"first":{"type":"string"},"last":{"type":"string"}}}}}},
  "spare":{"type":"array","items":{"type":"string"}}}}`

const testInputShape = `{"type":"object","additionalProperties":false,"required":["boxes","sheets"],"properties":{
  "boxes":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["id","lids"],
    "properties":{"id":{"type":"string"},"lids":{"type":"array","items":{"type":"string"}}}}},
  "sheets":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["ref","top","text"],
    "properties":{"ref":{"type":"string"},"top":{"type":"string"},"text":{"type":"string"}}}}}}`

const testInput = `{"boxes":[{"id":"b1","lids":["x","y"]},{"id":"b2","lids":["z"]}],
  "sheets":[{"ref":"s1","top":"The heading of its own","text":"The lamp is «old».\nIt's been <b>mended</b> twice, they say. The end. Ёлка. Старая лампа ещё горит."},
            {"ref":"s2","top":"Second","text":"Nothing here."}]}`

const testAnswer = `{"parcels":[
  {"box":"b1","lid":"x","note":"","size":2,"open":true,"tags":["Red","blue"],"ends":{"first":"The lamp","last":"old"},"sheet":"s1"},
  {"box":"b1","lid":"y","note":"a Tall one","size":1,"open":false,"tags":[],"ends":{"first":"it’s been MENDED","last":"they say"},"sheet":"s1"},
  {"box":"b2","lid":"z","note":"  ","size":1,"open":false,"tags":["blue"],"ends":{"first":"Nothing","last":""},"sheet":"s2"}],
  "spare":[]}`

func compileRow(t *testing.T, row string) (func(d data) int, error) {
	t.Helper()
	return compileRowFor(t, testAnswerShape, row)
}

func compileRowFor(t *testing.T, answerShape, row string) (func(d data) int, error) {
	t.Helper()
	c := newCompiler(nil, nil)
	for text, into := range map[string]**shape{answerShape: &c.answer, testInputShape: &c.input} {
		if err := json.Unmarshal([]byte(text), into); err != nil {
			t.Fatal(err)
		}
		if err := (*into).check("$", 1, false); err != nil {
			t.Fatal(err)
		}
	}
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(row), &raw); err != nil {
		t.Fatal(err)
	}
	return c.row(raw)
}

func testData(t *testing.T, answer string) data {
	t.Helper()
	var d data
	var err error
	if d.answer, err = decode([]byte(answer)); err != nil {
		t.Fatal(err)
	}
	if d.input, err = decode([]byte(testInput)); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRow_CountsWhatFails(t *testing.T) {
	d := testData(t, testAnswer)
	for _, tt := range []struct {
		construct, row string
		want           int
	}{
		{"every item", "{count: 'parcels[]', is: 3}", 0},
		{"every item, wrong count", "{count: 'parcels[]', is: 2}", 1},
		{"[key=value]", "{count: 'parcels[box=b1]', is: 2}", 0},
		{"[key=value] minds capitals", "{count: 'parcels[box=B1]', is: 0}", 0},
		{"[key=value, key=value]", "{count: 'parcels[box=b1, lid=y]', is: 1}", 0},
		{"[key=value] on a flag and a number", "{count: 'parcels[open=true, size=2]', is: 1}", 0},
		{"[key=empty]", "{count: 'parcels[note=empty, tags=not_empty]', is: 2}", 0},
		{"a path into the input", "{count: 'input.boxes[id=b1].lids[]', is: 2}", 0},
		{"a key the input lacks finds nothing", "{count: 'input.crates[].id', is: 0}", 0},
		{"a filter on a key the input lacks finds nothing", "{count: 'input.boxes[colour=red]', is: 0}", 0},
		{"a field of a list the input has finds nothing", "{count: 'input.boxes.id[]', is: 0}", 0},
		{"{field}", "{each: 'parcels[]', must: {lid: {in: 'input.boxes[id={box}].lids[]'}}}", 0},
		{"{field}, another box's lids", "{each: 'parcels[]', must: {lid: {in: 'input.boxes[id={sheet}].lids[]'}}}", 3},
		{"stands_in, a text at any depth", "{each: 'parcels[].box', must: {stands_in: input.boxes}}", 0},
		{"stands_in, words of a text", "{each: 'parcels[box=b1].ends.first', must: {stands_in: ['input.boxes', 'input.sheets[]']}}", 0},
		{"stands_in, half a word", "{each: 'parcels[box=b2].ends', must: {last: {stands_in: input.sheets}, first: {stands_in: 'input.sheets[].top'}}}", 1},
		{"stands_in, a number is no text of the input", "{each: 'parcels[].sheet', must: {stands_in: 'input.sheets[ref=s1]'}}", 1},
		{"{field}, dotted", "{each: 'parcels[]', must: {box: {in: 'input.boxes[id={ends.first}].id'}}}", 3},

		{"each that selects nothing holds", "{each: 'spare[]', must: {equals: x}}", 0},
		{"each of a key the input lacks holds", "{each: 'input.crates[]', must: {id: {equals: x}}}", 0},
		{"each of a list of paths", "{each: ['parcels[].box', 'input.boxes[].id'], must: {in: [b1]}}", 2},
		{"must by field, all of them", "{each: 'parcels[box=b2]', must: {lid: {equals: z}, size: {equals: 2}}}", 1},
		{"must on a dotted field", "{each: 'parcels[]', must: {ends.last: not_empty}}", 1},
		{"must on plain values", "{each: 'parcels[].note', must: not_empty}", 2},
		{"several tests on one value", "{each: 'parcels[lid=x]', must: {tags: {contains: blue, lacks: red}}}", 1},
		{"one_of, one passes", "{each: 'parcels[]', must: {one_of: [{open: {equals: true}}, {open: {equals: false}}]}}", 0},
		{"one_of, two or none pass", "{each: 'parcels[]', must: {one_of: [{box: {equals: b1}}, {size: {equals: 2}}]}}", 2},
		{"one_of on plain values", "{each: 'parcels[].box', must: {one_of: [{equals: b1}, {in: [b2]}]}}", 0},

		{"is min and max", "{count: 'parcels[]', is: {min: 1, max: 2}}", 1},
		{"is min", "{count: 'parcels[]', is: {min: 3}}", 0},
		{"is max", "{count: 'parcels[]', is: {max: 2}}", 1},
		{"where", "{count: 'parcels[]', where: {tags: {contains: blue}}, is: 2}", 0},
		{"where on plain values", "{count: 'parcels[].note', where: empty, is: 2}", 0},
		{"per a field", "{count: 'parcels[]', per: box, is: {max: 1}}", 1},
		{"per a list of fields", "{count: 'parcels[]', per: [box, lid], is: 1}", 0},
		{"per and where: a group with no passing item counts 0", "{count: 'parcels[]', per: box, where: {open: {equals: true}}, is: 1}", 1},
		{"per with no item has no group", "{count: 'parcels[box=b9]', per: box, is: 1}", 0},

		{"equals: true is not 1", "{count: 'parcels[]', where: {size: {equals: true}}, is: 0}", 0},
		{"equals: 1 is 1.0", "{count: 'parcels[]', where: {size: {equals: 1.0}}, is: 2}", 0},
		{"equals: capitals", "{each: 'parcels[lid=x]', must: {box: {equals: B1}}}", 1},
		{"equals: a list", "{each: 'parcels[lid=x]', must: {tags: {equals: [Red, blue]}}}", 0},
		{"in values", "{each: 'parcels[]', must: {box: {in: [b2, b3]}}}", 2},
		{"in a path that ends on a list", "{each: 'parcels[lid=x]', must: {lid: {in: 'input.boxes[].lids'}}}", 0},
		{"in several paths, one finding nothing", "{each: 'parcels[]', must: {box: {in: ['input.crates[].id', 'input.boxes[id=b1].id']}}}", 1},
		{"in a path of the answer", "{each: 'input.boxes[].id', must: {in: 'parcels[].box'}}", 0},
		{"in: a value that only begins like a key", "{count: 'parcels[]', where: {box: {in: [b1, parcels9, inputs]}}, is: 2}", 0},
		{"contains: part of a word, case ignored", "{each: 'parcels[lid=y]', must: {note: {contains: tal}}}", 0},
		{"contains: the space counts", "{each: 'parcels[lid=y]', must: {note: {contains: 'tal '}}}", 1},
		{"contains: a whole item, case ignored", "{each: 'parcels[lid=x]', must: {tags: {contains: red}}}", 0},
		{"contains: part of an item", "{each: 'parcels[lid=x]', must: {tags: {contains: re}}}", 1},
		{"contains_any", "{each: 'parcels[lid=y]', must: {note: {contains_any: [short, tall]}}}", 0},
		{"contains_any, none", "{each: 'parcels[lid=y]', must: {note: {contains_any: [short, wide]}}}", 1},
		{"lacks a text", "{each: 'parcels[lid=y]', must: {note: {lacks: TALL}}}", 1},
		{"lacks a list", "{each: 'parcels[lid=y]', must: {note: {lacks: [short, wide]}}}", 0},
		{"empty: spaces", "{each: 'parcels[lid=z]', must: {note: empty}}", 0},
		{"not_empty: a list", "{each: 'parcels[]', must: {tags: not_empty}}", 1},
	} {
		failing, err := compileRow(t, tt.row)
		if err != nil {
			t.Errorf("%s: %v", tt.construct, err)
		} else if got := failing(d); got != tt.want {
			t.Errorf("%s: %d fail, want %d", tt.construct, got, tt.want)
		}
	}
}

func TestRow_FindQuote(t *testing.T) {
	for _, tt := range []struct {
		construct, first, last, in string
		want                       int
	}{
		{"case, marks and line breaks aside", "the LAMP is old it's", "", "text", 0},
		{"another apostrophe, tags", "It’s been mended", "they say", "text", 0},
		{"ё is е", "елка", "", "text", 0},
		{"not there", "The cup", "", "text", 1},
		{"no first words", "", "old", "text", 1},
		{"last words before the first", "It's been", "the lamp", "text", 1},
		{"the second text", "The heading", "its own", "text, top", 0},
		{"the first text with the opening words decides", "the", "its own", "text, top", 1},
		{"last words nowhere", "The lamp", "the cup", "text", 1},
		{"last words from inside a later word", "The lamp", "ended twice", "text", 1},
		{"last words right after the first", "The lamp", "is old", "text", 0},

		{"the closing begins inside the opening", "the lamp is", "is old", "text", 0},
		{"the closing is the opening again", "mended twice", "Mended twice", "text", 0},
		{"the closing lies inside the opening", "been mended twice", "mended", "text", 0},
		{"Cyrillic: the closing begins inside the opening", "Старая лампа ещё", "лампа еще горит", "text", 0},
		{"Cyrillic: the closing is the opening again", "лампа ещё", "Лампа еще", "text", 0},
		{"Cyrillic: the closing lies inside the opening", "старая лампа ещё", "лампа", "text", 0},
		{"the closing begins inside a word of the opening", "the lamp is", "amp is", "text", 1},
		{"Cyrillic: the closing begins inside a word of the opening", "старая лампа", "ампа ещё", "text", 1},
		{"the closing is inside the opening and after it", "the lamp is old it's been mended twice they", "the", "text", 0},
	} {
		places := make([]string, 0, 2)
		for place := range strings.SplitSeq(tt.in, ", ") {
			places = append(places, "'input.sheets[ref={sheet}]."+place+"'")
		}
		failing, err := compileRow(t, "{each: 'parcels[lid=x]', must: {find_quote: {first_words: ends.first, last_words: ends.last, in: ["+
			strings.Join(places, ", ")+"]}}}")
		if err != nil {
			t.Fatal(err)
		}
		ends := `"ends":` + string(encode(map[string]string{"first": tt.first, "last": tt.last}))
		d := testData(t, strings.Replace(testAnswer, `"ends":{"first":"The lamp","last":"old"}`, ends, 1))
		if got := failing(d); got != tt.want {
			t.Errorf("%s: %d fail, want %d", tt.construct, got, tt.want)
		}
	}
}

func TestRow_Item(t *testing.T) {
	// Every lid is blue, and the tags of the second parcel are empty: only a parcel's own tags may count.
	answer := strings.NewReplacer(`"lid":"x"`, `"lid":"blue"`, `"lid":"y"`, `"lid":"blue"`, `"lid":"z"`, `"lid":"blue"`,
		`"last":"old"`, `"last":"blue"`, `"spare":[]`, `"spare":["item","lamp"]`).Replace(testAnswer)
	d := testData(t, answer)
	for _, tt := range []struct {
		construct, row string
		want           int
	}{
		{"in a list of the same item", "{each: 'parcels[tags=not_empty]', must: {lid: {in: item.tags}}}", 0},
		{"not in the list of the same item", "{each: 'parcels[]', must: {lid: {in: item.tags}}}", 1},
		{"the items of that list", "{each: 'parcels[]', must: {lid: {in: 'item.tags[]'}}}", 1},
		{"a nested path", "{each: 'parcels[size=2]', must: {lid: {in: item.ends.last}}}", 0},
		{"a nested path, not held", "{each: 'parcels[]', must: {lid: {in: item.ends.last}}}", 2},
		{"beside values and other paths", "{each: 'parcels[]', must: {lid: {in: [green, 'input.boxes[].id', item.ends.last]}}}", 2},
		{"in one_of", "{each: 'parcels[]', must: {one_of: [{lid: {in: item.tags}}, {tags: empty}]}}", 0},
		{"in find_quote", "{each: 'parcels[]', must: {find_quote: {first_words: note, last_words: note, in: item.note}}}", 2},
		{"an item of the input", "{each: 'input.boxes[]', must: {id: {in: item.lids}}}", 2},
		{"in where, the counted item", "{count: 'parcels[]', where: {lid: {in: item.tags}}, is: 2}", 0},
		{"in where, not held", "{count: 'parcels[]', where: {lid: {in: item.tags}}, is: 3}", 1},
		{"item alone is a value", "{each: 'spare[]', must: {in: [item]}}", 1},
	} {
		failing, err := compileRow(t, tt.row)
		if err != nil {
			t.Errorf("%s: %v", tt.construct, err)
		} else if got := failing(d); got != tt.want {
			t.Errorf("%s: %d fail, want %d", tt.construct, got, tt.want)
		}
	}
}

func TestRow_CountInsideAnItem(t *testing.T) {
	const shelves = `{"type":"object","additionalProperties":false,"required":["shelves"],"properties":{
	  "shelves":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["kind","fits","is","slots"],"properties":{
	    "kind":{"type":"string"},"fits":{"type":"array","items":{"type":"string"}},"is":{"type":"string"},
	    "slots":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["number","kind","fits"],"properties":{
	      "number":{"type":"integer"},"kind":{"type":"string"},"fits":{"type":"array","items":{"type":"string"}}}}}}}}}}`
	// The first shelf's own fits would let both its slots pass where each slot's own lets one.
	d := testData(t, `{"shelves":[
	  {"kind":"pair","fits":["cup","jug"],"is":"full","slots":[{"number":1,"kind":"cup","fits":["cup","pan"]},{"number":2,"kind":"jug","fits":["cup"]}]},
	  {"kind":"open","fits":[],"is":"","slots":[{"number":1,"kind":"open","fits":[]},{"number":1,"kind":"jug","fits":["jug"]},{"number":3,"kind":"cup","fits":[]}]},
	  {"kind":"open","fits":["cup"],"is":"","slots":[{"number":4,"kind":"cup","fits":["cup"]}]}]}`)
	for _, tt := range []struct {
		construct, row string
		want           int
	}{
		{"at least two", "{each: 'shelves[]', must: {count: 'item.slots[]', is: {min: 2}}}", 1},
		{"exactly two of one kind", "{each: 'shelves[kind=pair]', must: {count: 'item.slots[]', is: 2}}", 0},
		{"at least two of the other", "{each: 'shelves[kind=open]', must: {count: 'item.slots[]', is: {min: 2}}}", 1},
		{"every number once", "{each: 'shelves[]', must: {count: 'item.slots[]', per: number, is: 1}}", 1},
		{"a list of plain values", "{each: 'shelves[]', must: {count: 'item.fits[]', where: {equals: cup}, is: 1}}", 1},
		{"where", "{each: 'shelves[]', must: {count: 'item.slots[]', where: {kind: {equals: cup}}, is: 1}}", 0},
		{"in where, item is the inner item", "{each: 'shelves[kind=pair]', must: {count: 'item.slots[]', where: {kind: {in: item.fits}}, is: 1}}", 0},
		{"a filter of the path reads the outer item", "{each: 'shelves[]', must: {count: 'item.slots[kind={kind}]', is: 0}}", 1},
		{"a count in the where of a count", "{each: 'shelves[]', must: {count: 'item.slots[]', where: {count: 'item.fits[]', is: 2}, is: 1}}", 2},
		{"in the where of a row", "{count: 'shelves[]', where: {count: 'item.slots[]', is: {min: 2}}, is: 2}", 0},
		{"in one_of", "{each: 'shelves[]', must: {one_of: [{count: 'item.slots[]', is: 2}, {kind: {equals: open}}]}}", 0},
		{"beside a field", "{each: 'shelves[]', must: {count: 'item.slots[]', is: {min: 2}, kind: {equals: open}}}", 2},
		{"a field named is, without count", "{each: 'shelves[]', must: {is: not_empty}}", 2},
	} {
		failing, err := compileRowFor(t, shelves, tt.row)
		if err != nil {
			t.Errorf("%s: %v", tt.construct, err)
		} else if got := failing(d); got != tt.want {
			t.Errorf("%s: %d fail, want %d", tt.construct, got, tt.want)
		}
	}
}

func TestRow_Refused(t *testing.T) {
	for row, want := range map[string]string{
		"{each: 'parcels[]', must: {box: not_empty}, unless: x}": `unknown key "unless"`,
		"{each: 'parcels[]'}":                                                "each with must",
		"{count: 'parcels[]'}":                                               "count with is",
		"{each: 'parcels[]', must: {box: not_empty}, is: 1}":                 "each with must",
		"{count: 'parcels[]', is: many}":                                     "is takes",
		"{count: 'parcels[]', is: {most: 1}}":                                "is takes",
		"{count: 'parcels[]', per: colour, is: 1}":                           `"colour" is not a field`,
		"{count: 'parcel[]', is: 0}":                                         `no "parcel"`,
		"{count: 'parcels[].ends.middle', is: 0}":                            `no "middle"`,
		"{count: '.parcels[]', is: 0}":                                       "not a path",
		"{count: 'parcels[bx=b1]', is: 0}":                                   `no "bx"`,
		"{count: 'parcels[tags=blue]', is: 0}":                               "one plain value",
		"{count: 'parcels[open=empty]', is: 0}":                              "type boolean",
		"{count: 'parcels[box]', is: 0}":                                     "not [key=value]",
		"{count: 'parcels[box={lid}]', is: 0}":                               "no item here",
		"{count: 'input.boxes[].id[]', is: 0}":                               "not a list",
		"{each: 'parcels[]', must: {bx: not_empty}}":                         `"bx" is not a field`,
		"{each: 'parcels[]', must: {'tags[]': not_empty}}":                   "without []",
		"{each: 'parcels[]', must: not_empty}":                               "by field",
		"{each: 'parcels[]', must: {box: {matches: b}}}":                     `unknown test "matches"`,
		"{each: 'parcels[]', must: {box: filled}}":                           "filled is not a test",
		"{each: 'parcels[]', must: {open: empty}}":                           "type boolean",
		"{each: 'parcels[]', must: {box: {empty: no}}}":                      "stands alone",
		"{each: 'parcels[]', must: {size: {contains: a}}}":                   "type integer",
		"{each: 'parcels[]', must: {box: {contains: [a]}}}":                  "contains takes a text",
		"{each: 'parcels[]', must: {box: {contains_any: a}}}":                "contains_any a list",
		"{each: 'parcels[]', must: {box: {in: b1}}}":                         "in takes a list of values",
		"{each: 'parcels[]', must: {box: {in: 'parcels[].bx'}}}":             `no "bx"`,
		"{each: 'parcels[]', must: {box: {equals: 2026-01-02}}}":             "needs quotes",
		"{each: 'parcels[]', must: {one_of: {box: empty}}}":                  "list of alternatives",
		"{each: 'parcels[]', must: {find_quote: {first_words: ends.first}}}": "last_words",
		"{each: 'parcels[]', must: {find_quote: {first_words: ends, last_words: ends.last, in: 'input.sheets[].text'}}}":  "ends is not a string",
		"{each: 'parcels[]', must: {find_quote: {first_words: ends.first, last_words: ends.last, in: 'input.sheets[]'}}}": "input.sheets[] is not a string",
		"{each: 'parcels[]', must: {find_quote: {first_words: ends.first, last_words: ends.last}}}":                       "find_quote takes",
		"{count: 'item.tags[]', is: 0}":                                       "only in must and where",
		"{each: 'item.tags[]', must: not_empty}":                              "only in must and where",
		"{each: 'parcels[]', must: {count: 'item.tags[]'}}":                   "is takes",
		"{each: 'parcels[]', must: {count: 'parcels[]', is: 3}}":              "starts at item, not parcels[]",
		"{each: 'parcels[]', must: {count: {equals: 3}}}":                     "starts at item, not map",
		"{each: 'parcels[]', must: {count: 'item.lids[]', is: 1}}":            `the item has no "lids"`,
		"{each: 'parcels[]', must: {count: 'item.tags[]', is: 1, unless: x}}": `"unless" is not a field`,
		"{each: 'parcels[]', must: {lid: {in: item.colour}}}":                 `no "colour"`,
		"{each: 'input.boxes[]', must: {id: {in: item.colour}}}":              `no "colour"`,
	} {
		if _, err := compileRow(t, row); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error with %q, got %v", row, want, err)
		}
	}
}
