package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/provider"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/store"
	"github.com/spf13/cobra"
)

func NewSubmitCmd() *cobra.Command {
	var (
		providerFlag string
		inputFile    string
		endpoint     string
		window       string
	)

	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Submit a batch to OpenAI or Anthropic",
		Long: `Submit JSONL input as a batch job. Returns immediately with the batch ID.
Use 'cheapshot status' to poll and 'cheapshot results' to download.

This is the non-blocking counterpart to 'cheapshot run'. Ideal for agents
that want to submit work and check back later.`,
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
			defer cancel()

			prov, err := config.ResolveProvider(providerFlag)
			if err != nil {
				return err
			}

			inputPath, displayName, cleanup, err := resolveInput(inputFile)
			if err != nil {
				return err
			}
			defer cleanup()

			db, err := store.Open(config.DBPath())
			if err != nil {
				return err
			}
			defer db.Close() //nolint:errcheck // best-effort cleanup

			fmt.Fprintf(os.Stderr, "Submitting to %s...\n", prov.Name())

			result, err := prov.Submit(ctx, inputPath, provider.SubmitOpts{
				Endpoint:         endpoint,
				CompletionWindow: window,
			})
			if err != nil {
				return err
			}

			batchDBID, recordErr := db.RecordSubmitted(prov.Name(), displayName, endpoint, result)
			if recordErr != nil {
				recordErr = runner.NotRecorded(prov.Name(), result.RemoteBatchID, recordErr)
			}

			out := map[string]any{
				"batch_id":      result.RemoteBatchID,
				"provider":      prov.Name(),
				"request_count": result.RequestCount,
				"local_id":      batchDBID,
			}
			if result.RemoteFileID != "" {
				out["file_id"] = result.RemoteFileID
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return errors.Join(enc.Encode(out), recordErr)
		},
	}

	cmd.Flags().StringVarP(&providerFlag, "provider", "p", "", "Provider: openai or anthropic (auto-detected from API keys)")
	cmd.Flags().StringVarP(&inputFile, "input", "i", "", "Input JSONL file (or - for stdin)")
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "OpenAI endpoint (default: /v1/chat/completions)")
	cmd.Flags().StringVar(&window, "completion-window", "", "Completion window (default: 24h)")
	_ = cmd.MarkFlagRequired("input")

	return cmd
}
