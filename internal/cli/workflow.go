package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/paths"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/step"
	"github.com/spf13/cobra"
)

// chainFlags are the flags that go with --workflow and --chain.
type chainFlags struct{ workflow, chain, use string }

// runChain runs a workflow, or a chain of the project around this folder.
func (f *chainFlags) runChain(ctx context.Context, cmd *cobra.Command, lineupFile, store, data, inputFile, outputFile string, limit limits) error {
	for _, name := range []string{"profile", "draw", "form"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("--%s does not go with --workflow or --chain", name)
		}
	}
	if store == "" || outputFile == "" || outputFile == "-" {
		return errors.New("--workflow and --chain need --store and -o, each with a path")
	}
	if err := checkData(data); err != nil {
		return err
	}
	var chain *step.Chain
	var err error
	if f.workflow != "" {
		chain, err = step.LoadWorkflow(ctx, f.workflow)
	} else {
		chain, err = step.LoadChain(ctx, ".", f.chain)
	}
	if err != nil {
		return err
	}
	lineup, err := openLineup(lineupFile, cmp.Or(f.workflow, "."))
	if err != nil {
		return err
	}
	targets := make(map[*step.Step]*config.Target)
	for _, s := range chain.Prompts() {
		if targets[s], err = lineup.Serve(f.use, s.Served()); err != nil {
			return err
		}
		limit.set(targets[s])
	}
	inputPath, _, cleanup, err := resolveInput(inputFile)
	if err != nil {
		return err
	}
	defer cleanup()
	return runner.RunChain(ctx, chain, targets, store, data == step.DataReal, inputPath, outputFile, cmd.Root().Version)
}

// openLineup reads the line-up file named, or lineup.yaml of the project that dir lies in.
func openLineup(file, dir string) (*config.Lineup, error) {
	root, err := paths.ProjectOf(dir)
	if err != nil {
		return nil, err
	}
	if file == "" && root == "" {
		return nil, fmt.Errorf("--lineup is needed: %s lies in no project, a folder with pipeline.yaml, whose lineup.yaml would be read", dir)
	}
	return step.LoadLineup(root, file)
}

// limits are --concurrency and --timeout, zero for what the configuration says.
type limits struct {
	concurrency int
	timeout     time.Duration
}

func (l *limits) set(target *config.Target) {
	target.Concurrency = cmp.Or(l.concurrency, target.Concurrency)
	target.Timeout = cmp.Or(l.timeout, target.Timeout)
}

func checkData(data string) error {
	if data != step.DataReal && data != step.DataInvented {
		return fmt.Errorf("--data must be %s or %s, not %q", step.DataReal, step.DataInvented, data)
	}
	return nil
}

func NewTestCmd() *cobra.Command {
	var isWriting bool
	cmd := &cobra.Command{
		Use:   "test [WORKFLOW_DIR]",
		Short: "Test a project of workflows without a model",
		Long: `Run it anywhere in the project, the folder that holds pipeline.yaml. It holds that file and
every workflow it names to their rules, and runs every whole run, a file tests/runs/RUN.json, on
the answers stored in it, a second time where the file says so. It loads every test case of
every prompt, a folder tests/prompts/PROMPT/FORM/CASE, and lineup.yaml. Where the project has scoring/faults.yaml it holds
that table to its rules, and the kind of every test case to the table; where it has referees,
their prompt, which must be sealed. Of the answers written by hand
beside a test case, right-answer.json must pass the step's own checks and the case's key, and
wrong-answer.json must fail the key. No model is ever
called. With a folder it does so for that workflow alone, without lineup.yaml.

A workflow.yaml in the project that pipeline.yaml does not name is a failure, and so are a
workflow and a chain without a whole run and the test cases of a prompt that the project does not
have. A folder with a pipeline.yaml of its own is another project and is left out.

--write also writes the pages made from the project's files: README.md in each workflow's
folder, and the diagram in the project's README.md, between the lines
<!-- diagram: start --> and <!-- diagram: end -->. The diagram is one column of boxes, the prompts and
the private work, without the fixed rules; an arrow leads from one entry of pipeline.yaml to the next
where one of the two is private or the second has only_when. Without it a page that is not what
would be written now is a failure. ranking.md is written by rank, and what is behind there gets a notice
and is no failure, because measuring takes a model and a page may be behind while it runs: a
page without figures for the present version of its prompt, one whose figures are of other test
cases than those that lie there now, and a figure that the project's page and the prompt's do
not share. So does a file named under cases_rest_on in a step.yaml that has changed since the
prompt was sealed.

It names each failure and goes on, writes a line for each kind, and exits non-zero when
anything failed.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return step.Test(ctx, ".", strings.Join(args, ""), isWriting, os.Stdout)
		},
	}
	cmd.Flags().BoolVar(&isWriting, "write", false, "Write the README.md of each workflow and the diagram of the project")
	return cmd
}
