package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/output"
	"github.com/newsdiff/cheapshot/internal/step"
)

// stepCall is one call of a step, its retries included, for a reader who has this line alone.
type stepCall struct {
	Step string `json:"step"`
	Form string `json:"form"`
	Case string `json:"case,omitempty"`
	Kind string `json:"kind,omitempty"` // of the fault that a failed row of the case's key is
	step.Asked
	Lineup         []string             `json:"lineup,omitempty"`
	Draw           int                  `json:"draw"`
	Version        int                  `json:"version"`
	Prompt         string               `json:"prompt"` // the form's fingerprint
	Data           string               `json:"data"`
	OwnVersion     string               `json:"cheapshot_version"` // "" of a line written before it was kept
	CommandVersion string               `json:"command_version,omitempty"`
	FromStore      bool                 `json:"from_store"`
	Usage          *step.Usage          `json:"usage,omitempty"`
	CostUSD        *float64             `json:"cost_usd,omitempty"`
	Input          json.RawMessage      `json:"input"`
	Answer         json.RawMessage      `json:"answer,omitempty"`
	SentBack       [][]string           `json:"sent_back"`
	RecordedFaults []step.RecordedFault `json:"recorded_faults,omitzero"`
	FailedRows     []string             `json:"failed_rows,omitzero"`
	Error          string               `json:"error,omitempty"`
	Missing        string               `json:"missing,omitempty"` // how there came to be no answer; "" beside any other error
	Trace          string               `json:"trace,omitempty"`   // the folder with what a late command had written

	isMade bool // false when a stop came before its first answer was asked for
}

func (l *lane) stepCall(got *callLine, input json.RawMessage, data string, lineup []string) *stepCall {
	s := l.step
	c := &stepCall{
		Step: s.Name, Form: s.Form, Asked: askedOf(l.target), Lineup: lineup, Draw: got.Draw, Version: s.Version, Prompt: s.Fingerprint(),
		Data: data, Input: input, SentBack: [][]string{}, RecordedFaults: got.RecordedFaults, Error: got.Error,
	}
	for i := range got.Tries {
		c.SentBack = append(c.SentBack, got.Tries[i].Faults)
		c.Usage = c.Usage.Add(got.Tries[i].Usage)
		c.CostUSD = addCost(c.CostUSD, got.Tries[i].CostUSD)
	}
	c.Usage = c.Usage.Add(got.Usage)
	c.CostUSD = addCost(c.CostUSD, got.CostUSD)
	last, isStopped := &got.answer, errors.Is(got.err, errStopped)
	c.isMade = !isStopped || len(got.Tries) > 0
	switch n := len(got.Tries); {
	case got.Error == "":
		c.Answer = json.RawMessage(got.Text)
	case n > 0 && (got.err == nil || isStopped): // the last answer was refused, and not sent back
		last, c.SentBack = &got.Tries[n-1].answer, c.SentBack[:n-1]
		if isStopped {
			c.Error += "; the last answer was not sent back: " + strings.Join(got.Tries[n-1].Faults, "; ")
		}
	}
	switch late := (lateError{}); {
	case errors.As(got.err, &late):
		c.Missing = step.MissingLate
		if late.trace != nil {
			c.Trace = late.trace.dir
		}
	case errors.Is(got.err, ErrUnserved):
		c.Missing = step.MissingUnserved
	case got.err == nil && got.Error != "" && len(got.Tries) > 0:
		c.Missing = step.MissingRefused
	}
	c.CommandVersion = last.Version
	c.FromStore = last.FromStore && !got.hasNewTry()
	if last.FromStore { // the profile may be another by now
		c.Maker, c.Call = last.maker, last.call
	}
	return c
}

func askedOf(t *config.Target) step.Asked {
	return step.Asked{Profile: t.Name, Model: t.Model, Maker: t.Maker, Call: t.Call, Settings: json.RawMessage(t.SettingsText())}
}

func addCost(a, b *float64) *float64 {
	if b == nil {
		return a
	}
	sum := *b
	if a != nil {
		sum += *a
	}
	return &sum
}

// hasNewTry says that this run asked for an answer that was then refused.
func (l *callLine) hasNewTry() bool {
	return slices.ContainsFunc(l.Tries, func(t try) bool { return !t.FromStore })
}

// callFile takes the line of each call as it ends. It is written in place, not through a .partial: a stopped run leaves
// its lines, and the answers are in the store. A nil one takes nothing.
type callFile struct {
	path    string
	version string // of cheapshot, for every line
	mu      sync.Mutex
	file    *os.File
	err     error // the first line that could not be written
}

// newCallFile writes nothing yet, so that a run refused later leaves the lines of the one before.
func newCallFile(path, version string, isReal bool) (*callFile, error) {
	if isReal {
		if err := RefuseWorkTree(path); err != nil {
			return nil, err
		}
	}
	return &callFile{path: path, version: version}, output.Check(path)
}

// open empties the file, once.
func (c *callFile) open() (err error) {
	if c != nil && c.file == nil {
		c.file, err = os.Create(c.path)
	}
	return err
}

func (c *callFile) write(call *stepCall) error {
	if c == nil || !call.isMade {
		return nil
	}
	call.OwnVersion = c.version
	line, err := json.Marshal(call)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil && c.err == nil {
		_, err = c.file.Write(append(line, '\n'))
	}
	if err != nil && c.err == nil {
		c.err = fmt.Errorf("writing the line of a call: %w", err)
	}
	return c.err
}

func (c *callFile) close() error {
	if c == nil || c.file == nil {
		return nil
	}
	if err := c.file.Close(); c.err == nil {
		c.err = err
	}
	return c.err
}
