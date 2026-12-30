package step

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
)

// Chain is workflows that run one after another, joined by the names of their records. A single workflow is a chain of one.
type Chain struct {
	workflows []*workflow
	gives     []string
	takes     map[string][]*shape // every record a workflow takes that none before it gives, with its descriptions
}

func join(workflows []*workflow, gives []string) (*Chain, error) {
	c := &Chain{workflows, gives, make(map[string][]*shape)}
	giver := make(map[string]*workflow) // the latest, by record
	for _, w := range workflows {
		for _, name := range w.set.Takes {
			from := giver[name]
			if from == nil {
				c.takes[name] = append(c.takes[name], w.described[name])
			} else if err := from.described[name].fitsInto(w.described[name], name); err != nil {
				return nil, fmt.Errorf("%s takes another %s than %s gives: %w", filepath.Base(w.dir), name, filepath.Base(from.dir), err)
			}
		}
		for _, name := range w.set.Gives {
			giver[name] = w
		}
	}
	for _, name := range gives {
		if giver[name] == nil {
			return nil, fmt.Errorf("gives has %q, which none of its workflows gives", name)
		}
	}
	return c, nil
}

// LoadWorkflow reads a workflow of the project it lies in, one that pipeline.yaml names, or one in no project.
func LoadWorkflow(ctx context.Context, dir string) (*Chain, error) {
	root, err := paths.ProjectOf(dir)
	if err == nil {
		err = checkNamed(root, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	return loadAlone(ctx, dir)
}

var errNotNamed = errors.New("pipeline.yaml does not name this workflow")

// checkNamed refuses a folder of the project that pipeline.yaml does not name. With root "" there is no project.
func checkNamed(root, dir string) error {
	if root == "" {
		return nil
	}
	entries, err := readPipeline(root)
	if err != nil {
		return err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return err
	}
	if name, _ := filepath.Rel(root, dir); !slices.Contains(workflowsOf(entries), name) {
		return errNotNamed
	}
	return nil
}

func loadAlone(ctx context.Context, dir string) (*Chain, error) {
	w, err := loadWorkflow(ctx, dir)
	if err != nil {
		return nil, err
	}
	return join([]*workflow{w}, w.set.Gives)
}

// entry is a part of pipeline.yaml: private work in words, a chain, a workflow that runs by itself, a chain of one, or the
// retry of every step that states none.
type entry struct {
	Retry     *retrySettings `yaml:"retry"`
	Private   string         `yaml:"private"`
	Chain     string         `yaml:"chain"`
	Workflows []string       `yaml:"workflows"`
	Gives     []string       `yaml:"gives"`
	Workflow  string         `yaml:"workflow"`
	OnlyWhen  string         `yaml:"only_when"`

	joined *Chain // nil for private work
}

const lineupFile = "lineup.yaml"

var errNoProject = errors.New("no pipeline.yaml in this folder or one above it")

// checkSameProject refuses a folder of another project than from is of, also of one inside it: that project tests, ranks
// and writes the pages of its own.
func checkSameProject(from, dir string) error {
	home, errHome := paths.ProjectOf(from)
	there, errThere := paths.ProjectOf(dir)
	if err := errors.Join(errHome, errThere); err != nil || there == home {
		return err
	}
	return fmt.Errorf("%s does not lie in the same project as %s", dir, from)
}

// folders returns the workflows of the entry by their paths from the project's folder.
func (e *entry) folders() (folders []string) {
	for _, path := range append(slices.Clone(e.Workflows), e.Workflow) {
		if path != "" {
			folders = append(folders, path)
		}
	}
	return folders
}

// follows says whether the file joins the entry to the one before it: private work is told by its place between two
// others, and only_when is said of what came before.
func (e *entry) follows(before *entry) bool {
	return e.Private != "" || before.Private != "" || e.OnlyWhen != ""
}

func (e *entry) check() error {
	switch isChain := e.Chain != ""; {
	case e.Retry != nil && e.Private+e.Chain+e.Workflow != "":
		return errors.New("retry stands in an entry of its own")
	case e.Retry == nil && !isOne(e.Private, e.Chain, e.Workflow):
		return errors.New("an entry has exactly one of private, chain, workflow and retry")
	case isChain != (len(e.Workflows) > 0) || isChain != (len(e.Gives) > 0):
		return errors.New("a chain has workflows and gives, and nothing else has them")
	case e.OnlyWhen != "" && e.Workflow == "":
		return errors.New("only_when goes with workflow")
	case e.Retry != nil:
		return e.Retry.check()
	}
	return nil
}

func (e *entry) load(ctx context.Context, dir string) (err error) {
	if e.Private != "" {
		return nil
	}
	if e.Workflow != "" {
		e.joined, err = loadAlone(ctx, filepath.Join(dir, e.Workflow))
		return err
	}
	workflows := make([]*workflow, len(e.Workflows))
	for i, folder := range e.Workflows {
		if workflows[i], err = loadWorkflow(ctx, filepath.Join(dir, folder)); err != nil {
			return err
		}
	}
	e.joined, err = join(workflows, e.Gives)
	return err
}

// readEntries reads the pipeline.yaml at path as it is written, and apart from the work the retry it states, nil for none.
func readEntries(path string) (work []entry, retry *retrySettings, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var entries []entry
	if err := jsonl.DecodeYAML(raw, &entries); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	for i := range entries {
		e := &entries[i]
		if err := e.check(); err != nil {
			return nil, nil, fmt.Errorf("%s: entry %d: %w", path, i+1, err)
		}
		switch {
		case e.Retry == nil:
			work = append(work, *e)
		case retry != nil:
			return nil, nil, fmt.Errorf("%s: entry %d: retry is stated twice", path, i+1)
		default:
			retry = e.Retry
		}
	}
	return work, retry, nil
}

// readPipeline reads the pipeline.yaml of the project's folder, and none of the workflows it names.
func readPipeline(dir string) ([]entry, error) {
	path := filepath.Join(dir, paths.Pipeline)
	entries, _, err := readEntries(path)
	if err != nil {
		return nil, err
	}
	isNamed := make(map[string]bool)
	for i := range entries {
		e := &entries[i]
		for _, folder := range e.folders() {
			at, err := paths.Named(path, folder)
			if err == nil {
				err = checkSameProject(dir, at)
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
		}
		if e.Chain != "" && isNamed[e.Chain] {
			return nil, fmt.Errorf("%s: two chains are named %q", path, e.Chain)
		}
		isNamed[e.Chain] = true
	}
	for _, folder := range workflowsOf(entries) {
		if isNamed[folder] {
			return nil, fmt.Errorf("%s: a chain and a workflow are both named %q: a whole run could be of either", path, folder)
		}
	}
	return entries, nil
}

// Prompt is a prompt of a project. Workflow is the folder of the one that asks it, by its path from the project's.
type Prompt struct{ Name, Dir, Workflow string }

// Prompts returns every prompt of the project in the folder root, in the order the pipeline asks them. It reads what
// names them and nothing else.
func Prompts(root string) ([]Prompt, error) {
	entries, err := readPipeline(root)
	if err != nil {
		return nil, err
	}
	var prompts []Prompt
	for _, folder := range workflowsOf(entries) {
		path := filepath.Join(root, folder, paths.Workflow)
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var set workflowSettings
		if err := jsonl.DecodeYAML(raw, &set); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for i := range set.Steps {
			if set.Steps[i].Prompt == "" {
				continue
			}
			dir, err := paths.Named(path, set.Steps[i].Prompt)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if slices.ContainsFunc(prompts, func(p Prompt) bool { return p.Dir == dir }) {
				continue
			}
			if err := checkSameProject(root, dir); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			name := filepath.Base(dir)
			if other := slices.IndexFunc(prompts, func(p Prompt) bool { return p.Name == name }); other >= 0 {
				return nil, fmt.Errorf("%s: two prompts are named %q, and %s/%s cannot hold the test cases of both: the other is %s", path, name, promptCases, name, prompts[other].Dir)
			}
			prompts = append(prompts, Prompt{name, dir, folder})
		}
	}
	return prompts, nil
}

// serving returns the names by which a line-up can give the prompts a profile, each with what it stands for: every
// prompt, and the forms of those that one of the names asked could be of. No other step is read, so that a fault in one
// does not refuse a call of another.
func serving(prompts []Prompt, asked []string) (map[string][]config.Served, error) {
	known := make(map[string][]config.Served)
	add := func(one config.Served) {
		if key := one.Key(); !slices.Contains(known[key], one) {
			known[key] = append(known[key], one)
		}
	}
	for _, prompt := range prompts {
		add(config.Served{Prompt: prompt.Name})
		isOfForm := func(name string) bool { return strings.HasPrefix(name, prompt.Name+".") }
		if !slices.ContainsFunc(asked, isOfForm) {
			continue
		}
		_, set, err := readSettings(prompt.Dir)
		if err != nil {
			return nil, err
		}
		for form := range set.Forms {
			add(config.Served{Prompt: prompt.Name, Form: form})
		}
	}
	return known, nil
}

// LoadLineup reads the line-up file, lineup.yaml of the project in the folder root for "". In a project a line-up may
// name its prompts and their forms alone; outside one, with root "", there is nothing to hold a name against. What the
// file takes over from another project's may name prompts of that project.
func LoadLineup(root, file string) (*config.Lineup, error) {
	file = cmp.Or(file, filepath.Join(root, lineupFile))
	lineup, err := config.LoadLineup(file)
	if err != nil || root == "" || len(lineup.Prompts()) == 0 {
		return lineup, err
	}
	prompts, err := Prompts(root)
	if err != nil {
		return nil, err
	}
	known, err := serving(prompts, lineup.Prompts())
	if err != nil {
		return nil, err
	}
	var foreign []string
	if lineup.From != nil {
		home, err := paths.ProjectOf(filepath.Dir(lineup.From.Path))
		if err != nil {
			return nil, err
		}
		if home != "" && home != root {
			foreign = lineup.From.Prompts()
		}
	}
	for _, name := range foreign {
		if known[name] != nil {
			return nil, fmt.Errorf("%s: %s gives a profile to a prompt %q of its own project, and this project has another of that name: rename one", file, lineup.From.Path, name)
		}
	}
	for _, name := range lineup.Prompts() {
		switch stands := known[name]; {
		case len(stands) > 1:
			return nil, fmt.Errorf("%s: a line-up gives a profile to %q, which names two of the project's prompts and forms: rename one", file, name)
		case stands == nil && (!slices.Contains(foreign, name) || slices.Contains(lineup.Named, name)):
			return nil, fmt.Errorf("%s: a line-up gives a profile to %q, which is no tier and no prompt of the project or form of one (it has: %s)", file, name, strings.Join(slices.Sorted(maps.Keys(known)), ", "))
		}
	}
	return lineup, nil
}

// LoadChain reads the chain of that name in the pipeline.yaml of the project that dir lies in, and its workflows alone.
func LoadChain(ctx context.Context, dir, name string) (*Chain, error) {
	root, err := paths.ProjectOf(dir)
	if err != nil {
		return nil, err
	}
	if root == "" {
		return nil, errNoProject
	}
	entries, err := readPipeline(root)
	if err != nil {
		return nil, err
	}
	var known []string
	for i := range entries {
		switch entries[i].Chain {
		case "":
		case name:
			if err := entries[i].load(ctx, root); err != nil {
				return nil, fmt.Errorf("chain %q: %w", name, err)
			}
			return entries[i].joined, nil
		default:
			known = append(known, entries[i].Chain)
		}
	}
	return nil, fmt.Errorf("pipeline.yaml has no chain %q (it has: %s)", name, strings.Join(known, ", "))
}

// Prompts returns every form of every prompt step.
func (c *Chain) Prompts() []*Step {
	var all []*Step
	for _, w := range c.workflows {
		for i := range w.set.Steps {
			all = slices.AppendSeq(all, maps.Values(w.set.Steps[i].forms))
		}
	}
	return all
}

// check refuses records that are not the ones the chain takes, or do not fit their descriptions.
func (c *Chain) check(taken records) error {
	names := slices.Sorted(maps.Keys(c.takes))
	if err := sameNames(names, taken); err != nil {
		return err
	}
	for _, name := range names {
		for _, described := range c.takes[name] {
			if err := described.hold(taken[name], name); err != nil {
				return err
			}
		}
	}
	return nil
}

// Run hands back the records of gives, each from the last workflow that gives it.
func (c *Chain) Run(ctx context.Context, input []byte, ask Ask) (output []byte, did []*WorkflowRun, err error) {
	var state records
	if err = jsonl.DecodeStrict(input, &state); err == nil {
		err = c.check(state)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("the records handed in: %w", err)
	}
	for _, w := range c.workflows {
		took := make(records)
		for _, name := range w.set.Takes {
			took[name] = state[name]
		}
		gave, one, err := w.run(ctx, took, ask)
		if err != nil {
			return nil, nil, err
		}
		maps.Copy(state, gave)
		did = append(did, one)
	}
	return object(c.gives, state), did, nil
}
