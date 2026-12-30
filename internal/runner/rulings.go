package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// rulings are a person's word on what one referee found and the other did not, by the finding.
type rulings map[string]*ruling

type ruling struct {
	Finding string `yaml:"finding"`
	IsFault *bool  `yaml:"is_fault"`
	Why     string `yaml:"why"`

	isUsed bool
}

// loadRulings reads a file that need not be there.
func loadRulings(path string) (rulings, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []*ruling
	if err := jsonl.DecodeYAML(raw, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	all := make(rulings)
	for i, one := range list {
		switch {
		case one.Finding == "" || one.IsFault == nil:
			return nil, fmt.Errorf("%s: ruling %d: finding and is_fault, true or false, must both be there", path, i+1)
		case all[one.Finding] != nil:
			return nil, fmt.Errorf("%s: two rulings on %s", path, one.Finding)
		}
		all[one.Finding] = one
	}
	return all, nil
}

// findingOf names what a referee finds by the answer and the fault, and not by whose the answer is: one ruling holds
// wherever the same answer comes back.
func findingOf(c *scoredCall, v *verdict) string {
	texts := []string{c.Step, c.Form, c.Prompt, string(c.Input), string(c.Answer), v.item, v.kind.Name}
	if v.item == "" {
		texts = append(texts, v.by[0].About...)
	}
	return step.Fingerprint(texts...)[:12]
}

func (r rulings) stateOf(finding string) string {
	one := r[finding]
	if one == nil {
		return stateUndecided
	}
	one.isUsed = true
	if *one.IsFault {
		return stateCounts
	}
	return stateRuledOut
}

func (r rulings) unused() (n int) {
	for _, one := range r {
		if !one.isUsed {
			n++
		}
	}
	return n
}
