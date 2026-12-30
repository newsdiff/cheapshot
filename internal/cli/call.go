package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/step"
	"github.com/spf13/cobra"
)

// stepFlags are the flags that go with --step.
type stepFlags struct {
	dir, form, store, data string
	draw                   int
}

// load returns nil when no step is named.
func (f *stepFlags) load(ctx context.Context, cmd *cobra.Command) (*step.Step, error) {
	if !cmd.Flags().Changed("step") {
		for _, name := range []string{"form", "store", "draw", "data"} {
			if cmd.Flags().Changed(name) {
				return nil, fmt.Errorf("--%s goes with --step", name)
			}
		}
		return nil, nil
	}
	if f.dir == "" {
		return nil, errors.New("--step names no folder")
	}
	if err := checkData(f.data); err != nil {
		return nil, err
	}
	return step.Load(ctx, f.dir, f.form)
}

// guard refuses what real data may not be given to or kept in, and opens the store when one is named.
func (f *stepFlags) guard(cmd *cobra.Command, target *config.Target, s *step.Step, outputFile string) (*runner.Answers, error) {
	isReal := f.data == step.DataReal
	if s.IsRestricted && isReal {
		if err := target.CheckRestricted(); err != nil {
			return nil, err
		}
	}
	if isReal && outputFile != "" && outputFile != "-" {
		if err := runner.RefuseWorkTree(filepath.Dir(outputFile)); err != nil {
			return nil, fmt.Errorf("--output: %w", err)
		}
	}
	if !cmd.Flags().Changed("store") {
		return nil, nil
	}
	answers, err := runner.OpenAnswers(f.store, s, target.Name, isReal)
	if err != nil {
		return nil, fmt.Errorf("--store: %w", err)
	}
	return answers, nil
}

func NewCallCmd() *cobra.Command {
	var (
		lineupFile string
		tier       string
		profile    string
		flags      stepFlags
		chain      chainFlags
		inputFile  string
		outputFile string
		limit      limits
	)

	cmd := &cobra.Command{
		Use:   "call",
		Short: "Send prompts to the model a line-up file gives a tier or a profile",
		Long: `One request in, one answer out, the same for every model: a paid service, a
server that speaks the OpenAI format, or a command on this machine (claude, agy).

Name a tier or a profile of the line-up file, never a model. The file is --lineup, else the
lineup.yaml of the project this folder, or the step's or workflow's, lies in: the nearest
folder above that holds pipeline.yaml. It says which model that is and how it is reached:

  default: paid
  lineups:
    paid: {extraction: small, judgement: big}
    own:  {extraction: local, judgement: local, some-prompt: big}
  profiles:
    small: {model: model-name, call: claude-command, settings: {effort: low}}
    big:   {model: other-name, call: claude-command}
    local: {model: third-name, call: openai-compatible, connection: my-server,
            settings: {temperature: 0}}

A tier, extraction or judgement, is served by the profile the default line-up gives it, or the
line-up --use names. A line-up may also give a profile to a prompt by its name, which goes
before the prompt's tier, and to one form of a prompt as PROMPT.FORM, which goes before both; a
name that is neither in the project is refused. from: FILE at the top, a name beside the
line-up file or a path from the project's folder, takes over all that FILE says; it may be
added to, not repeated.
call is claude-command, agy-command, openai-service, openai-compatible or
anthropic-service. agy-command runs on macOS, and on Linux from 6.2. connection names a
provider of the configuration file, which holds the address, the key variable (the two services need
one), concurrency, timeout and max_tokens. A command takes no connection: its concurrency and
timeout stand in the same file under the provider named claude-command or agy-command. settings
change what the model answers: fields of every request, or for a command its flags by name,
{effort: high} for --effort high. They are part of what a stored answer is found by.

Input line:   {"id": "a", "prompt": "Translate to French.", "input": "Good morning"}
Output line:  {"id": "a", "model": "asked for", "reported_model": "...", "text": "...",
               "usage": {"input_tokens": 9, "output_tokens": 2}, "cost_usd": 0.002,
               "command_version": "..."}
A request that failed has "error". What the model did not report is left out.

--step DIR runs one form of the step in DIR/step.yaml, on the profile the line-up gives it
unless --profile names another. --form NAME says which, when it has more than one. The prompt,
the shape of the answer and the checks come from the folder:

Input line:   {"id": "a", "input": {...}}
Output line:  as above, with "recorded_faults", and "tries" when an answer was sent back

--store DIR keeps every answer in a file of its own the moment it arrives. An answer that
is there is not asked for again: it is judged anew and marked "from_store". It is found by
step, form, texts and description of the answer, input, profile, model, settings and --draw,
so a higher draw asks again. Of a command stopped at its time limit it keeps what was written until
then, in a folder that the error names.

--data says what the input is. On real data, the default, neither --store nor -o may lie in
a git work tree, and a step with reads_raw_articles: true is refused for the profiles that raw_articles
in the line-up names.

--workflow DIR runs a whole workflow, --chain NAME the chain of that name in the pipeline.yaml
of this folder or the nearest one above it. Both need --store and -o FILE. In a project DIR is
one that pipeline.yaml names. -i is one JSON object with the records taken, -o gets the one with
the records given, and beside it OUT.run.json says what was run, which model gave each answer
and what it used, and OUT.calls.jsonl gets a line for each call as it ends, like those of rank
--calls. Each prompt is asked as with --step, on the profile the line-up gives it: the
default line-up, or the one --use names.
When a prompt gets no accepted answer nothing but those lines is written. The next run asks only for what is
missing: what --store lacks, and once more, as its next draw, a call whose stored answers were
all refused.

Lines are written the moment they arrive, and -o FILE goes through FILE.partial, as
in the direct mode of run. At Ctrl+C or SIGTERM no new call is made and those in flight
finish; a second one ends them too. Exits non-zero when any request did not succeed: with 69 when
one failed because no call is served now, the sign-in missing or not accepted or the allowance
used up. Every further call would fail like it, so none is made to that profile.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requirePositive(cmd, "concurrency", "timeout", "draw"); err != nil {
				return err
			}
			signal.Ignore(syscall.SIGPIPE) // as in run
			ctx, end := runner.StopOnSignal()
			defer end()

			if chain.workflow != "" || chain.chain != "" {
				return chain.runChain(ctx, cmd, lineupFile, flags.store, flags.data, inputFile, outputFile, limit)
			}
			s, err := flags.load(ctx, cmd)
			if err != nil {
				return err
			}
			lineup, err := openLineup(lineupFile, cmp.Or(flags.dir, "."))
			if err != nil {
				return err
			}
			var target *config.Target
			switch {
			case profile != "":
				target, err = lineup.Target(profile)
			case s != nil:
				target, err = lineup.Serve(chain.use, s.Served())
			default:
				target, err = lineup.Serve(chain.use, config.Served{Tier: tier})
			}
			if err != nil {
				return err
			}
			limit.set(target)

			var answers *runner.Answers
			if s != nil {
				if answers, err = flags.guard(cmd, target, s, outputFile); err != nil {
					return err
				}
			}

			inputPath, _, cleanup, err := resolveInput(inputFile)
			if err != nil {
				return err
			}
			defer cleanup()

			var result *runner.RunResult
			if s != nil {
				result, err = runner.RunStep(ctx, target, s, answers, flags.draw, inputPath, outputFile)
			} else {
				result, err = runner.RunCalls(ctx, target, inputPath, outputFile)
			}
			if err != nil {
				return err
			}
			if outputFile != "" && outputFile != "-" {
				err = runner.PrintRunResult(target.Name, result)
			}
			return errors.Join(err, result.Err())
		},
	}

	cmd.Flags().StringVar(&lineupFile, "lineup", "", "Line-up file (default: lineup.yaml of the project)")
	cmd.Flags().StringVar(&tier, "tier", "", "Tier: extraction or judgement")
	cmd.Flags().StringVar(&profile, "profile", "", "Profile of the line-up file")
	cmd.Flags().StringVar(&flags.dir, "step", "", "Folder of a step to run")
	cmd.Flags().StringVar(&flags.form, "form", "", "Form of the step (default: the only one it has)")
	cmd.Flags().StringVar(&chain.workflow, "workflow", "", "Folder of a workflow to run")
	cmd.Flags().StringVar(&chain.chain, "chain", "", "Name of a chain in the project's pipeline.yaml to run")
	cmd.Flags().StringVar(&chain.use, "use", "", "Line-up that serves the call (default: the file's default)")
	cmd.Flags().StringVar(&flags.store, "store", "", "Folder that keeps every answer of a step or a workflow; one that is there is not asked for again")
	cmd.Flags().IntVar(&flags.draw, "draw", 1, "Number of the draw: the same input under another number is asked again")
	cmd.Flags().StringVar(&flags.data, "data", step.DataReal, "What the input of a step or a workflow is: real or invented")
	cmd.Flags().StringVarP(&inputFile, "input", "i", "-", "Input file (default: stdin)")
	cmd.Flags().StringVarP(&outputFile, "output", "o", "", "Output file (default: stdout)")
	cmd.Flags().IntVarP(&limit.concurrency, "concurrency", "c", 0, "Requests at a time (default: the connection's or the command's, else 10)")
	cmd.Flags().DurationVar(&limit.timeout, "timeout", 0, "Timeout of each request (default: the connection's or the command's, else 5m)")
	cmd.MarkFlagsOneRequired("tier", "profile", "step", "workflow", "chain")
	cmd.MarkFlagsMutuallyExclusive("tier", "profile")
	cmd.MarkFlagsMutuallyExclusive("tier", "step", "workflow", "chain")
	cmd.MarkFlagsMutuallyExclusive("profile", "use")

	return cmd
}
