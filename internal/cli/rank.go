package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/paths"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/newsdiff/cheapshot/internal/step"
	"github.com/spf13/cobra"
)

type rankFlags struct {
	lineupFile, use, store, calls, pack, form, caseName, ranking string

	profiles  []string
	draws     int
	isWriting bool
	limit     limits
}

func NewRankCmd() *cobra.Command {
	var flags rankFlags

	cmd := &cobra.Command{
		Use:   "rank [DIR]",
		Short: "Score the profiles of a line-up file on the prompts' test cases",
		Long: `Runs every test case of every prompt of the project once per profile, scores each answer by
the case's own key, and writes a line for each case, profile and draw. The project is the
nearest folder, this one or one above it, that holds pipeline.yaml. With DIR, the folder of a
group, a workflow or a prompt, it runs the prompts under it alone. DIR may also be a step in no
project. With the folder of one prompt, --form and --case run a part of its cases, such as one
while a wording is tried, and --pack names another folder of cases.

Each form of a prompt is run on the profiles that the line-ups give it, side by side; one that
two line-ups share is asked once. --use runs the profile of one line-up, --profile the profiles
named instead, of a line-up or not. The line-up file is --lineup, else the project's lineup.yaml.

A case is a folder tests/prompts/PROMPT/FORM/CASE of the project, or FORM/CASE in the one that
--pack names, with its input and case.yaml, which holds case, step,
form, data (real or invented), language, input (the file), fault (what the case tests),
expect, the rows of its key: checks as in step.yaml, without on_fail, and kind, the name of the
fault that a wrong answer is, needed where the project has a table of faults. A case passes when every row holds on the answer that was kept;
without a kept answer it fails. A real case may lack fault and expect: the step's own checks
alone judge it, its lines say "no_key" in place of "passed", and no page is written of it.

Each draw is one run of the step as in call --step, with its checks, its retry and the
store: an answer that is in --store is not asked for again, so a second run, or one after a
change to a key, costs nothing. A real case brings the rules of call --data real.

--calls FILE gets a line for each draw as it ends, one from the store too: the input, the
answer, why an answer was sent back, what the checks and the key found, or the error. Each run
writes the file anew; one that stops leaves the lines it has. With a real case the lines hold
its words, and a file in a git work tree is refused.

A profile that raw_articles in the line-up refuses the step's input on real data is left
out, unless it is named with --use or --profile: then the run is refused.

--write writes the ranking page of each prompt it ran, ranking.md in the prompt's folder, and
ranking.md in the project's: one table of every prompt on every profile. --ranking FILE writes
the page of one prompt to that file alone. A page has a row for each profile whose answers are
all there. Those of a profile that is not run come from --store, without a call; where an answer
is missing there, a profile of a line-up says "not yet run".

A prompt whose text, answer description, retry text, name of a check or file under sealed_with is
not the one in its sealed.yaml is a draft. It is run and scored like any other, "sealed" is false on its lines, and no page is
written of it: raise the version and run cheapshot seal first. Its answers stay valid then.

A draw that failed its case has the text of its answers on its line. Of a prompt with a real
case no word of an input or an answer is written: a line names the checks that found a fault and
counts what they found, and says of a failed call or rule what kind of failure it was. --ranking
and --write then refuse a folder in a git work tree, as --store does.

A failed case is a result. Exits non-zero, and writes no page, when a call failed.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requirePositive(cmd, "concurrency", "timeout", "draws"); err != nil {
				return err
			}
			signal.Ignore(syscall.SIGPIPE) // as in run
			ctx, end := runner.StopOnSignal()
			defer end()

			if flags.ranking != "" && (flags.form != "" || flags.caseName != "") {
				return errors.New("--ranking is of a whole pack: it does not go with --form or --case")
			}
			if cmd.Flags().Changed("calls") && flags.calls == "" {
				return errors.New("--calls names no file")
			}
			only := strings.Join(args, "")
			lineup, err := openLineup(flags.lineupFile, cmp.Or(only, "."))
			if err != nil {
				return err
			}
			root, contests, err := flags.contests(ctx, lineup, only)
			if err != nil {
				return err
			}
			if flags.ranking != "" {
				if err := refusePage(contests[0].Packs(), flags.ranking); err != nil {
					return fmt.Errorf("--ranking: %w", err)
				}
			}
			ranking, err := runner.Rank(ctx, contests, flags.store, flags.calls, cmd.Root().Version, flags.draws, os.Stdout)
			switch {
			case err != nil:
				return err
			case flags.ranking != "":
				return ranking.WritePage(flags.ranking, lineup)
			case flags.isWriting:
				return ranking.WritePages(root, lineup)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&flags.lineupFile, "lineup", "", "Line-up file (default: lineup.yaml of the project)")
	cmd.Flags().StringVar(&flags.store, "store", "", "Folder that keeps every answer; one that is there is not asked for again")
	cmd.Flags().StringVar(&flags.calls, "calls", "", "File that gets a line for each call: what was given, answered and sent back")
	cmd.Flags().StringVar(&flags.pack, "pack", "", "Of one prompt: folder of its test cases (default: tests/prompts/PROMPT of the project)")
	cmd.Flags().StringVar(&flags.use, "use", "", "Run the profiles of this line-up alone")
	cmd.Flags().StringArrayVar(&flags.profiles, "profile", nil, "Run this profile of the line-up file, repeatable (default: those of the line-ups)")
	cmd.Flags().IntVar(&flags.draws, "draws", 1, "How often each case is asked")
	cmd.Flags().StringVar(&flags.form, "form", "", "Of one prompt: only the cases of this form")
	cmd.Flags().StringVar(&flags.caseName, "case", "", "Of one prompt: only the case of this name")
	cmd.Flags().StringVar(&flags.ranking, "ranking", "", "Of one prompt: write its ranking page to this file")
	cmd.Flags().BoolVar(&flags.isWriting, "write", false, "Write ranking.md of each prompt run and of the project")
	cmd.Flags().IntVarP(&flags.limit.concurrency, "concurrency", "c", 0, "Requests at a time (default: the connection's or the command's, else 10)")
	cmd.Flags().DurationVar(&flags.limit.timeout, "timeout", 0, "Timeout of each request (default: the connection's or the command's, else 5m)")
	_ = cmd.MarkFlagRequired("store")
	for _, name := range []string{"pack", "form", "case", "ranking"} {
		cmd.MarkFlagsMutuallyExclusive("write", name)
	}
	cmd.MarkFlagsMutuallyExclusive("use", "profile")

	return cmd
}

// contests returns the prompts under the folder only, or every one for "", and, for the page of the whole project, the
// others, which are not asked. A step in no project is a contest by itself, with root "".
func (f *rankFlags) contests(ctx context.Context, lineup *config.Lineup, only string) (root string, contests []*runner.Contest, err error) {
	root, err = paths.ProjectOf(cmp.Or(only, "."))
	switch {
	case err != nil:
		return "", nil, err
	case root == "" && only == "":
		return "", nil, errors.New("rank runs the prompts of a project, a folder with pipeline.yaml: run it in one, or name the folder of one or of a single step")
	case root == "" && f.isWriting:
		return "", nil, fmt.Errorf("--write is of a project, and %s lies in none: write the page of a step with --ranking FILE", only)
	case root == "":
		contest, err := f.contest(ctx, lineup, step.Prompt{Dir: only}, true)
		return "", []*runner.Contest{contest}, err
	}
	prompts, err := step.Prompts(root)
	if err != nil {
		return "", nil, err
	}
	asked, err := f.pick(prompts, cmp.Or(only, root))
	if err != nil {
		return "", nil, err
	}
	for i, prompt := range prompts {
		if !asked[i] && !f.isWriting {
			continue
		}
		contest, err := f.contest(ctx, lineup, prompt, asked[i])
		if err == nil && f.isWriting { // the project's page holds every prompt
			if err = refusePage(contest.Packs(), filepath.Join(root, step.RankingFile), filepath.Join(prompt.Dir, step.RankingFile)); err != nil {
				err = fmt.Errorf("--write: %w", err)
			}
		}
		if err != nil {
			return "", nil, err
		}
		contests = append(contests, contest)
	}
	return root, contests, nil
}

// pick says which of the prompts lie under the folder, one of them alone for the flags that are of one prompt.
func (f *rankFlags) pick(prompts []step.Prompt, under string) ([]bool, error) {
	folder, err := filepath.Abs(under)
	if err != nil {
		return nil, err
	}
	asked, count := make([]bool, len(prompts)), 0
	for i, prompt := range prompts {
		path, err := filepath.Rel(folder, prompt.Dir)
		if err == nil && filepath.IsLocal(path) {
			asked[i] = true
			count++
		}
	}
	switch isOfOne := cmp.Or(f.pack, f.form, f.caseName, f.ranking) != ""; {
	case count == 0:
		return nil, fmt.Errorf("no prompt that pipeline.yaml leads to lies in %s", under)
	case count > 1 && isOfOne:
		return nil, fmt.Errorf("--pack, --form, --case and --ranking go with the folder of one prompt, and %d lie in %s", count, under)
	}
	return asked, nil
}

// refusePage keeps a page about real data out of a repository, as the answers it is made from.
func refusePage(packs []*step.Pack, files ...string) error {
	if !step.HasReal(packs) {
		return nil
	}
	for _, file := range files {
		if err := runner.RefuseWorkTree(file); err != nil {
			return err
		}
	}
	return nil
}

func refuseKeyless(packs []*step.Pack) error {
	for _, pack := range packs {
		for _, c := range pack.Cases {
			if !c.HasKey() {
				return fmt.Errorf("a ranking page counts the cases passed, and case %s of %s has no key", c.Name, pack.Step.Name)
			}
		}
	}
	return nil
}

// contest reads the test cases of a prompt and picks the profiles each form is asked on and, for a page, those whose
// answers are only read. A prompt that is not asked has the second alone.
func (f *rankFlags) contest(ctx context.Context, lineup *config.Lineup, prompt step.Prompt, isAsked bool) (*runner.Contest, error) {
	packs, err := step.LoadPacks(ctx, prompt.Dir, f.pack, f.form, f.caseName)
	if err != nil {
		return nil, err
	}
	s := packs[0].Step
	isForPage := f.ranking != "" || f.isWriting
	if isForPage && s.Draft != nil {
		return nil, fmt.Errorf("a ranking page is of a sealed version, and %s is a draft, which is ranked without --write and --ranking: %w", s.Name, s.Draft)
	}
	if isForPage {
		if err := refuseKeyless(packs); err != nil {
			return nil, err
		}
	}
	c := &runner.Contest{Prompt: prompt}
	for _, pack := range packs {
		one := &runner.FormContest{Pack: pack}
		if one.Choices, err = lineup.Choices(pack.Step.Served(), s.IsRestricted && step.HasReal(packs)); err != nil {
			return nil, err
		}
		if isAsked {
			if one.Targets, err = f.targets(lineup, pack.Step, one.Choices); err != nil {
				return nil, err
			}
		}
		if isForPage {
			if one.Stored, err = notAsked(lineup, one); err != nil {
				return nil, err
			}
		}
		c.Forms = append(c.Forms, one)
	}
	return c, nil
}

// notAsked returns the other profiles that may have a row on a page.
func notAsked(lineup *config.Lineup, c *runner.FormContest) (stored []*config.Target, err error) {
	for _, choice := range c.Choices {
		if choice.Maker == "" {
			return nil, fmt.Errorf("profile %q names no maker, which a row of a ranking page needs", choice.Profile)
		}
		if choice.IsLeftOut || slices.ContainsFunc(c.Targets, func(t *config.Target) bool { return t.Name == choice.Profile }) {
			continue
		}
		target, err := lineup.Stored(choice.Profile)
		if err != nil {
			return nil, err
		}
		stored = append(stored, target)
	}
	return stored, nil
}

// targets returns the profiles the form is asked on.
func (f *rankFlags) targets(lineup *config.Lineup, s *step.Step, choices []config.Choice) (targets []*config.Target, err error) {
	if f.use != "" {
		target, err := lineup.Serve(f.use, s.Served())
		if err != nil {
			return nil, err
		}
		f.limit.set(target)
		return []*config.Target{target}, nil
	}
	profiles := f.profiles
	if len(profiles) == 0 {
		for _, choice := range choices {
			switch {
			case len(choice.Lineups) == 0:
			case choice.IsLeftOut:
				fmt.Fprintf(os.Stderr, "Profile %s is left out of %s, form %s: the rule raw_articles refuses it\n", choice.Profile, s.Name, s.Form)
			default:
				profiles = append(profiles, choice.Profile)
			}
		}
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("the line-up's rule raw_articles refuses every line-up's profile for %s, form %s", s.Name, s.Form)
	}
	for i, profile := range profiles {
		if slices.Contains(profiles[:i], profile) {
			return nil, fmt.Errorf("--profile %s is given twice", profile)
		}
		target, err := lineup.Target(profile)
		if err != nil {
			return nil, err
		}
		f.limit.set(target)
		targets = append(targets, target)
	}
	return targets, nil
}
