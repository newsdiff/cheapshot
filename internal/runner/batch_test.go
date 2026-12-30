package runner

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/store"
	_ "modernc.org/sqlite"
)

type endlessBatch struct {
	provider.Provider
	polls int
}

func (b *endlessBatch) Name() string { return "openai" }

func (b *endlessBatch) Submit(context.Context, string, provider.SubmitOpts) (*provider.SubmitResult, error) {
	return &provider.SubmitResult{RemoteBatchID: "b1", RequestCount: 1}, nil
}

func (b *endlessBatch) Status(context.Context, string) (*provider.BatchStatus, error) {
	b.polls++
	return &provider.BatchStatus{Raw: "in_progress"}, nil
}

func TestBatchRunner_PollIntervalNotSetUsesTheDefault(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "cheapshot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // best-effort cleanup
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	batch := &endlessBatch{}
	if _, err := NewBatchRunner(batch, db, "in").Run(ctx, "in", filepath.Join(t.TempDir(), "out"), RunOpts{}); err == nil {
		t.Error("expected the interruption error")
	}
	if batch.polls != 1 {
		t.Errorf("polled %d times in 200ms, want once", batch.polls)
	}
}
