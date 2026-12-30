package runner

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/process"
	"github.com/newsdiff/cheapshot/internal/step"
)

type commandCaller struct {
	target   *config.Target
	shape    string
	versions *versions
	build    func(t *config.Target, req jsonl.Call) commandLine
	parse    func([]byte) (answer, error)
	unserved func(class, words string) string // why the command serves no call now, by what it says; "" for any other failure
}

// commandLine is what a command is started with. agent is the text of agy's agent file.
type commandLine struct {
	args         []string
	stdin, agent string
}

// claudeCommand leaves the model no tool, no settings file and no session: text in, text out.
func claudeCommand(t *config.Target, req jsonl.Call) commandLine {
	return commandLine{args: []string{
		"claude", "-p", "--system-prompt", req.Prompt, "--model", t.Model, "--tools", "", "--strict-mcp-config",
		"--setting-sources", "", "--no-session-persistence", "--output-format", "stream-json", "--verbose",
	}, stdin: req.Input}
}

// agyCommand gives the prompt as an agent of its own, because agy has no flag for a system prompt. Its time limit is
// whole seconds, rounded up, because zero means none. A shared server would run its file tools outside the fence.
func agyCommand(t *config.Target, req jsonl.Call) commandLine {
	return commandLine{args: []string{
		"agy", "-p", req.Input, "--agent", agentName, "--model", t.Model, "--no-server", "--sandbox", "--disable-slash-commands",
		"--output-format", "json", "--print-timeout", fmt.Sprintf("%.0fs", math.Ceil(t.Timeout.Seconds())),
	}, agent: agentHeader + req.Prompt + "\n"}
}

func (c *commandCaller) call(ctx context.Context, req jsonl.Call) (answer, error) {
	if ctx.Err() != nil {
		return answer{}, context.Cause(ctx)
	}
	line := c.build(c.target, req)
	line.args = append(line.args, c.target.Flags()...)
	if c.shape != "" {
		line.args = append(line.args, "--json-schema", c.shape)
	}
	name := line.args[0]
	version, err := c.versions.of(inFlight(ctx), name)
	if err != nil {
		return answer{}, fmt.Errorf("%s: %w", name, err)
	}
	left := trace{room: c.target.LateTrace}
	stdout, runErr := line.run(inFlight(ctx), c.target.Timeout, &left)
	if errors.Is(runErr, context.DeadlineExceeded) {
		return answer{Version: version}, left.late(fmt.Sprintf("%s: no answer within %s", name, c.target.Timeout))
	}
	a, err := readAnswer(stdout, c.parse)
	a.Version = version
	var failed *commandError
	if errors.As(runErr, &failed) {
		a.unserved = cmp.Or(a.unserved, c.unserved("", failed.stderr))
		why := []string{failed.Error()}
		if err != nil {
			why = append(why, err.Error())
		}
		if failed.stderr != "" {
			why = append(why, "stderr: "+failed.stderr)
		}
		err = &step.QuotingError{Err: errors.New(strings.Join(why, "; ")), Plain: failed.Error()}
	} else if runErr != nil {
		err = runErr
	}
	if err != nil {
		if a.fault == "" && a.unserved != "" {
			err = unserved(a.unserved, err)
		}
		return a, fmt.Errorf("%s: %w", name, err)
	}
	return a, nil
}

// commandError is a command that was started and did not end well.
type commandError struct {
	error
	stderr string
}

// heard is what a command wrote to one of its outputs, and when it last did.
type heard struct {
	text bytes.Buffer
	last time.Time
}

func (h *heard) Write(p []byte) (int, error) {
	h.last = time.Now()
	return h.text.Write(p)
}

// run starts the command in an empty folder of its own, because both read files of the folder they start in. The folder
// goes with all that the command kept there; left, when it is given, takes what a command stopped at the timeout had
// written.
func (l commandLine) run(ctx context.Context, timeout time.Duration, left *trace) (stdout []byte, err error) {
	dir, err := os.MkdirTemp("", "cheapshot-call-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "\nThe folder of a call could not be removed, and what the command kept of the call is still there: %v\n", err)
		}
	}()
	args, cwd, home := l.args, dir, os.Getenv("HOME")
	if args[0] == "agy" {
		if args, cwd, home, err = fence(args, dir, l.agent); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // one of the two commands above
	cmd.Dir = cwd
	// Nothing else is inherited: the caller's environment holds the keys of other services. claude finds
	// its sign-in by HOME and USER, and an installation by npm needs PATH to find node.
	cmd.Env = []string{"HOME=" + home, "USER=" + os.Getenv("USER"), "PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir}
	cmd.Stdin = strings.NewReader(l.stdin)
	var out, stderr heard
	cmd.Stdout, cmd.Stderr = &out, &stderr
	// A process the command started can hold the pipes open after the command is killed.
	cmd.WaitDelay = time.Second
	process.InOwnGroup(cmd)

	err = cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if left != nil {
			left.stopped, _ = ctx.Deadline()
			left.addOutput("stdout", &out)
			left.addOutput("stderr", &stderr)
			if l.args[0] == "agy" { // the home of claude is the user's own
				left.addFolder(filepath.Join(home, agyState), "log")
				left.addFolder(filepath.Join(home, agyState), "conversations")
			}
		}
		return nil, context.DeadlineExceeded
	}
	if err != nil {
		err = &commandError{err, truncate(bytes.TrimSpace(stderr.text.Bytes()))}
	}
	return out.text.Bytes(), err
}

const versionTimeout = 30 * time.Second

// versions holds what each command says its version is, read once in a run.
type versions struct{ read sync.Map }

func (v *versions) of(ctx context.Context, name string) (string, error) {
	once, _ := v.read.LoadOrStore(name, sync.OnceValues(func() (string, error) {
		out, err := commandLine{args: []string{name, "--version"}}.run(ctx, versionTimeout, nil)
		version, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if err == nil && version == "" {
			err = errors.New("it printed nothing")
		}
		var failed *commandError
		if errors.As(err, &failed) && failed.stderr != "" {
			err = fmt.Errorf("%w; stderr: %s", err, failed.stderr)
		}
		if err != nil {
			return "", fmt.Errorf("reading its version: %w", err)
		}
		return version, nil
	}))
	return once.(func() (string, error))()
}
