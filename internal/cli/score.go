package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/paths"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/step"
	"github.com/spf13/cobra"
)

type scoreFlags struct {
	faults, page, lineupFile, store string

	isWriting, isAsking, isProving bool
	limit                          limits
}

func NewScoreCmd() *cobra.Command {
	var flags scoreFlags
	cmd := &cobra.Command{
		Use:   "score [RUN=]FILE... | score --prove [DIR]",
		Short: "Score the line-ups by the faults that the lines of calls show",
		Long: `Reads the lines of calls that rank --calls and every workflow run write, finds the faults they
show by scoring/faults.yaml of the project, and prints for each prompt a score of each line-up,
the winner, and the faults. Run it anywhere in the project.

A fault comes from the line itself (an answer sent back, a failed check, no answer), from the
key of a test case, or from a later prompt that reviews the answer. Lines with a case go into
one table, on the same inputs for every line-up; lines without one, of whole runs, into another,
the only one in which reviews count.

RUN names the whole run that a file is of. The files of one run have one name, also those of
another line-up on the same material: that is how runs are compared. Without RUN it is the
file's own name.

What cannot be compared is left out for every line-up, and named: a case one was not asked or
has no answer to through no fault of the model, a run one lacks or did not finish.

Referees. Where the line-up file names two profiles under referees and the project has the step
scoring/referee, both read each answer, in whole runs those of the reviewing prompts alone. Each
is given the instructions, the input, the answer in named parts and the kinds of fault to look
for, and nothing of who answered. What both find counts; what one finds is undecided, until a
person rules on it in scoring/rulings.yaml, for real data in rulings.yaml beside the page, or
beside the faults without one. Their answers are read from --store. No model is called without
--ask, which asks for those that are missing; until they are there a prompt has no winner, and
its row says "not judged yet" and how many.

--prove reads no lines: each referee reads the right and the wrong answer written by hand beside
every test case, or those of the prompts under DIR. It must find the case's kind in the wrong
one, and nothing heavy or medium in the right one. Prints what each got and missed, and exits
non-zero while anything is missed or not judged yet. No page is written before the proof on
every test case holds for the referees, their prompt, the table and the cases as they are.

--faults FILE gets a line for each fault, anew on every run; without it that is faults.jsonl
beside the first FILE. --write also writes the page, scoring/results.md of the project, --page FILE
to that file. With a line of real data nothing is written into a git work tree.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requirePositive(cmd, "concurrency", "timeout"); err != nil {
				return err
			}
			switch {
			case flags.isProving && len(args) > 1:
				return errors.New("--prove takes one folder, or none for every prompt")
			case !flags.isProving && len(args) == 0:
				return errors.New("score needs a file with the lines of calls")
			case cmd.Flags().Changed("page") && flags.page == "":
				return errors.New("--page names no file")
			case flags.isAsking && flags.store == "":
				return errors.New("--ask needs --store, which keeps what a referee answers")
			}
			signal.Ignore(syscall.SIGPIPE) // as in run
			ctx, end := runner.StopOnSignal()
			defer end()

			root, err := paths.ProjectOf(".")
			if err != nil {
				return err
			}
			if root == "" {
				return errors.New("score is of a project, a folder with pipeline.yaml: run it in one")
			}
			table, err := runner.LoadTable(root)
			if err != nil {
				return err
			}
			lineup, err := flags.loadLineup(root)
			if err != nil {
				return err
			}
			referees, err := flags.referees(ctx, root, table, lineup)
			if err != nil {
				return err
			}
			if flags.isProving {
				return flags.prove(ctx, referees, cmp.Or(strings.Join(args, ""), root))
			}
			return flags.score(ctx, root, table, lineup, referees, args)
		},
	}
	cmd.Flags().StringVar(&flags.faults, "faults", "", "File that gets a line for each fault (default: faults.jsonl beside the first FILE)")
	cmd.Flags().BoolVar(&flags.isWriting, "write", false, "Write the page, scoring/results.md of the project")
	cmd.Flags().StringVar(&flags.page, "page", "", "Write the page to this file")
	cmd.Flags().StringVar(&flags.lineupFile, "lineup", "", "Line-up file, which names the referees and token rates (default: lineup.yaml of the project)")
	cmd.Flags().StringVar(&flags.store, "store", "", "Folder that keeps every answer of a referee; one that is there is not asked for again")
	cmd.Flags().BoolVar(&flags.isAsking, "ask", false, "Ask the referees for what the store lacks")
	cmd.Flags().BoolVar(&flags.isProving, "prove", false, "Hold the referees to the answers written by hand beside the test cases")
	cmd.Flags().IntVarP(&flags.limit.concurrency, "concurrency", "c", 0, "With --ask: requests at a time to each referee (default: the connection's or the command's, else 10)")
	cmd.Flags().DurationVar(&flags.limit.timeout, "timeout", 0, "With --ask: timeout of each request (default: the connection's or the command's, else 5m)")
	cmd.MarkFlagsMutuallyExclusive("write", "page", "prove")
	cmd.MarkFlagsMutuallyExclusive("faults", "prove")
	return cmd
}

func (f *scoreFlags) loadLineup(root string) (*config.Lineup, error) {
	lineup, err := step.LoadLineup(root, f.lineupFile)
	if errors.Is(err, fs.ErrNotExist) && f.lineupFile == "" {
		return &config.Lineup{}, nil
	}
	return lineup, err
}

// referees returns nil when the project has none. Without a line-up file it can have none.
func (f *scoreFlags) referees(ctx context.Context, root string, table *step.FaultTable, lineup *config.Lineup) (*runner.Referees, error) {
	referees, err := runner.OpenReferees(ctx, root, table, lineup, f.store, f.isAsking, f.limit.set)
	if err == nil && referees == nil && (f.isAsking || f.isProving) {
		err = errors.New("the project has no referees: the line-up file names two profiles under referees, and " + step.RefereeFolder + " is the prompt they are asked")
	}
	return referees, err
}

func (f *scoreFlags) prove(ctx context.Context, referees *runner.Referees, under string) error {
	proof, err := referees.Prove(ctx, under, f.isAsking)
	if err != nil {
		return err
	}
	if _, err := fmt.Print(proof); err != nil {
		return err
	}
	return proof.Err()
}

func (f *scoreFlags) score(ctx context.Context, root string, table *step.FaultTable, lineup *config.Lineup, referees *runner.Referees, args []string) error {
	files := make([]runner.CallsFile, len(args))
	for i, arg := range args {
		files[i] = callsFile(arg)
	}
	page := f.page
	if f.isWriting {
		page = filepath.Join(root, step.ScoresFile)
	}
	faults := cmp.Or(f.faults, filepath.Join(filepath.Dir(files[0].Path), "faults.jsonl"))
	scores, err := runner.ReadCalls(table, files)
	if err != nil {
		return err
	}
	scores.SetLineup(lineup)
	for _, path := range []string{faults, page} {
		if err := refuseOutput(path, files, scores.IsReal); err != nil {
			return err
		}
	}
	if page != "" {
		if err := runner.CheckPage(ctx, root, table, referees); err != nil {
			return err
		}
	}
	rulings := filepath.Join(root, step.RulingsFile)
	if scores.IsReal {
		rulings = filepath.Join(filepath.Dir(cmp.Or(page, faults)), filepath.Base(rulings))
	}
	if err := scores.Score(ctx, referees, rulings, f.isAsking); err != nil {
		return err
	}
	fmt.Fprint(os.Stderr, scores.Notice())
	isPage := page != "" && scores.Unread == nil
	if isPage {
		if err := scores.WritePage(page); err != nil {
			return err
		}
	}
	if err := scores.WriteFaults(faults); err != nil {
		return err
	}
	if _, err := fmt.Print(scores.Page()); err != nil {
		return err
	}
	if page != "" && !isPage {
		return fmt.Errorf("no page is written: %w", scores.Unread)
	}
	return scores.Unread
}

// callsFile reads [RUN=]FILE. A path that is there is one, with whatever sign in it.
func callsFile(arg string) runner.CallsFile {
	name, path, isNamed := strings.Cut(arg, "=")
	if _, err := os.Stat(arg); err == nil || !isNamed {
		base := filepath.Base(arg)
		return runner.CallsFile{Path: arg, Run: strings.TrimSuffix(strings.TrimSuffix(base, filepath.Ext(base)), ".calls")}
	}
	return runner.CallsFile{Path: path, Run: name}
}

// refuseOutput keeps what is made from real data out of a repository, and the lines that were read from being written
// over.
func refuseOutput(path string, files []runner.CallsFile, isReal bool) error {
	if path == "" {
		return nil
	}
	if isReal {
		if err := runner.RefuseWorkTree(path); err != nil {
			return err
		}
	}
	there, err := os.Stat(path)
	if err != nil {
		return nil //nolint:nilerr // it is not there yet, or the write says what is wrong
	}
	for _, file := range files {
		if read, err := os.Stat(file.Path); err == nil && os.SameFile(there, read) {
			return fmt.Errorf("%s holds lines that are read", path)
		}
	}
	return nil
}
