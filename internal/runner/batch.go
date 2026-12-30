package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/newsdiff/cheapshot/internal/output"
	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/store"
)

type BatchRunner struct {
	provider    provider.Provider
	db          *store.Store
	displayName string
}

func NewBatchRunner(prov provider.Provider, db *store.Store, displayName string) *BatchRunner {
	return &BatchRunner{provider: prov, db: db, displayName: displayName}
}

func (r *BatchRunner) Run(ctx context.Context, inputPath, outputPath string, opts RunOpts) (*RunResult, error) {
	if err := output.Check(outputPath); err != nil {
		return nil, err
	}

	fmt.Fprintf(os.Stderr, "Submitting to %s...\n", r.provider.Name())

	endpoint := opts.Endpoint
	window := opts.CompletionWindow

	result, err := r.provider.Submit(ctx, inputPath, provider.SubmitOpts{
		Endpoint:         endpoint,
		CompletionWindow: window,
	})
	if err != nil {
		return nil, err
	}

	fmt.Fprintf(os.Stderr, "Batch %s submitted (%d requests)\n", result.RemoteBatchID, result.RequestCount)

	batchDBID, err := r.db.RecordSubmitted(r.provider.Name(), r.displayName, endpoint, result)
	if err != nil {
		return nil, NotRecorded(r.provider.Name(), result.RemoteBatchID, err)
	}

	return r.pollAndDownload(ctx, batchDBID, result.RemoteBatchID, outputPath, result.RequestCount, opts.PollInterval)
}

func (r *BatchRunner) pollAndDownload(ctx context.Context, batchDBID int64, remoteBatchID, outputPath string, submitted int, pollInterval time.Duration) (*RunResult, error) {
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	start := time.Now()
	for {
		status, err := r.provider.Status(ctx, remoteBatchID)
		if ctx.Err() != nil {
			return nil, r.interrupted(remoteBatchID)
		}
		if err != nil {
			return nil, err
		}

		_ = r.db.UpdatePollStatus(batchDBID, status.Raw)

		elapsed := time.Since(start).Truncate(time.Second)
		fmt.Fprintf(os.Stderr, "Polling... %s (%d/%d completed, %s elapsed)\n", status.Raw, status.Succeeded+status.Failed, status.Total, elapsed)

		if status.Terminal {
			_ = r.db.MarkCompleted(batchDBID, status.Succeeded, status.Failed)

			fmt.Fprintf(os.Stderr, "Downloading results...\n")
			summary, err := r.provider.Results(ctx, remoteBatchID, outputPath)
			if err != nil && ctx.Err() != nil {
				return nil, errors.Join(err, r.interrupted(remoteBatchID))
			}
			if err != nil {
				return nil, err
			}

			_ = r.db.MarkDownloaded(batchDBID, summary.OutputPath, summary.Succeeded, summary.Failed)

			fmt.Fprintf(os.Stderr, "Done. %d succeeded, %d failed. Results: %s\n", summary.Succeeded, summary.Failed, cmp.Or(summary.OutputPath, "none"))

			return BatchResult(submitted, summary), nil
		}

		select {
		case <-ctx.Done():
			return nil, r.interrupted(remoteBatchID)
		case <-time.After(pollInterval):
		}
	}
}

func (r *BatchRunner) interrupted(remoteBatchID string) error {
	return fmt.Errorf("interrupted: %s", howToFetch(r.provider.Name(), remoteBatchID))
}

// NotRecorded is the error for a batch the provider accepted and the local database did not take.
func NotRecorded(providerName, remoteBatchID string, err error) error {
	return fmt.Errorf("writing to the local database: %w; %s", err, howToFetch(providerName, remoteBatchID))
}

func howToFetch(providerName, remoteBatchID string) string {
	return fmt.Sprintf("batch %[1]s goes on at %[2]s; once it has ended, fetch it with: cheapshot results -p %[2]s -b %[1]s -o FILE",
		remoteBatchID, providerName)
}

func PrintRunResult(providerName string, result *RunResult) error {
	out := map[string]any{
		"provider":    providerName,
		"output_file": result.OutputPath,
		"succeeded":   result.Succeeded,
		"failed":      result.Failed,
		"total":       result.Total,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
