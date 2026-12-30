package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// Referees are the two profiles of the line-up file that read what its line-ups answered, each alone.
type Referees struct {
	lineup  *config.Lineup
	prompt  *step.Referee
	targets []*config.Target
	store   string // "" for none: nothing was read
}

// OpenReferees returns nil when the project in the folder root has no referees. set changes a target that is to be asked.
func OpenReferees(ctx context.Context, root string, table *step.FaultTable, lineup *config.Lineup, store string, isAsking bool, set func(*config.Target)) (*Referees, error) {
	prompt, err := step.LoadReferee(ctx, root, table, lineup.Referees)
	if err != nil || prompt == nil {
		return nil, err
	}
	r := &Referees{lineup: lineup, prompt: prompt, store: store}
	for _, name := range lineup.Referees {
		open := lineup.Stored // a machine that cannot call a referee can still count what it found
		if isAsking {
			open = lineup.Target
		}
		target, err := open(name)
		if err != nil {
			return nil, err
		}
		set(target)
		r.targets = append(r.targets, target)
	}
	return r, nil
}

// reading is one answer as the referees are given it, and what each of them finds.
type reading struct {
	given  json.RawMessage // nil for an answer to instructions that the project no longer has
	found  [2][]step.Finding
	isRead [2]bool
}

func (r *reading) isWhole() bool { return r.isRead[0] && r.isRead[1] }

// readings holds each text once: two draws or two line-ups with one answer are one question.
type readings map[string]*reading

func (all readings) add(given json.RawMessage) *reading {
	if all[string(given)] == nil {
		all[string(given)] = &reading{given: given}
	}
	return all[string(given)]
}

// read takes what the store holds, and with isAsking asks for the rest, both referees side by side. The readings go out
// by their fingerprints: whose an answer is and which draw it was has no part in the order. unread says why one that
// was asked for has no answer.
func (r *Referees) read(ctx context.Context, all readings, isReal, isAsking bool) (unread, err error) {
	if len(all) == 0 || r.store == "" {
		return nil, nil
	}
	var order []*reading
	for _, one := range all {
		order = append(order, one)
	}
	slices.SortFunc(order, func(a, b *reading) int {
		return cmp.Compare(step.Fingerprint(string(a.given)), step.Fingerprint(string(b.given)))
	})
	lanes, versions := make([]*lane, len(r.targets)), new(versions)
	for i, target := range r.targets {
		if lanes[i], err = openStored(r.prompt.Step, target, r.store, isReal); err != nil {
			return nil, err
		}
		for _, one := range order {
			line := one.ask(ctx, lanes[i])
			if line.err != nil && !errors.Is(line.err, fs.ErrNotExist) {
				return nil, errors.New(line.Error)
			}
			if err := r.take(one, i, &line); err != nil {
				return nil, err
			}
		}
		if isAsking {
			if lanes[i].caller, err = newCaller(target, r.prompt.Step.Answer, fenceFault(), versions); err != nil {
				return nil, err
			}
		}
	}
	if !isAsking {
		return nil, nil
	}

	sending, stop := context.WithCancel(ctx)
	defer stop()
	failed := make([][]error, len(lanes)) // the calls that brought no reading, then the readings that cannot be taken
	broken := make([][]error, len(lanes))
	var side sync.WaitGroup
	for i, l := range lanes {
		asked := slices.DeleteFunc(slices.Clone(order), func(one *reading) bool { return one.isRead[i] })
		if len(asked) == 0 {
			continue
		}
		failed[i], broken[i] = make([]error, len(asked)), make([]error, len(asked))
		fmt.Fprintf(os.Stderr, "Referee %s (model=%s, answers=%d, concurrency=%d, timeout=%s)...\n",
			l.target.Name, l.target.Model, len(asked), l.target.Concurrency, l.target.Timeout)
		side.Go(func() {
			forEach(sending, stop, "Referee "+l.target.Name, len(asked), l.target.Concurrency, func(n int) error {
				line := asked[n].ask(ctx, l)
				if line.Error != "" {
					failed[i][n] = fmt.Errorf("referee %s: %s", l.target.Name, whyUnread(&line, isReal))
					return cmp.Or(line.err, failed[i][n])
				}
				broken[i][n] = r.take(asked[n], i, &line)
				return broken[i][n]
			})
		})
	}
	side.Wait()
	return firstOf(slices.Concat(failed...), context.Cause(ctx)), errors.Join(slices.Concat(broken...)...)
}

// ask draws until an answer is accepted or none is stored. A next draw follows only on one whose stored answers were
// all refused: what a referee once said is never asked for again.
func (r *reading) ask(ctx context.Context, l *lane) (line callLine) {
	for draw := 1; draw == 1 || line.isRefusedBefore(); draw++ {
		line = l.draw(ctx, draw, jsonl.StepInput{Input: r.given})
	}
	return line
}

func (r *Referees) take(one *reading, i int, line *callLine) (err error) {
	if line.Error == "" {
		one.found[i], err = r.prompt.Findings(one.given, line.Text)
		one.isRead[i] = err == nil
	}
	return err
}

// whyUnread quotes nothing of real data but an answer that the store did not take: it is paid for.
func whyUnread(line *callLine, isReal bool) string {
	var quoting *step.QuotingError
	switch {
	case !isReal, errors.Is(line.err, errUnstored), errors.Is(line.err, errStopped):
		return line.Error
	case line.err == nil:
		return fmt.Sprintf("no answer accepted, tries: %d", len(line.Tries))
	case errors.As(line.err, &quoting):
		return quoting.Plain
	}
	return "a call failed"
}

// firstOf names one failure and counts the others, which mostly have its cause.
func firstOf(failed []error, stopped error) error {
	failed = slices.DeleteFunc(failed, func(err error) bool { return err == nil })
	if len(failed) == 0 {
		return stopped
	}
	return fmt.Errorf("%s of a referee brought no reading, the first: %w", plural(len(failed), "call"), failed[0])
}

// referee has both referees read the answers that count, and enters what they find.
func (s *Scores) referee(ctx context.Context, referees *Referees, rulingsFile string, isAsking bool) error {
	if err := referees.refuseContestants(slices.Concat(s.cases.calls, s.runs.calls)); err != nil {
		return err
	}
	ruled, err := loadRulings(rulingsFile)
	if err != nil {
		return err
	}
	all := make(readings)
	lost := make(map[string]bool)
	for _, b := range []*board{s.cases, s.runs} {
		err := b.eachRead(s.table, func(_ *column, _ *answers, c *scoredCall) error {
			if c.reading == nil {
				err := referees.give(ctx, c, all)
				if err == nil && c.reading != nil && c.reading.given == nil {
					lost[fmt.Sprintf("%s, form %s, version %d", c.Step, c.Form, c.Version)] = true
				}
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if s.Unread, err = referees.read(ctx, all, s.IsReal, isAsking); err != nil {
		return err
	}
	for _, b := range []*board{s.cases, s.runs} {
		if err := b.eachRead(s.table, func(col *column, a *answers, c *scoredCall) error { return b.enterFindings(ruled, col, a, c) }); err != nil {
			return err
		}
	}
	for what := range lost {
		s.notices = append(s.notices, fmt.Sprintf("NOTICE no referee can read the answers of %s: the project now has another text of it\n", what))
	}
	slices.Sort(s.notices)
	if n := ruled.unused(); n > 0 {
		s.notices = append(s.notices, fmt.Sprintf("NOTICE %s: %s on no finding of these lines\n", rulingsFile, plural(n, "ruling")))
	}
	return nil
}

func (r *Referees) refuseContestants(calls []*scoredCall) error {
	var lineups []string
	for _, c := range calls {
		if referee := r.lineup.RefereeOf(c.Profile, c.Model); referee != "" {
			return fmt.Errorf("%s: %s answers %s for line-up %s, and it is the referee %s: a referee never judges itself", c.at, c.Profile, c.Step, strings.Join(c.Lineup, ", "), referee)
		}
		lineups = append(lineups, c.Lineup...)
	}
	slices.Sort(lineups)
	for _, name := range slices.Compact(lineups) {
		if err := r.lineup.CheckContest(name); err != nil {
			return err
		}
	}
	return nil
}

// eachRead goes over the answers that referees read: on test cases every one that was kept, in whole runs those of the
// reviewing prompts alone, whose input holds what the others wrote.
func (b *board) eachRead(table *step.FaultTable, do func(col *column, a *answers, c *scoredCall) error) error {
	for _, r := range b.rows {
		if len(table.OfReferee(r.prompt)) == 0 || (b.isRuns && !table.IsReview(r.prompt)) {
			continue
		}
		for _, col := range r.columns {
			for _, u := range r.units {
				for _, a := range col.answers[u] {
					if c := a.last(); c.Answer != nil {
						if err := do(col, a, c); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

func (r *Referees) give(ctx context.Context, c *scoredCall, all readings) error {
	s, err := r.prompt.Form(ctx, c.Step, c.Form)
	if err != nil {
		return fmt.Errorf("%s: %w", c.at, err)
	}
	if s.Fingerprint() != c.Prompt {
		c.reading = new(reading)
		return nil
	}
	given, err := r.prompt.Given(s, c.Input, c.Answer)
	if err != nil {
		return fmt.Errorf("%s: %w", c.at, err)
	}
	c.reading = all.add(given)
	return nil
}

func (b *board) enterFindings(ruled rulings, col *column, a *answers, c *scoredCall) error {
	if !c.reading.isWhole() {
		col.unread[c] = true
		for _, reviewed := range b.chargedBy(c) { // a charge that a referee may yet take back
			reviewed.unread[c] = true
		}
		return nil
	}
	var key *scoreFault
	var ofKey *step.FaultKind
	for _, f := range col.faults {
		if f.call == c && f.Source == step.FoundByKey {
			key, ofKey = f, f.kind
		}
	}
	for _, one := range agree(c.reading.found[0], c.reading.found[1], ofKey) {
		f := one.fault(c, a)
		switch isOfKey := key != nil && one.kind == ofKey; {
		case one.isShared && isOfKey: // the referees say where the fault stands
			key.State = stateCovered
		case one.isShared:
		case isOfKey:
			f.State = stateCovered
		default:
			f.Finding = findingOf(c, one)
			f.State = ruled.stateOf(f.Finding)
		}
		col.charge(f)
		if b.isRuns && f.State == stateCounts && one.kind.MovesCharge && !one.isSplit && one.item != "" {
			b.takeBack(c, one.item)
		}
	}
	return nil
}

// chargedBy returns the columns that a review charges with a fault.
func (b *board) chargedBy(review *scoredCall) (charged []*column) {
	for _, r := range b.rows {
		for _, col := range r.columns {
			if slices.ContainsFunc(col.faults, func(f *scoreFault) bool { return f.call == review && f.Source == step.FoundByReview }) {
				charged = append(charged, col)
			}
		}
	}
	return charged
}

// takeBack frees the reviewed prompt of what the review charged it with on the item, or on a part of it.
func (b *board) takeBack(review *scoredCall, item string) {
	for _, col := range b.chargedBy(review) {
		for _, f := range col.faults {
			isPart := f.Item == item || strings.HasPrefix(f.Item, item+".") || strings.HasPrefix(f.Item, item+"[")
			if f.call == review && f.Source == step.FoundByReview && isPart {
				f.State = stateMoved
			}
		}
	}
}

// verdict is one fault that the referees find in an answer, both of them when isShared.
type verdict struct {
	item     string
	kind     *step.FaultKind
	by       []step.Finding
	isShared bool
	isSplit  bool // they name the item under different kinds
}

// agree lays what two referees find side by side. What names no item is left out of the answer, and there the kind and
// one shared name make it the same. An item that both name under different kinds counts under the lighter: so much both
// hold. The kind of a failed key, when one of them names it, settles that.
func agree(first, second []step.Finding, ofKey *step.FaultKind) (verdicts []*verdict) {
	of := func(all []step.Finding, item string) (some []step.Finding) {
		for i := range all {
			if all[i].Item == item {
				some = append(some, all[i])
			}
		}
		return some
	}
	rest := of(second, "")
	for _, one := range of(first, "") {
		v := &verdict{kind: one.Kind, by: []step.Finding{one}}
		if i := slices.IndexFunc(rest, func(other step.Finding) bool { return other.Kind == one.Kind && sharesName(one.About, other.About) }); i >= 0 {
			v.by, v.isShared = append(v.by, rest[i]), true
			rest = slices.Delete(rest, i, i+1)
		}
		verdicts = append(verdicts, v)
	}
	for _, one := range rest {
		verdicts = append(verdicts, &verdict{kind: one.Kind, by: []step.Finding{one}})
	}

	both := slices.Concat(first, second)
	var items []string
	for i := range both {
		if both[i].Item != "" && !slices.Contains(items, both[i].Item) {
			items = append(items, both[i].Item)
		}
	}
	for _, item := range items {
		verdicts = append(verdicts, agreeOn(item, of(first, item), of(second, item), ofKey)...)
	}
	return verdicts
}

func agreeOn(item string, first, second []step.Finding, ofKey *step.FaultKind) (verdicts []*verdict) {
	both := slices.Concat(first, second)
	names := func(some []step.Finding, kind *step.FaultKind) bool {
		return slices.ContainsFunc(some, func(f step.Finding) bool { return f.Kind == kind })
	}
	isAgreed := false
	for i := range both {
		kind := both[i].Kind
		if slices.ContainsFunc(verdicts, func(v *verdict) bool { return v.kind == kind }) {
			continue
		}
		v := &verdict{item: item, kind: kind, isShared: names(first, kind) && names(second, kind)}
		for _, f := range both {
			if f.Kind == kind {
				v.by = append(v.by, f)
			}
		}
		isAgreed = isAgreed || v.isShared
		verdicts = append(verdicts, v)
	}
	if isAgreed || len(first) == 0 || len(second) == 0 {
		return verdicts
	}
	kind := slices.MaxFunc([]*step.FaultKind{gravest(first), gravest(second)}, compareKinds)
	if ofKey != nil && names(both, ofKey) {
		kind = ofKey
	}
	return []*verdict{{item: item, kind: kind, by: both, isShared: true, isSplit: true}}
}

func compareKinds(a, b *step.FaultKind) int {
	return cmp.Or(cmp.Compare(a.Rank(), b.Rank()), cmp.Compare(a.Name, b.Name))
}

func gravest(findings []step.Finding) *step.FaultKind {
	return slices.MinFunc(findings, func(a, b step.Finding) int { return compareKinds(a.Kind, b.Kind) }).Kind
}

func sharesName(a, b []string) bool {
	return slices.ContainsFunc(a, func(name string) bool {
		return slices.ContainsFunc(b, func(other string) bool { return strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(other)) })
	})
}

func (v *verdict) fault(c *scoredCall, a *answers) *scoreFault {
	var rules, reasons []string
	about := []string{}
	add := func(to *[]string, text string) {
		if text != "" && !slices.Contains(*to, text) {
			*to = append(*to, text)
		}
	}
	for i := range v.by {
		one := &v.by[i]
		add(&rules, one.Rule)
		for _, name := range one.About {
			add(&about, name)
		}
		reason := one.Reason
		if v.isSplit {
			reason = one.Kind.Name + ": " + reason
		}
		add(&reasons, reason)
	}
	f := c.fault(v.kind, step.FoundByReferee, step.ShownFault{Item: v.item, Evidence: strings.Join(reasons, " / ")})
	f.Rule, f.About = strings.Join(rules, " / "), about
	f.item = a.owed + " " + v.item
	if v.item == "" { // each thing left out is one of its own
		f.item += v.kind.Name + " " + strings.Join(about, " ")
	}
	return f
}
