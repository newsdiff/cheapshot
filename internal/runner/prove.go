package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/step"
)

// Proof is what each referee made of the answers that a person wrote for the test cases, one right and one wrong.
type Proof struct {
	Unread error // why one that was asked left answers unread

	referees []*proven
	unasked  int // cases whose wrong answer shows a kind that no referee is asked for
}

type proven struct {
	name                       string
	wrong, right               int
	ofWrong, ofRight, isUnread int
	missed                     []string
}

// Prove has each referee read the hand-written answers of the prompts under the folder. Nothing keeps its outcome: it is
// counted anew from the store, where an answer is found by the referee, its prompt, the kinds and the case, so that a
// change in any of them leaves the proof wanting by itself.
func (r *Referees) Prove(ctx context.Context, under string, isAsking bool) (*Proof, error) {
	cases, err := r.prompt.Proofs(ctx, under)
	if err != nil {
		return nil, err
	}
	type read struct{ right, wrong *reading }
	all, isReal := make(readings), false
	reads := make([]read, len(cases))
	proof := &Proof{}
	for i, c := range cases {
		isReal = isReal || c.IsReal
		given, err := r.prompt.Given(c.Step, c.Input, c.Right)
		if err != nil {
			return nil, err
		}
		reads[i].right = all.add(given)
		if c.Wrong == nil {
			proof.unasked++
			continue
		}
		if given, err = r.prompt.Given(c.Step, c.Input, c.Wrong); err != nil {
			return nil, err
		}
		reads[i].wrong = all.add(given)
	}
	if proof.Unread, err = r.read(ctx, all, isReal, isAsking); err != nil {
		return nil, err
	}
	for n, target := range r.targets {
		one := &proven{name: target.Name}
		for i, c := range cases {
			at := fmt.Sprintf("%s, form %s, case %s", c.Step.Name, c.Step.Form, c.Case)
			one.readRight(at, reads[i].right, n)
			if reads[i].wrong != nil {
				one.readWrong(at, reads[i].wrong, n, c.Kind)
			}
		}
		proof.referees = append(proof.referees, one)
	}
	return proof, nil
}

func (p *proven) readRight(at string, r *reading, n int) {
	p.ofRight++
	if !r.isRead[n] {
		p.isUnread++
		return
	}
	var grave []step.Finding
	for _, f := range r.found[n] {
		if f.Kind.Rank() < len(step.Classes)-1 {
			grave = append(grave, f)
		}
	}
	if len(grave) == 0 {
		p.right++
		return
	}
	p.missed = append(p.missed, fmt.Sprintf("%s, the right answer: it finds %s", at, named(grave)))
}

func (p *proven) readWrong(at string, r *reading, n int, kind *step.FaultKind) {
	p.ofWrong++
	switch {
	case !r.isRead[n]:
		p.isUnread++
	case slices.ContainsFunc(r.found[n], func(f step.Finding) bool { return f.Kind == kind }):
		p.wrong++
	default:
		p.missed = append(p.missed, fmt.Sprintf("%s, the wrong answer: it does not find %s, but %s", at, kind.Name, named(r.found[n])))
	}
}

func named(findings []step.Finding) string {
	if len(findings) == 0 {
		return "nothing"
	}
	var all []string
	for i := range findings {
		one := findings[i].Kind.Name
		if findings[i].Item != "" {
			one += " on " + findings[i].Item
		}
		all = append(all, one)
	}
	return strings.Join(all, ", ")
}

// String has no word of an answer in it.
func (p *Proof) String() string {
	var out strings.Builder
	for _, one := range p.referees {
		fmt.Fprintf(&out, "%s: the fault found in %d of %d wrong answers, nothing heavy or medium in %d of %d right ones\n", one.name, one.wrong, one.ofWrong, one.right, one.ofRight)
		for _, missed := range one.missed {
			fmt.Fprintf(&out, "MISSED %s\n", missed)
		}
		if one.isUnread > 0 {
			fmt.Fprintf(&out, "not judged yet: %d\n", one.isUnread)
		}
	}
	if p.unasked > 0 {
		fmt.Fprintf(&out, "%s of a kind that no referee is asked for: the right answer alone was read\n", plural(p.unasked, "case"))
	}
	return out.String()
}

// Err is nil when both referees got every answer right.
func (p *Proof) Err() error {
	missed, unread := 0, 0
	for _, one := range p.referees {
		missed, unread = missed+len(one.missed), unread+one.isUnread
	}
	if missed == 0 && unread == 0 {
		return nil
	}
	return errors.Join(fmt.Errorf("the referees are not proved: %d missed, %d not judged yet", missed, unread), p.Unread)
}

// proved returns an error unless the last proof of these referees, on every test case of the project and with its
// prompt and its table as they are, held. It calls no model.
func (r *Referees) proved(ctx context.Context, root string) error {
	if r.prompt.Step.Draft != nil {
		return fmt.Errorf("the prompt of the referees is a draft: %w", r.prompt.Step.Draft)
	}
	proof, err := r.Prove(ctx, root, false)
	if err != nil {
		return err
	}
	return proof.Err()
}
