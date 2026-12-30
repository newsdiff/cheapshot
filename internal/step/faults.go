package step

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
)

// Where a project keeps its table of faults, and the page of scores beside it.
const (
	FaultsFile = "scoring/faults.yaml"
	ScoresFile = "scoring/results.md"
)

// Who finds a fault.
const (
	FoundByRunner  = "runner"
	FoundByKey     = "key"
	FoundByReview  = "review"
	FoundByReferee = "referee"
)

// Classes of a fault, the gravest first. One of no class weighs nothing.
var Classes = []string{"heavy", "medium", "light"}

const (
	noClass     = "none"
	chargesAll  = "all"
	chargesNone = "nobody"
)

// Why there is no answer, on the line of a call. The first two are of the model.
const (
	MissingRefused  = "refused" // every answer it gave was refused, one cut short too
	MissingLate     = "late"
	MissingUnserved = "unserved" // nobody was served: no sign-in, or no allowance left
)

const callRoot = "call"

// callDescription is what shown_by can read of the line of a call.
const callDescription = `{"type":"object","required":["call"],"additionalProperties":false,"properties":{"call":
{"type":"object","required":[],"additionalProperties":false,"properties":{
 "sent_back":{"type":"array","items":{"type":"array","items":{"type":"string"}}},
 "recorded_faults":{"type":"array","items":{"type":"object","required":[],"additionalProperties":false,"properties":{
  "check":{"type":"string"},"items":{"type":"integer"},"sentences":{"type":"array","items":{"type":"string"}}}}},
 "missing":{"type":"string","enum":["` + MissingRefused + `","` + MissingLate + `","` + MissingUnserved + `"]},
 "error":{"type":"string"}}}}}`

// FaultTable is the kinds of fault a project counts, the gravest first and then by name.
type FaultTable struct {
	Weights map[string]int
	Kinds   []*FaultKind

	prompts []Prompt
}

type FaultKind struct {
	Name, Class, What string
	IsListed          bool   // of a fault charged to nobody: named on the page
	Step              string // the prompt whose answer shows it to a review
	MovesCharge       bool   // found on an item of a review, it takes back what that item charges to another prompt

	form      string // of the referee's prompt, "" for the one that every answer is read with
	foundBy   []string
	chargedTo []string // nil for every prompt, empty for none
	document  *shape
	find      func(document any) []ShownFault
}

// ShownFault is one fault that shown_by counts. Item is its place in the answer, "" for the whole of it.
type ShownFault struct{ Item, Evidence string }

type kindSettings struct {
	Class     string   `yaml:"class"`
	ChargedTo any      `yaml:"charged_to"`
	FoundBy   []string `yaml:"found_by"`
	ShownBy   *shownBy `yaml:"shown_by"`
	Form      string   `yaml:"form"`
	IsListed  bool     `yaml:"listed"`
	Moves     bool     `yaml:"moves_charge"`
	What      string   `yaml:"what"`
}

type shownBy struct {
	Step  string         `yaml:"step"`
	Count string         `yaml:"count"`
	Where map[string]any `yaml:"where"`
}

// LoadFaults reads the table of the project in the folder root, nil when it has no folder for one.
func LoadFaults(root string) (*FaultTable, error) {
	path := filepath.Join(root, FaultsFile)
	if _, err := os.Stat(filepath.Dir(path)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var set struct {
		Weights map[string]int           `yaml:"weights"`
		Kinds   map[string]*kindSettings `yaml:"kinds"`
	}
	if err := jsonl.DecodeYAML(raw, &set); err != nil {
		return nil, err
	}
	t := &FaultTable{Weights: set.Weights}
	if t.prompts, err = Prompts(root); err != nil {
		return nil, err
	}
	faults := []error{checkWeights(set.Weights)}
	if len(set.Kinds) == 0 {
		faults = append(faults, errors.New("kinds is missing or empty"))
	}
	for _, name := range slices.Sorted(maps.Keys(set.Kinds)) {
		kind, err := t.kind(name, set.Kinds[name])
		if err != nil {
			faults = append(faults, fmt.Errorf("kind %s: %w", name, err))
		}
		t.Kinds = append(t.Kinds, kind)
	}
	if err := errors.Join(append(faults, t.checkMoves())...); err != nil {
		return nil, err
	}
	slices.SortStableFunc(t.Kinds, func(a, b *FaultKind) int { return cmp.Compare(a.Rank(), b.Rank()) })
	return t, nil
}

func (t *FaultTable) checkMoves() error {
	for _, k := range t.Kinds {
		if k == nil || !k.MovesCharge {
			continue
		}
		isNoReview := func(prompt string) bool { return !t.IsReview(prompt) }
		if !k.isAskedFor() || len(k.chargedTo) == 0 || slices.ContainsFunc(k.chargedTo, isNoReview) {
			return fmt.Errorf("kind %s: moves_charge is of a fault that a %s finds in a review: found_by has %s, without form, and charged_to lists prompts that a shown_by names as step", k.Name, FoundByReferee, FoundByReferee)
		}
	}
	return nil
}

// IsReview says that a kind reads the answer of the prompt for the faults of another.
func (t *FaultTable) IsReview(prompt string) bool {
	return slices.ContainsFunc(t.Kinds, func(k *FaultKind) bool { return k != nil && k.Step == prompt })
}

// OfReferee returns the kinds a referee is asked to look for in an answer of the prompt.
func (t *FaultTable) OfReferee(prompt string) (kinds []*FaultKind) {
	for _, k := range t.Kinds {
		if k.isAskedFor() && k.Charges(prompt) {
			kinds = append(kinds, k)
		}
	}
	return kinds
}

func checkWeights(weights map[string]int) error {
	if !slices.Equal(slices.Sorted(maps.Keys(weights)), slices.Sorted(slices.Values(Classes))) {
		return fmt.Errorf("weights has one whole number for each of %s, and nothing else", strings.Join(Classes, ", "))
	}
	for i, class := range Classes {
		if weights[class] < 0 {
			return fmt.Errorf("weights: %s is below 0", class)
		}
		if i > 0 && weights[class] > weights[Classes[i-1]] {
			return fmt.Errorf("weights: %s weighs more than %s", class, Classes[i-1])
		}
	}
	return nil
}

func (t *FaultTable) kind(name string, set *kindSettings) (*FaultKind, error) {
	if set == nil {
		return nil, errors.New("it is empty")
	}
	k := &FaultKind{Name: name, Class: set.Class, What: strings.TrimSpace(set.What), IsListed: set.IsListed, MovesCharge: set.Moves, form: set.Form, foundBy: set.FoundBy}
	var err error
	if k.chargedTo, err = t.charged(set.ChargedTo); err != nil {
		return nil, err
	}
	isNobodys := k.chargedTo != nil && len(k.chargedTo) == 0
	switch {
	case !PlainName.MatchString(name):
		err = errors.New("its name must be of letters, digits, '.', '_' and '-'")
	case k.What == "":
		err = errors.New("what is missing or empty")
	case k.Class != noClass && !slices.Contains(Classes, k.Class):
		err = fmt.Errorf("class must be %s or %s, not %q", strings.Join(Classes, ", "), noClass, k.Class)
	case isNobodys != (k.Class == noClass):
		err = fmt.Errorf("class %s goes with charged_to %s, and neither without the other", noClass, chargesNone)
	case k.IsListed && !isNobodys:
		err = fmt.Errorf("listed goes with charged_to %s: a fault with a weight is always on the page", chargesNone)
	case set.Form != "" && !k.isFoundBy(FoundByReferee):
		err = fmt.Errorf("form is of the prompt of a %s, which does not find it", FoundByReferee)
	default:
		err = checkFinders(k.foundBy)
	}
	if err != nil {
		return nil, err
	}
	return k, t.show(k, set.ShownBy)
}

func checkFinders(foundBy []string) error {
	known := []string{FoundByRunner, FoundByKey, FoundByReview, FoundByReferee}
	if len(foundBy) == 0 {
		return errors.New("found_by is missing or empty")
	}
	for i, one := range foundBy {
		if !slices.Contains(known, one) || slices.Contains(foundBy[:i], one) {
			return fmt.Errorf("found_by lists each of %s at most once, not %q", strings.Join(known, ", "), one)
		}
	}
	return nil
}

func (t *FaultTable) charged(raw any) ([]string, error) {
	switch raw {
	case chargesAll:
		return nil, nil
	case chargesNone:
		return []string{}, nil
	}
	list, isList := raw.([]any)
	names, err := oneOrMore("charged_to", raw)
	if err != nil || !isList {
		return nil, fmt.Errorf("charged_to is %s, %s or a list of prompts, not %v", chargesAll, chargesNone, raw)
	}
	for i, name := range names {
		if _, err := t.folderOf(name); err != nil {
			return nil, fmt.Errorf("charged_to: %w", err)
		}
		if slices.Contains(list[:i], any(name)) {
			return nil, fmt.Errorf("charged_to names %q twice", name)
		}
	}
	return names, nil
}

func (t *FaultTable) folderOf(prompt string) (string, error) {
	for _, one := range t.prompts {
		if one.Name == prompt {
			return one.Dir, nil
		}
	}
	return "", fmt.Errorf("%q is no prompt of the project (its prompts: %s)", prompt, strings.Join(t.PromptNames(), ", "))
}

// PromptNames returns the prompts of the project in the order the pipeline asks them.
func (t *FaultTable) PromptNames() []string {
	names := make([]string, len(t.prompts))
	for i, one := range t.prompts {
		names[i] = one.Name
	}
	return names
}

// show reads what shows the fault: on the line of a call to the runner, in the answer of a step to a review.
func (t *FaultTable) show(k *FaultKind, shown *shownBy) (err error) {
	isRunners, isReviews := k.isFoundBy(FoundByRunner), k.isFoundBy(FoundByReview)
	switch {
	case shown == nil && isReviews:
		return errors.New("shown_by is missing: it says what in the answer of the review shows the fault")
	case shown == nil:
		return nil
	case isRunners == isReviews:
		return fmt.Errorf("shown_by goes with one of %s and %s in found_by", FoundByRunner, FoundByReview)
	case isRunners && shown.Step != "":
		return fmt.Errorf("shown_by: %s reads the line of a call, as %q, and the answer of no step", FoundByRunner, callRoot)
	case isRunners:
		k.document, err = readShape("the line of a call", []byte(callDescription), false)
	default:
		if len(k.chargedTo) != 1 && k.Class != noClass {
			return errors.New("charged_to must be one prompt, or " + chargesNone + ": an answer of a review does not say which of several made the fault")
		}
		k.Step = shown.Step
		k.document, err = t.answerOf(shown.Step)
	}
	if err == nil {
		k.find, err = shown.compile(k.document)
	}
	if err != nil {
		return fmt.Errorf("shown_by: %w", err)
	}
	return nil
}

func (t *FaultTable) answerOf(prompt string) (*shape, error) {
	dir, err := t.folderOf(prompt)
	if err != nil {
		return nil, fmt.Errorf("step: %w", err)
	}
	path := filepath.Join(dir, "step.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var set settings
	if err := jsonl.DecodeYAML(raw, &set); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	at, err := paths.Named(path, set.Answer)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	answer, _, err := loadAnswerShape(at)
	return answer, err
}

func (shown *shownBy) compile(document *shape) (func(document any) []ShownFault, error) {
	c := newCompiler(document, &shape{Type: typeObject})
	find, item, err := c.path(shown.Count, nil)
	switch {
	case err != nil:
		return nil, err
	case item == nil || strings.HasPrefix(shown.Count, inputRoot):
		return nil, fmt.Errorf("%s: it reads what was answered, not the input", shown.Count)
	case item.Type != typeObject:
		return nil, fmt.Errorf("%s: it counts objects, and these are of type %s", shown.Count, item.Type)
	}
	isCounted := func(data, any) bool { return true }
	if shown.Where != nil {
		c.item = item
		if isCounted, err = c.must(shown.Where, item); err != nil {
			return nil, fmt.Errorf("where: %w", err)
		}
	}
	for path := range c.lacks {
		return nil, fmt.Errorf("where: %s: it reads what was answered, not the input", path)
	}
	return func(document any) (shownFaults []ShownFault) {
		d, places := data{answer: document}, make(map[uintptr]string)
		place(document, "", places)
		for _, one := range find(d, nil) {
			if isCounted(d, one) {
				at := places[reflect.ValueOf(one).Pointer()]
				shownFaults = append(shownFaults, ShownFault{at, shown.evidence(one, at)})
			}
		}
		return shownFaults
	}, nil
}

// place notes the path of every object: a selector finds the objects themselves and not where they stand.
func place(value any, at string, places map[uintptr]string) {
	switch value := value.(type) {
	case map[string]any:
		places[reflect.ValueOf(value).Pointer()] = at
		for key, one := range value {
			place(one, strings.TrimPrefix(at+"."+key, "."), places)
		}
	case []any:
		for i, one := range value {
			place(one, fmt.Sprintf("%s[%d]", at, i), places)
		}
	}
}

// evidence is the item itself, and of a whole call the texts of the fields that where looks at.
func (shown *shownBy) evidence(item any, at string) string {
	if shown.Step != "" || at != callRoot {
		return string(encode(item))
	}
	var texts []string
	for _, field := range slices.Sorted(maps.Keys(shown.Where)) {
		texts = append(texts, textsIn(item.(map[string]any)[field])...)
	}
	return strings.Join(texts, "; ")
}

func textsIn(value any) (texts []string) {
	switch value := value.(type) {
	case string:
		return []string{value}
	case []any:
		for _, one := range value {
			texts = append(texts, textsIn(one)...)
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			texts = append(texts, textsIn(value[key])...)
		}
	}
	return texts
}

// Rank is 0 for the gravest class.
func (k *FaultKind) Rank() int {
	if i := slices.Index(Classes, k.Class); i >= 0 {
		return i
	}
	return len(Classes)
}

func (k *FaultKind) isFoundBy(finder string) bool { return slices.Contains(k.foundBy, finder) }

func (k *FaultKind) isAskedFor() bool { return k.isFoundBy(FoundByReferee) && k.form == "" }

func (k *FaultKind) Charges(prompt string) bool {
	return k.chargedTo == nil || slices.Contains(k.chargedTo, prompt)
}

// Reviewed returns the one prompt that a fault found by a review is charged to, "" for nobody.
func (k *FaultKind) Reviewed() string { return strings.Join(k.chargedTo, "") }

// OnCall returns the faults the line of a call shows, none for a kind the runner does not find.
func (k *FaultKind) OnCall(line json.RawMessage) ([]ShownFault, error) {
	if k.find == nil || !k.isFoundBy(FoundByRunner) {
		return nil, nil
	}
	found, err := k.shown(encode(map[string]json.RawMessage{callRoot: line}))
	for i := range found {
		found[i].Item = strings.TrimPrefix(strings.TrimPrefix(found[i].Item, callRoot), ".")
	}
	return found, err
}

// InAnswer returns the faults that the answer of a review shows, none for a kind another prompt or nobody reviews.
func (k *FaultKind) InAnswer(prompt string, answer json.RawMessage) ([]ShownFault, error) {
	if k.Step == "" || k.Step != prompt {
		return nil, nil
	}
	return k.shown(answer)
}

func (k *FaultKind) shown(document json.RawMessage) ([]ShownFault, error) {
	document = k.document.trim(document) // a check may have written into the answer
	if k.document.hold(document, "$") != nil {
		return nil, fmt.Errorf("kind %s cannot be looked for: the answer is not of the shape that the prompt's description has now", k.Name)
	}
	value, err := decode(document)
	if err != nil {
		return nil, err
	}
	return k.find(value), nil
}

// OfKey returns the kind that a case of the prompt names, which its key finds when a row does not hold.
func (t *FaultTable) OfKey(name, prompt string) (*FaultKind, error) {
	i := slices.IndexFunc(t.Kinds, func(k *FaultKind) bool { return k.Name == name })
	switch {
	case name == "":
		return nil, fmt.Errorf("kind is missing: it says which fault of %s a wrong answer is", FaultsFile)
	case i < 0:
		return nil, fmt.Errorf("kind %s is not in %s", name, FaultsFile)
	case !t.Kinds[i].isFoundBy(FoundByKey):
		return nil, fmt.Errorf("kind %s is not one a key finds: its found_by in %s has no %s", name, FaultsFile, FoundByKey)
	case !t.Kinds[i].Charges(prompt):
		return nil, fmt.Errorf("kind %s is not charged to %s in %s", name, prompt, FaultsFile)
	}
	return t.Kinds[i], nil
}

// Unseen names the kinds that the runner should find and that say nothing of how.
func (t *FaultTable) Unseen() (names []string) {
	for _, k := range t.Kinds {
		if k.isFoundBy(FoundByRunner) && k.find == nil {
			names = append(names, k.Name)
		}
	}
	return names
}

// Notice says of the kinds of Unseen that they are not counted, "" when there are none.
func (t *FaultTable) Notice() string {
	names := t.Unseen()
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("NOTICE %s: no shown_by says what on the line of a call shows %s, so score counts none of it\n", FaultsFile, strings.Join(names, ", "))
}
