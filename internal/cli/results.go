package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/store"
	"github.com/spf13/cobra"
)

func NewResultsCmd() *cobra.Command {
	var (
		providerFlag string
		batchID      string
		outputFile   string
	)

	cmd := &cobra.Command{
		Use:   "results",
		Short: "Download batch results",
		Long: `Download the results of a batch that has ended.

Answers are written to FILE.partial, which is renamed to FILE at the end. When no
request succeeded and FILE already exists, FILE stays and the error lines are left
in FILE.partial; a download that breaks off leaves there what arrived. A download
that finds a FILE.partial refuses to start.

Exits non-zero when any submitted request did not succeed or has no result line,
or any result line is not a success, after the output is written.`,
		RunE: func(_ *cobra.Command, _ []string) error {
			if outputFile == "-" {
				return errors.New("results prints its summary on stdout, so -o needs a file, not -")
			}

			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
			defer cancel()

			prov, err := config.ResolveProvider(providerFlag)
			if err != nil {
				return err
			}

			db, err := store.Open(config.DBPath())
			if err != nil {
				return err
			}
			defer db.Close() //nolint:errcheck // best-effort cleanup

			batch, err := db.GetBatchByRemoteID(batchID)
			if err != nil {
				return err
			}

			fmt.Fprintf(os.Stderr, "Downloading results...\n")

			summary, err := prov.Results(ctx, batchID, outputFile)
			if err != nil {
				return err
			}

			// An accepted batch that could not be recorded is still paid for, so it is fetched all the same.
			submitted := summary.Total
			var unknown error
			if batch == nil {
				unknown = fmt.Errorf("the local database does not know batch %s: whether every request has its answer cannot be told", batchID)
			} else {
				submitted = batch.RequestCount
				_ = db.MarkDownloaded(batch.ID, summary.OutputPath, summary.Succeeded, summary.Failed)
			}

			result := runner.BatchResult(submitted, summary)
			out := map[string]any{
				"batch_id":    batchID,
				"provider":    prov.Name(),
				"output_file": result.OutputPath,
				"succeeded":   result.Succeeded,
				"failed":      result.Failed,
				"total":       result.Total,
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return errors.Join(enc.Encode(out), unknown, result.Err())
		},
	}

	cmd.Flags().StringVarP(&providerFlag, "provider", "p", "", "Provider: openai or anthropic")
	cmd.Flags().StringVarP(&batchID, "batch", "b", "", "Remote batch ID")
	cmd.Flags().StringVarP(&outputFile, "output", "o", "", "Output JSONL file path")
	_ = cmd.MarkFlagRequired("batch")
	_ = cmd.MarkFlagRequired("output")

	return cmd
}
