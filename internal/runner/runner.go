package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/newsdiff/cheapshot/internal/provider"
)

const DefaultPollInterval = 15 * time.Second

type Runner interface {
	Run(ctx context.Context, inputPath, outputPath string, opts RunOpts) (*RunResult, error)
}

type RunOpts struct {
	Endpoint         string
	CompletionWindow string
	PollInterval     time.Duration
}

type RunResult struct {
	Succeeded  int
	Failed     int
	Total      int
	OutputPath string

	isUnserved bool
}

// BatchResult counts against what was submitted or what came back, whichever is more: a request
// may have no result line, and a file may hold more lines than there were requests. Answers beyond
// the number submitted are no successes: some of them answer nothing that was sent.
func BatchResult(submitted int, summary *provider.ResultSummary) *RunResult {
	return &RunResult{
		Succeeded:  min(submitted, summary.Succeeded),
		Failed:     summary.Failed,
		Total:      max(submitted, summary.Total),
		OutputPath: summary.OutputPath,
	}
}

func (r *RunResult) Err() error {
	if r.Failed == 0 && r.Succeeded >= r.Total {
		return nil
	}
	err := fmt.Errorf("%d of %d requests did not succeed", r.Total-r.Succeeded, r.Total)
	if r.isUnserved {
		err = fmt.Errorf("%w: %w", err, ErrUnserved)
	}
	return err
}
