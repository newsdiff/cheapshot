package runner

import (
	"context"
	"fmt"
	"strings"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// try is an answer that was sent back, or the last one before the step gave up.
type try struct {
	answer
	Faults []string `json:"faults"`

	counted []string // the faults by name and count, for a reader who may see no word of the answer
}

// lane is how one form of a step is asked. Without a store, stored is nil; without a caller, answers are only read from it.
type lane struct {
	step   *step.Step
	target *config.Target
	caller caller
	stored *Answers
}

// openLane refuses, before any call, what may not be asked or whose answers may not be kept.
func openLane(s *step.Step, target *config.Target, store string, isReal bool, noFence error, versions *versions) (*lane, error) {
	l, err := openStored(s, target, store, isReal)
	if err != nil {
		return nil, err
	}
	l.caller, err = newCaller(target, s.Answer, noFence, versions)
	return l, err
}

// openStored asks nothing of this machine: a profile it cannot call has answers from another.
func openStored(s *step.Step, target *config.Target, store string, isReal bool) (*lane, error) {
	if isReal && s.IsRestricted {
		if err := target.CheckRestricted(); err != nil {
			return nil, err
		}
	}
	stored, err := OpenAnswers(store, s, target.Name, isReal)
	if err != nil {
		return nil, fmt.Errorf("--store: %w", err)
	}
	return &lane{step: s, target: target, stored: stored}, nil
}

// RunStep sends every line of the input through one form of a step. Without a store, answers is nil.
func RunStep(ctx context.Context, target *config.Target, s *step.Step, answers *Answers, draw int, inputPath, outputPath string) (*RunResult, error) {
	return runLines(ctx, target, s.Answer, inputPath, outputPath, jsonl.ReadStepInputs, func(c caller, item jsonl.StepInput) callLine {
		l := lane{s, target, c, answers}
		return l.draw(ctx, draw, item)
	})
}

func (l *lane) draw(ctx context.Context, draw int, item jsonl.StepInput) callLine {
	c, s := l.caller, l.step
	if l.stored != nil {
		limit, _ := l.target.MaxTokens.(float64)
		key := answerKey{Step: s.Name, Form: s.Form, Profile: l.target.Name, Model: l.target.Model, Settings: l.target.SettingsText(), Draw: draw}
		c = &storedCaller{c, l.stored, string(s.Answer), key, l.target, limit}
	}
	line := answerStep(ctx, c, s, item)
	line.Draw, line.Sealed = draw, new(s.IsSealed)
	return line
}

func answerStep(ctx context.Context, c caller, s *step.Step, item jsonl.StepInput) callLine {
	line := callLine{ID: item.ID}
	if err := s.CheckInput(item.Input); err != nil {
		line.Error = err.Error()
		return line
	}
	prompt, input := s.Texts(item.Input)
	for {
		a, err := c.call(ctx, jsonl.Call{ID: item.ID, Prompt: prompt, Input: input})
		a.Text = withoutThinking(a.Text)
		var judged step.Judged
		if err == nil && a.fault == "" {
			judged, err = s.Judge(inFlight(ctx), item.Input, a.Text)
		}
		faults, counted := judged.Faults, judged.Counted
		switch {
		case a.fault != "":
			faults, counted = []string{a.fault}, []string{a.fault}
		case err != nil:
			line.answer, line.Error, line.err = a, err.Error(), err
			return line
		case len(faults) == 0:
			line.answer, line.RecordedFaults = a, judged.Recorded
			line.Text = judged.Text
			return line
		}
		line.Tries = append(line.Tries, try{a, faults, counted})
		if len(line.Tries) > s.Retries {
			line.Error = fmt.Sprintf("no answer accepted, tries: %d, the last: %s", len(line.Tries), strings.Join(faults, "; "))
			return line
		}
		prompt, input = s.RetryTexts(item.Input, faults, a.Text)
	}
}

// withoutThinking takes away a block at the start alone: the same tags inside an answer are its text.
func withoutThinking(text string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "<think>")
	if !ok {
		return text
	}
	if _, after, ok := strings.Cut(rest, "</think>"); ok {
		return strings.TrimSpace(after)
	}
	return text
}
