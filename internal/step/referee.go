package step

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Where a project keeps the prompt of its referees, and a person's word on what only one of them finds.
const (
	RefereeFolder = "scoring/referee"
	RulingsFile   = "scoring/rulings.yaml"
)

const ofAnyType = `{"type":["object","array","string","number","boolean","null"]}`

// What a referee is given and what is read of its answer. The step's own descriptions are held against these two.
const (
	refereeInput = `{"type":"object","required":["instructions","input","items","kinds"],"additionalProperties":false,"properties":{
"instructions":{"type":"string"},"input":` + ofAnyType + `,
"items":{"type":"array","items":{"type":"object","required":["item","content"],"additionalProperties":false,"properties":{
 "item":{"type":"string"},"content":` + ofAnyType + `}}},
"kinds":{"type":"array","items":{"type":"object","required":["name","class","what"],"additionalProperties":false,"properties":{
 "name":{"type":"string"},"class":{"type":"string","enum":["heavy","medium","light"]},"what":{"type":"string"}}}}}}`
	refereeAnswer = `{"type":"object","required":["faults"],"additionalProperties":false,"properties":{"faults":{"type":"array","items":
{"type":"object","required":["item","kind","rule","about","reason"],"additionalProperties":false,"properties":{
 "item":{"type":"string"},"kind":{"type":"string"},"about":{"type":"array","items":{"type":"string"}},"reason":{"type":"string"},
 "rule":{"type":"object","required":["first_words","last_words"],"additionalProperties":false,"properties":{
  "first_words":{"type":"string"},"last_words":{"type":"string"}}}}}}}}`
)

// Referee is the prompt that the referees of a project are asked, one for the answers of every other prompt.
type Referee struct {
	Step *Step

	table *FaultTable
	forms map[string]map[string]*Step // of the prompts whose answers are read, by name; read when first asked for
}

// Finding is one fault that a referee names. Rule is the instruction it breaks, in the instruction's own words.
type Finding struct {
	Item   string
	Kind   *FaultKind
	Rule   string
	About  []string
	Reason string
}

// LoadReferee reads the prompt of the referees that the line-up file names; nil when the project has neither. It may be
// a draft.
func LoadReferee(ctx context.Context, root string, table *FaultTable, named []string) (*Referee, error) {
	dir := filepath.Join(root, RefereeFolder)
	_, err := os.Stat(dir)
	switch isMissing := errors.Is(err, fs.ErrNotExist); {
	case err != nil && !isMissing:
		return nil, err
	case isMissing && len(named) == 0:
		return nil, nil
	case isMissing:
		return nil, fmt.Errorf("%s is missing: it is the prompt of the referees that the line-up file names, %s", RefereeFolder, strings.Join(named, " and "))
	case len(named) == 0:
		return nil, fmt.Errorf("%s is asked of nobody: referees in the line-up file names the two profiles that are", RefereeFolder)
	}
	forms, err := loadDraft(ctx, dir)
	if err == nil {
		var s *Step
		if s, err = checkReferee(forms, table); err == nil {
			return &Referee{s, table, make(map[string]map[string]*Step)}, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", RefereeFolder, err)
}

func checkReferee(forms map[string]*Step, table *FaultTable) (*Step, error) {
	if len(forms) != 1 {
		return nil, fmt.Errorf("it must have one form, not %d", len(forms))
	}
	s := slices.Collect(maps.Values(forms))[0]
	if !s.IsRestricted {
		return nil, errors.New("reads_raw_articles must be true: a referee is given the input of every prompt")
	}
	given, err := readShape("what a referee is given", []byte(refereeInput), false)
	if err != nil {
		return nil, err
	}
	read, err := readShape("what is read of its answer", []byte(refereeAnswer), true)
	if err != nil {
		return nil, err
	}
	if err := given.fitsInto(s.inputShape, "input"); err != nil {
		return nil, fmt.Errorf("the description of its input is not of what it is given: %w", err)
	}
	if err := s.wantShape.fitsInto(read, "answer"); err != nil {
		return nil, fmt.Errorf("the description of its answer is not of what is read: %w", err)
	}
	for _, k := range table.Kinds {
		isMoved := func(by *FaultKind) bool { return by.MovesCharge && by.Charges(k.Step) }
		if k.Step != "" && k.Reviewed() != "" && !slices.ContainsFunc(table.Kinds, isMoved) {
			return nil, fmt.Errorf("%s: kind %s charges %s on the word of %s, and no kind that a referee finds in %s has moves_charge: true, which takes a wrong word back", FaultsFile, k.Name, k.Reviewed(), k.Step, k.Step)
		}
	}
	return s, nil
}

// Form returns the form of a prompt whose answers are read, a draft too.
func (r *Referee) Form(ctx context.Context, prompt, form string) (*Step, error) {
	dir, err := r.table.folderOf(prompt)
	if err != nil {
		return nil, err
	}
	if r.forms[prompt] == nil {
		if r.forms[prompt], err = loadDraft(ctx, dir); err != nil {
			return nil, err
		}
	}
	return pickForm(dir, r.forms[prompt], form)
}

// refereeGiven is refereeInput as it is written.
type refereeGiven struct {
	Instructions string          `json:"instructions"`
	Kinds        []givenKind     `json:"kinds"`
	Input        json.RawMessage `json:"input"`
	Items        []answerItem    `json:"items"`
}

type givenKind struct {
	Name  string `json:"name"`
	Class string `json:"class"`
	What  string `json:"what"`
}

type answerItem struct {
	Item    string `json:"item"`
	Content any    `json:"content"`
}

// Given is what a referee is given to read an answer of the form: nothing of who answered. It is nil when no kind is
// one that a referee could find there.
func (r *Referee) Given(s *Step, input, answer json.RawMessage) (json.RawMessage, error) {
	var kinds []givenKind
	for _, k := range r.table.OfReferee(s.Name) {
		kinds = append(kinds, givenKind{k.Name, k.Class, k.What})
	}
	if kinds == nil {
		return nil, nil
	}
	whole, err := decode(answer)
	if err != nil {
		return nil, err
	}
	return encode(refereeGiven{s.prompt, kinds, compact(input), cut(whole, "", []answerItem{})}), nil
}

// cut names the parts of an answer by their paths, as place does: each entry of a list is one, and whatever else stands
// at the top. An empty list has none, and no part says so: a referee is not asked what could have been in it.
func cut(value any, at string, items []answerItem) []answerItem {
	switch value := value.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			items = cut(value[key], strings.TrimPrefix(at+"."+key, "."), items)
		}
		return items
	case []any:
		for i, one := range value {
			items = append(items, answerItem{fmt.Sprintf("%s[%d]", at, i), one})
		}
		return items
	}
	return append(items, answerItem{at, value})
}

// Findings reads an answer that the step accepted. One that its checks should have sent back is an error: counted, it
// would be a fault that no rule of the project stands behind.
func (r *Referee) Findings(given json.RawMessage, answer string) ([]Finding, error) {
	var asked refereeGiven
	var said struct {
		Faults []struct {
			Item string `json:"item"`
			Kind string `json:"kind"`
			Rule struct {
				First string `json:"first_words"`
				Last  string `json:"last_words"`
			} `json:"rule"`
			About  []string `json:"about"`
			Reason string   `json:"reason"`
		} `json:"faults"`
	}
	if err := errors.Join(json.Unmarshal(given, &asked), json.Unmarshal([]byte(answer), &said)); err != nil {
		return nil, err
	}
	var findings []Finding
	for i := range said.Faults {
		one := &said.Faults[i]
		first, _ := plainWords(one.Rule.First)
		last, _ := plainWords(one.Rule.Last)
		rule := ""
		if first != "" {
			rule, _ = passage(asked.Instructions, first, last)
		}
		isGiven := one.Item == "" || slices.ContainsFunc(asked.Items, func(item answerItem) bool { return item.Item == one.Item })
		isAsked := slices.ContainsFunc(asked.Kinds, func(kind givenKind) bool { return kind.Name == one.Kind })
		if !isGiven || !isAsked || rule == "" {
			return nil, fmt.Errorf("%s: fault %d of an accepted answer names an item, a kind or a rule that was not given: a check of its step.yaml must send such an answer back", RefereeFolder, i+1)
		}
		kind := slices.IndexFunc(r.table.Kinds, func(k *FaultKind) bool { return k.Name == one.Kind })
		findings = append(findings, Finding{one.Item, r.table.Kinds[kind], rule, one.About, one.Reason})
	}
	return findings, nil
}

// Proof is a test case with the two answers that a person wrote, each as the step would have kept it.
type Proof struct {
	Step   *Step
	Case   string
	IsReal bool
	Kind   *FaultKind // of the wrong answer
	Input  json.RawMessage
	Right  json.RawMessage
	Wrong  json.RawMessage // nil when no referee is asked for that kind
}

// Proofs returns the test cases with a right and a wrong answer of every prompt under the folder.
func (r *Referee) Proofs(ctx context.Context, under string) ([]*Proof, error) {
	under, err := filepath.Abs(under)
	if err != nil {
		return nil, err
	}
	var proofs []*Proof
	for _, prompt := range r.table.prompts {
		path, err := filepath.Rel(under, prompt.Dir)
		if err != nil || !filepath.IsLocal(path) || len(r.table.OfReferee(prompt.Name)) == 0 {
			continue
		}
		dir, err := casesOf(prompt.Dir)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		packs, err := LoadPacks(ctx, prompt.Dir, dir, "", "")
		if err != nil {
			return nil, err
		}
		for _, pack := range packs {
			for _, c := range pack.Cases {
				one, err := r.proof(filepath.Join(dir, pack.Step.Form, c.Name), pack.Step, c)
				if err != nil {
					return nil, err
				}
				if one != nil {
					proofs = append(proofs, one)
				}
			}
		}
	}
	if len(proofs) == 0 {
		return nil, fmt.Errorf("no prompt that pipeline.yaml leads to in %s has a test case with a right and a wrong answer", under)
	}
	return proofs, nil
}

func (r *Referee) proof(dir string, s *Step, c *Case) (*Proof, error) {
	answers := make(map[string]json.RawMessage)
	for _, file := range []string{rightAnswer, wrongAnswer} {
		text, err := os.ReadFile(filepath.Join(dir, file))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err == nil {
			answers[file], err = s.keep(c.Input, text)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", dir, file, unquoted(c.Data, err, "the answer did not have the agreed shape"))
		}
	}
	kind, err := r.table.OfKey(c.Kind, s.Name)
	if err != nil {
		return nil, fmt.Errorf("%s: case.yaml: %w", dir, err)
	}
	p := &Proof{s, c.Name, c.Data == DataReal, kind, c.Input, answers[rightAnswer], answers[wrongAnswer]}
	if !kind.isAskedFor() {
		p.Wrong = nil
	}
	return p, nil
}

// keep returns an answer with what the checks write into it, whatever they say of it.
func (s *Step) keep(input, answer json.RawMessage) (json.RawMessage, error) {
	if err := s.wantShape.hold(answer, "$"); err != nil {
		return nil, err
	}
	var d data
	d.answer, _ = decode(answer)
	d.input, _ = decode(input)
	for _, c := range s.checks {
		if c.rule == nil {
			c.failing(d)
		}
	}
	return encode(d.answer), nil
}
