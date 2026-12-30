package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/store"
	"github.com/spf13/cobra"
)

func NewRunCmd() *cobra.Command {
	var (
		providerFlag string
		inputFile    string
		outputFile   string
		endpoint     string
		window       string
		pollInterval time.Duration
		modeFlag     string
		concurrency  int
		timeout      time.Duration
	)

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Submit, poll, and download results in one command",
		Long: `Run a batch or direct LLM job end-to-end.

Modes:
  batch (default):  Upload to provider batch API, poll, download, at the provider's batch price.
  direct:           Send requests concurrently via chat API, and write each answer when it arrives.

The mode is set via --mode, provider config profile, or defaults to batch.
Only the profiles named openai and anthropic can run batches; every other
profile needs direct mode (e.g. DeepSeek, local servers).

The request body from prepare is forwarded verbatim — -p only resolves
transport (base_url, api_key, format, mode, concurrency). To change the
model, re-run prepare.

Direct mode writes each answer the moment it arrives, so the output is in
completion order: match answers to requests by custom_id, which must be present
and unique in the input. Batch results come back in any order too.

With -o, both modes write to FILE.partial and rename it to FILE at the end. It
stays FILE.partial when a direct run stopped before every request had its line, or
when no request succeeded and FILE already exists. An empty FILE.partial is removed.
A run that finds a FILE.partial refuses to start.

Answers that stdout, or a direct run's FILE, did not take are kept in a temporary
file that the error names.

Exits non-zero when any request or result line did not succeed, after the output is written.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requirePositive(cmd, "concurrency", "timeout", "poll-interval"); err != nil {
				return err
			}

			// By default a closed pipe behind stdout kills the process before it can say where the answers are.
			signal.Ignore(syscall.SIGPIPE)
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
			defer cancel()

			cfg, err := config.ResolveRunConfig(providerFlag, modeFlag, concurrency)
			if err != nil {
				return err
			}

			inputPath, displayName, cleanup, err := resolveInput(inputFile)
			if err != nil {
				return err
			}
			defer cleanup()

			stdoutMode := outputFile == "" || outputFile == "-"
			actualOutput := outputFile
			if stdoutMode && cfg.Mode != "direct" {
				tmpDir, err := os.MkdirTemp("", "cheapshot-output-*")
				if err != nil {
					return err
				}
				// Not RemoveAll: a download that broke off leaves its .partial file here.
				defer os.Remove(tmpDir) //nolint:errcheck // best-effort cleanup
				actualOutput = filepath.Join(tmpDir, "output.jsonl")
			}

			var r runner.Runner

			if timeout > 0 {
				cfg.Timeout = timeout
			}

			switch cfg.Mode {
			case "direct":
				r = runner.NewDirectRunner(cfg.APIKey, cfg.BaseURL, cfg.Format, cfg.Concurrency, cfg.Timeout)
			default:
				db, err := store.Open(config.DBPath())
				if err != nil {
					return err
				}
				defer db.Close() //nolint:errcheck // best-effort cleanup
				r = runner.NewBatchRunner(cfg.BatchProvider(), db, displayName)
			}

			result, err := r.Run(ctx, inputPath, actualOutput, runner.RunOpts{
				Endpoint:         endpoint,
				CompletionWindow: window,
				PollInterval:     pollInterval,
			})
			if err != nil {
				return err
			}

			switch {
			case !stdoutMode:
				err = runner.PrintRunResult(cfg.Name, result)
			case actualOutput != outputFile && result.OutputPath != "":
				err = moveToStdout(result.OutputPath)
			}
			return errors.Join(err, result.Err())
		},
	}

	cmd.Flags().StringVarP(&providerFlag, "provider", "p", "", "Provider name (openai, anthropic, or a config profile)")
	cmd.Flags().StringVarP(&inputFile, "input", "i", "", "Input JSONL file (or - for stdin)")
	cmd.Flags().StringVarP(&outputFile, "output", "o", "", "Output JSONL file (default: stdout)")
	cmd.Flags().StringVar(&endpoint, "endpoint", "", "OpenAI endpoint")
	cmd.Flags().StringVar(&window, "completion-window", "", "Completion window")
	cmd.Flags().DurationVar(&pollInterval, "poll-interval", runner.DefaultPollInterval, "Poll interval (batch mode)")
	cmd.Flags().StringVar(&modeFlag, "mode", "", "Execution mode: batch or direct")
	cmd.Flags().IntVarP(&concurrency, "concurrency", "c", 0, "Concurrent requests (direct mode, default 10)")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Timeout of each HTTP call: a request in direct mode; an upload, a poll or a download in batch mode (default 5m)")
	_ = cmd.MarkFlagRequired("input")

	return cmd
}

// requirePositive refuses only what was typed: a flag that was not given is zero too.
func requirePositive(cmd *cobra.Command, flags ...string) error {
	for _, name := range flags {
		f := cmd.Flags().Lookup(name)
		if v := f.Value.String(); f.Changed && (v == "0" || v == "0s" || strings.HasPrefix(v, "-")) {
			return fmt.Errorf("--%s %s is not above zero", name, v)
		}
	}
	return nil
}

func moveToStdout(path string) error {
	f, err := os.Open(path)
	if err == nil {
		_, err = io.Copy(os.Stdout, f)
		_ = f.Close()
	}
	if err != nil {
		return fmt.Errorf("writing to stdout: %w; the result lines are in %s", err, path)
	}
	_ = os.Remove(path)
	return nil
}

func resolveInput(inputFile string) (path, displayName string, cleanup func(), err error) {
	if inputFile != "-" {
		abs, _ := filepath.Abs(inputFile)
		return abs, abs, func() {}, nil
	}
	tmpFile, err := os.CreateTemp("", "cheapshot-input-*.jsonl")
	if err != nil {
		return "", "", nil, err
	}
	if _, err := tmpFile.ReadFrom(os.Stdin); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
		return "", "", nil, err
	}
	_ = tmpFile.Close()
	return tmpFile.Name(), "(stdin)", func() { _ = os.Remove(tmpFile.Name()) }, nil
}
