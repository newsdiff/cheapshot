package step

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/paths"
	"github.com/newsdiff/cheapshot/internal/process"
)

// ErrRule says that a rule gave no verdict. It is a fault of the project, never of the answer.
var ErrRule = errors.New("a rule gave no verdict")

const scriptTimeout = 5 * time.Second

//go:embed call_rule.py
var callRule string

// rulesFolder holds the rules of every workflow, in the project's folder; in no project in the workflow's.
const rulesFolder = "rules"

// script is a Python file that holds rules. They can import the files of its folder.
type script struct {
	path      string
	functions map[string]ruleOf // its helpers too
}

// ruleOf is a function of a script as its docstring and its parameters describe it.
type ruleOf struct {
	Sentence string   `json:"sentence"`
	Takes    []string `json:"takes"`
}

// rulesOfStep reads the rules of the workflow whose folder the step's folder dir lies in.
func rulesOfStep(ctx context.Context, dir string) (*script, error) {
	home, err := paths.Nearest(dir, paths.Workflow)
	if err != nil {
		return nil, err
	}
	if home == "" {
		return nil, errors.New("a rule stands in the rules file of a workflow, and this step lies in the folder of none")
	}
	if err := checkSameProject(dir, home); err != nil {
		return nil, err
	}
	path := filepath.Join(home, paths.Workflow)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var set workflowSettings
	if err := jsonl.DecodeYAML(raw, &set); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return loadRules(ctx, path, set.Rules)
}

// loadRules reads the rules file that the workflow.yaml at path names.
func loadRules(ctx context.Context, path, name string) (*script, error) {
	top, err := paths.TopOf(path)
	if err != nil {
		return nil, err
	}
	own := filepath.Dir(path)
	if inside, _ := filepath.Glob(filepath.Join(own, rulesFolder, "*.py")); own != top && len(inside) > 0 {
		return nil, fmt.Errorf("%s: a workflow's folder holds no rules: move the file to rules/NAME.py in %s and write rules: rules/NAME.py in workflow.yaml", inside[0], top)
	}
	if name == "" {
		return nil, fmt.Errorf("%s: rules is missing: name the file of the workflow's rules, as rules/NAME.py", path)
	}
	file, err := paths.Named(path, name)
	if err == nil && filepath.Dir(file) != filepath.Join(top, rulesFolder) {
		err = fmt.Errorf("%s does not lie in the folder rules of %s: move it there and write rules/%s", name, top, filepath.Base(name))
	}
	if err != nil {
		return nil, fmt.Errorf("%s: rules: %w", path, err)
	}
	return loadScript(ctx, file)
}

func loadScript(ctx context.Context, path string) (*script, error) {
	path, err := filepath.Abs(path)
	if err == nil {
		_, err = os.Stat(path)
	}
	if err != nil {
		return nil, err
	}
	s := &script{path: path}
	described, err := s.run(ctx, nil)
	if err == nil {
		err = jsonl.DecodeStrict(described, &s.functions)
	}
	if err != nil {
		return nil, fmt.Errorf("reading the rules: %w", err)
	}
	return s, nil
}

// rule returns a function that a file of the project names.
func (s *script) rule(function string) (*rule, error) {
	described, ok := s.functions[function]
	if !ok {
		return nil, fmt.Errorf("%s has no function %q (it has: %s)", s.path, function, strings.Join(slices.Sorted(maps.Keys(s.functions)), ", "))
	}
	if described.Sentence == "" {
		return nil, fmt.Errorf("%s: %s has no docstring, which says what the rule does", s.path, function)
	}
	return &rule{ruleOf: described, script: s, function: function}, nil
}

// run calls the function named, or describes them all. Any word on standard error is a failure, whatever the exit code.
func (s *script) run(ctx context.Context, given []byte, function ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()
	// -P and -S keep out the folder cheapshot is started in and the packages installed on this machine.
	args := append([]string{"-B", "-P", "-S", "-c", callRule, s.path}, function...)
	cmd := exec.CommandContext(ctx, "python3", args...) //nolint:gosec // a script of the project
	// HOME and PATH are for a python3 that is a launcher and looks for the real one; callRule hides them from the rule.
	cmd.Env = []string{"PYTHONUTF8=1", "PYTHONHASHSEED=0", "HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH")}
	cmd.Stdin = bytes.NewReader(given)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second
	process.InOwnGroup(cmd)

	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("no end within %s", scriptTimeout)
	}
	name := strings.Join(append([]string{s.path}, function...), " ")
	plain := name + ": words on standard error"
	if err != nil {
		plain = fmt.Sprintf("%s: %v", name, err)
	}
	if stderr.Len() > 0 {
		err = errors.Join(err, fmt.Errorf("standard error: %s", bytes.TrimSpace(stderr.Bytes())))
	}
	if err != nil {
		return nil, &QuotingError{fmt.Errorf("%s: %w", name, err), plain}
	}
	return stdout.Bytes(), nil
}

// QuotingError may quote what a model, a provider or a rule wrote. Plain says the same without their words.
type QuotingError struct {
	Err   error
	Plain string
}

func (e *QuotingError) Error() string { return e.Err.Error() }
func (e *QuotingError) Unwrap() error { return e.Err }

// rule is a function of a script that a step or a check names.
type rule struct {
	ruleOf
	script   *script
	function string
}

// What a check gives its rule.
const (
	ruleInput  = "input"
	ruleAnswer = "answer"
)

func (r *rule) run(ctx context.Context, given []byte) ([]byte, error) {
	return r.script.run(ctx, given, r.function)
}

func (r *rule) faults(ctx context.Context, input, answer json.RawMessage) ([]string, error) {
	out, err := r.run(ctx, encode(map[string]json.RawMessage{ruleInput: input, ruleAnswer: answer}))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRule, err)
	}
	return r.verdict(out)
}

func (r *rule) verdict(out []byte) ([]string, error) {
	var verdict struct {
		Faults *[]string `json:"faults"`
	}
	if err := jsonl.DecodeStrict(out, &verdict); err != nil || verdict.Faults == nil || slices.Contains(*verdict.Faults, "") {
		plain := fmt.Sprintf(`%s %s: the output is not {"faults": [sentence, ...]}`, r.script.path, r.function)
		return nil, &QuotingError{fmt.Errorf("%w: %s: %s", ErrRule, plain, show(string(out))), plain}
	}
	return *verdict.Faults, nil
}
