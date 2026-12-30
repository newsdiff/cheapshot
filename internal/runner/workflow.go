package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/output"
	"github.com/newsdiff/cheapshot/internal/step"
)

// RunChain runs a workflow, or a chain of them, each form of a prompt on its target, and writes what it hands back to
// outputPath and what was done beside it. What must be refused is refused before the first call. When a call has no
// accepted answer nothing but the lines of the calls is written: the answers are in the store, and the next run asks only
// for what it lacks. version is that of cheapshot, for the lines and the record.
func RunChain(ctx context.Context, chain *step.Chain, targets map[*step.Step]*config.Target, store string, isReal bool, inputPath, outputPath, version string) error {
	lanes, versions := make(map[*step.Step]*lane), new(versions)
	lineup := ""
	for _, s := range chain.Prompts() {
		target := targets[s]
		lineup = target.Lineup
		var err error
		if lanes[s], err = openLane(s, target, store, isReal, fenceFault(), versions); err != nil {
			return err
		}
	}
	if isReal {
		if err := RefuseWorkTree(filepath.Dir(outputPath)); err != nil {
			return fmt.Errorf("--output: %w", err)
		}
	}
	input, err := os.ReadFile(inputPath)
	if err != nil {
		return err
	}
	beside := strings.TrimSuffix(outputPath, ".json")
	runPath, data := beside+".run.json", step.DataInvented
	if isReal {
		data = step.DataReal
	}
	file, err := newCallFile(beside+".calls.jsonl", version, isReal)
	if err != nil {
		return fmt.Errorf("--output: %w", err)
	}
	for _, path := range []string{outputPath, runPath} {
		if err := output.Check(path); err != nil {
			return err
		}
	}

	given, did, err := chain.Run(ctx, input, func(ctx context.Context, calls []step.Call) ([]step.Answered, error) {
		if err := file.open(); err != nil {
			return nil, err
		}
		return ask(ctx, lanes, calls, file, data)
	})
	if err == nil {
		err = file.open() // when no call was made, the lines of an earlier run go
	}
	if closeErr := file.close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	record, _ := json.Marshal(struct {
		Version   string              `json:"cheapshot_version"`
		Lineup    string              `json:"lineup"`
		Workflows []*step.WorkflowRun `json:"workflows"`
	}{version, lineup, did})
	return errors.Join(writeWhole(outputPath, given), writeWhole(runPath, record))
}

// ask makes the calls of one step side by side, those of each profile within its own bound, and writes a line to file for
// each draw. One that ends without an accepted answer starts no new one. It names every failure: each may say where an
// answer is that the store did not take.
func ask(ctx context.Context, lanes map[*step.Step]*lane, calls []step.Call, file *callFile, data string) ([]step.Answered, error) {
	byProfile := make(map[string][]int) // the forms of a prompt may have two
	for i := range calls {
		name := lanes[calls[i].Step].target.Name
		byProfile[name] = append(byProfile[name], i)
	}
	lines := make([]callLine, len(calls))
	replies := make([][]step.Reply, len(calls)) // of every draw, where lines keeps the last
	sending, stop := context.WithCancel(ctx)
	defer stop()
	call := func(i int) error {
		l := lanes[calls[i].Step]
		for draw := 1; draw == 1 || lines[i].isRefusedBefore(); draw++ {
			lines[i] = l.draw(ctx, draw, jsonl.StepInput{Input: calls[i].Input})
			replies[i] = append(replies[i], lines[i].replies()...)
			if err := file.write(l.stepCall(&lines[i], calls[i].Input, data, []string{l.target.Lineup})); err != nil {
				stop()
				return err
			}
		}
		err := lines[i].failure()
		if err != nil {
			stop()
		}
		return err
	}
	var side sync.WaitGroup
	for name, asked := range byProfile {
		target := lanes[calls[asked[0]].Step].target
		fmt.Fprintf(os.Stderr, "Prompt %s (profile=%s, model=%s, calls=%d, concurrency=%d, timeout=%s)...\n",
			calls[0].Prompt, name, target.Model, len(asked), target.Concurrency, target.Timeout)
		side.Go(func() {
			forEach(sending, stop, name+" "+calls[0].Prompt, len(asked), target.Concurrency, func(n int) error { return call(asked[n]) })
		})
	}
	side.Wait()

	var failed []error
	answers := make([]step.Answered, len(calls))
	for i := range lines {
		form := calls[i].Step.Form
		if err := lines[i].failure(); err != nil {
			failed = append(failed, fmt.Errorf("%s, form %s, call %d of %d: %w", calls[i].Prompt, form, i+1, len(calls), err))
		}
		answers[i] = step.Answered{
			Form: form, Draw: lines[i].Draw, Tries: len(lines[i].Tries) + 1, RecordedFaults: lines[i].RecordedFaults, Replies: replies[i],
			Text:  lines[i].Text,
			Asked: new(askedOf(lanes[calls[i].Step].target)),
		}
	}
	return answers, errors.Join(append(failed, file.err, context.Cause(ctx))...)
}

// replies returns what every answer of the draw used, the accepted one last.
func (l *callLine) replies() []step.Reply {
	var all []step.Reply
	add := func(a *answer) {
		all = append(all, step.Reply{Draw: l.Draw, ReportedModel: a.ReportedModel, Usage: a.Usage, CostUSD: a.CostUSD, Version: a.Version, LatencyMs: a.latencyMs, FromStore: a.FromStore})
	}
	for i := range l.Tries {
		add(&l.Tries[i].answer)
	}
	if l.Error == "" {
		add(&l.answer)
	}
	return all
}

// isRefusedBefore says that no answer was accepted and none was asked for: every one came from the store.
func (l *callLine) isRefusedBefore() bool {
	return len(l.Tries) > 0 && l.Error != "" && l.err == nil && !l.hasNewTry()
}

// writeWhole writes a JSON text for a reader, under its name only once it is whole.
func writeWhole(path string, text []byte) error {
	var out bytes.Buffer
	if err := json.Indent(&out, text, "", " "); err != nil {
		return err
	}
	out.WriteByte('\n')
	f, err := output.Create(path)
	if err != nil {
		return err
	}
	_, err = f.Write(out.Bytes())
	_, finishErr := output.Finish(f, path, err == nil, err == nil)
	return errors.Join(err, finishErr)
}
