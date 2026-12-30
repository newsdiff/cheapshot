package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sync"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// ranked is one pack on one target. Its lines go by case, then by draw.
type ranked struct {
	*lane
	pack    *step.Pack
	isReal  bool
	lineups []string // those it is asked for
	lines   []rankLine
}

type rankLine struct {
	Step           string               `json:"step"`
	Case           string               `json:"case"`
	Form           string               `json:"form"`
	Profile        string               `json:"profile"`
	Model          string               `json:"model"`
	Draw           int                  `json:"draw"`
	Sealed         bool                 `json:"sealed"`
	Passed         *bool                `json:"passed,omitempty"` // left out when a call failed: nothing was judged
	NoKey          bool                 `json:"no_key,omitempty"` // in place of passed: the step's checks alone judged
	FailedRows     []string             `json:"failed_rows,omitzero"`
	RecordedFaults []step.RecordedFault `json:"recorded_faults,omitzero"`
	Answers        []rankAnswer         `json:"answers"`
	Error          string               `json:"error,omitempty"`

	holds []bool
	err   error
}

// rankAnswer has its text on the line of a failed draw alone. Faults are why it was not accepted.
type rankAnswer struct {
	answer
	LatencyMs int64    `json:"latency_ms"`
	Faults    []string `json:"faults,omitempty"`
}

// Contest is one prompt, form by form.
type Contest struct {
	step.Prompt
	Forms []*FormContest
}

// FormContest is one form with its test cases, the profiles that are asked, and those whose answers may only be read from
// the store. Choices is what a page needs to know of each profile.
type FormContest struct {
	Pack            *step.Pack
	Targets, Stored []*config.Target
	Choices         []config.Choice

	asked, stored []*ranked
}

func (c *Contest) Packs() []*step.Pack {
	packs := make([]*step.Pack, len(c.Forms))
	for i, f := range c.Forms {
		packs[i] = f.Pack
	}
	return packs
}

// Rank runs every case of each contest on every target, so many draws each, as RunStep runs a line, the profiles side
// by side, and at the end writes a line to out for each. What must be refused is refused before the first call. A
// target of Stored is not called and gets no line; the ranking holds it on every pack for which the store lacks none of
// its answers. callsPath takes the line of each call, "" for none; version is that of cheapshot, for those lines.
func Rank(ctx context.Context, contests []*Contest, store, callsPath, version string, draws int, out io.Writer) (*Ranking, error) {
	byProfile, versions, isReal := make(map[string][]*ranked), new(versions), false
	for _, c := range contests {
		if err := c.open(ctx, store, draws, fenceFault(), versions); err != nil {
			return nil, err
		}
		for _, f := range c.Forms {
			for _, r := range f.asked {
				byProfile[r.target.Name] = append(byProfile[r.target.Name], r)
				isReal = isReal || r.isReal
			}
		}
	}
	var calls *callFile
	if callsPath != "" {
		var err error
		if calls, err = newCallFile(callsPath, version, isReal); err != nil {
			return nil, fmt.Errorf("--calls: %w", err)
		}
	}
	if err := calls.open(); err != nil {
		return nil, err
	}

	// Apart from ctx: a rule that fails or a store that takes nothing starts no new draw, but those in flight are paid
	// for and finish.
	sending, stop := context.WithCancel(ctx)
	defer stop()
	var side sync.WaitGroup
	for _, ofProfile := range byProfile {
		side.Go(func() {
			for _, r := range ofProfile {
				if sending.Err() != nil {
					return
				}
				s, count, unsealed := r.pack.Step, len(r.pack.Cases)*draws, ""
				if !s.IsSealed {
					unsealed = ", not sealed,"
				}
				fmt.Fprintf(os.Stderr, "Prompt %s, form %s%s on %s (model=%s, cases=%d, draws=%d, concurrency=%d, timeout=%s)...\n",
					s.Name, s.Form, unsealed, r.target.Name, r.target.Model, len(r.pack.Cases), draws, r.target.Concurrency, r.target.Timeout)
				r.lines = make([]rankLine, count)
				forEach(sending, stop, r.target.Name+" "+s.Name+" "+s.Form, count, r.target.Concurrency, func(i int) error {
					line, call := r.run(ctx, r.pack.Cases[i/draws], i%draws+1)
					r.lines[i] = line
					if calls.write(call) != nil {
						stop()
					}
					return line.err
				})
			}
		})
	}
	side.Wait()

	ranking := &Ranking{draws, contests}
	if err := errors.Join(ranking.writeLines(out), calls.close()); err != nil {
		return nil, err
	}
	return ranking, nil
}

func (c *Contest) open(ctx context.Context, store string, draws int, noFence error, versions *versions) error {
	isReal := step.HasReal(c.Packs())
	for _, f := range c.Forms {
		if err := f.open(ctx, store, draws, isReal, noFence, versions); err != nil {
			return err
		}
	}
	return nil
}

func (f *FormContest) open(ctx context.Context, store string, draws int, isReal bool, noFence error, versions *versions) error {
	for _, target := range f.Targets {
		l, err := openLane(f.Pack.Step, target, store, isReal, noFence, versions)
		if err != nil {
			return err
		}
		f.asked = append(f.asked, &ranked{lane: l, pack: f.Pack, isReal: isReal, lineups: f.lineupsOf(target)})
	}
	for _, target := range f.Stored {
		l, err := openStored(f.Pack.Step, target, store, isReal)
		if err != nil {
			return err
		}
		r := &ranked{lane: l, pack: f.Pack, isReal: isReal}
		isWhole, err := r.readStored(ctx, draws)
		if err != nil {
			return err
		}
		if isWhole {
			f.stored = append(f.stored, r)
		}
	}
	return nil
}

// lineupsOf returns the line-up that was named, else every one that gives the form the profile.
func (f *FormContest) lineupsOf(target *config.Target) []string {
	if target.Lineup != "" {
		return []string{target.Lineup}
	}
	for i := range f.Choices {
		if f.Choices[i].Profile == target.Name {
			return f.Choices[i].Lineups
		}
	}
	return nil
}

// writeLines writes a line for each draw, and fails when one was not scored.
func (r *Ranking) writeLines(out io.Writer) error {
	total, good := 0, 0
	var asked []*ranked
	for _, c := range r.contests {
		for _, f := range c.Forms {
			asked = append(asked, f.asked...)
		}
	}
	for _, one := range asked {
		total += len(one.pack.Cases) * r.draws
		// In a fixed order, so that a second run writes the same; the answers are in the store since they came.
		for i := range one.lines {
			if one.lines[i].Case == "" {
				continue // not sent: the run was stopped
			}
			line := &one.lines[i]
			if line.err == nil {
				good++
			}
			if isFailed := line.Passed != nil && !*line.Passed; !isFailed {
				line.dropTexts()
			}
			text, _ := json.Marshal(line)
			if _, err := out.Write(append(text, '\n')); err != nil {
				return fmt.Errorf("writing output: %w", err)
			}
		}
	}
	if good < total {
		return fmt.Errorf("%d of %d draws were not scored: a call or a rule failed, the store did not take an answer, or the call was not made; the next run asks only for what the store lacks", total-good, total)
	}
	return nil
}

// readStored says whether the store held every answer the draws need.
func (r *ranked) readStored(ctx context.Context, draws int) (isWhole bool, err error) {
	for i := range len(r.pack.Cases) * draws {
		line, _ := r.run(ctx, r.pack.Cases[i/draws], i%draws+1)
		if errors.Is(line.err, fs.ErrNotExist) {
			return false, nil
		}
		if line.err != nil {
			return false, errors.New(line.Error)
		}
		r.lines = append(r.lines, line)
	}
	return true, nil
}

func (r *ranked) run(ctx context.Context, c *step.Case, draw int) (rankLine, *stepCall) {
	s := r.step
	got := r.draw(ctx, draw, jsonl.StepInput{ID: c.Name, Input: c.Input})
	line := rankLine{
		Step: s.Name, Case: c.Name, Form: s.Form, Profile: r.target.Name, Model: r.target.Model, Draw: draw, Sealed: s.IsSealed,
		RecordedFaults: got.RecordedFaults, Answers: []rankAnswer{}, Error: got.Error, err: got.err,
	}
	for i := range got.Tries {
		line.add(&got.Tries[i].answer, got.Tries[i].Faults)
	}
	if got.Text != "" {
		line.add(&got.answer, nil)
	}
	switch {
	case line.err != nil:
	case !c.HasKey():
		line.NoKey = true
	default:
		line.holds = c.Holds(got.Text)
		line.FailedRows = c.Failed(got.Text)
		line.Passed = new(len(line.FailedRows) == 0)
	}
	call := r.stepCall(&got, c.Input, c.Data, r.lineups)
	call.Case, call.Kind, call.FailedRows = c.Name, c.Kind, line.FailedRows
	if r.isReal {
		line.reduce(got.Tries)
	}
	return line, call
}

func (l *rankLine) add(a *answer, faults []string) {
	l.Answers = append(l.Answers, rankAnswer{*a, a.latencyMs, faults})
}

// reduce leaves names and counts alone, for a pack with real data: no word that a model, a provider or a rule wrote.
func (l *rankLine) reduce(tries []try) {
	l.dropTexts()
	for i := range tries {
		l.Answers[i].Faults = tries[i].counted
	}
	l.RecordedFaults = slices.Clone(l.RecordedFaults) // the line of the call keeps the sentences
	for i := range l.RecordedFaults {
		l.RecordedFaults[i].Sentences = nil
	}
	var quoting *step.QuotingError
	switch {
	case l.Error == "":
	case l.err == nil:
		l.Error = fmt.Sprintf("no answer accepted, tries: %d", len(tries))
	case errors.Is(l.err, errUnstored):
		// It says where the answer is, and may hold it: it is paid for.
		fmt.Fprintf(os.Stderr, "\n%s\n", l.Error)
		l.Error = errUnstored.Error() + ", standard error says where it is"
	case errors.Is(l.err, step.ErrRule) && errors.As(l.err, &quoting):
		l.Error = fmt.Sprintf("%v: %s", step.ErrRule, quoting.Plain)
	case errors.As(l.err, &quoting):
		l.Error = "a call failed: " + quoting.Plain
	case errors.Is(l.err, context.DeadlineExceeded):
		l.Error = "a call failed: no answer in time"
	default:
		l.Error = "a call failed"
	}
}

func (l *rankLine) dropTexts() {
	for i := range l.Answers {
		l.Answers[i].Text = ""
	}
}
