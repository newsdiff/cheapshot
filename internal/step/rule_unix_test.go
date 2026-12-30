//go:build unix

package step

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRule_ACtrlCInTheTerminalDoesNotReachIt(t *testing.T) {
	r, err := ruleOfScript(t, filepath.Join(t.TempDir(), "rules.py"),
		"import os\n\n\ndef one(input, answer):\n    \"\"\"It leads its own group.\"\"\"\n    return {'faults': [str(os.getpgrp() == os.getpid())]}\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.faults(t.Context(), json.RawMessage(`{}`), json.RawMessage(`{}`)); err != nil || !slices.Equal(got, []string{"True"}) {
		t.Errorf("got %v, %v", got, err)
	}
}

// The launcher stands for those that version managers put first on PATH.
func TestRule_ThroughALauncherThatNeedsHomeAndPath(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	home, bin := t.TempDir(), t.TempDir()
	launcher := "#!/bin/sh\nread -r real < \"$HOME/version\" || exit 9\ncase \"$PATH\" in \"" + bin + "\":*) exec \"$real\" \"$@\";; esac\nexit 8\n"
	if err := errors.Join(os.WriteFile(filepath.Join(home, "version"), []byte(python+"\n"), 0o600),
		os.WriteFile(filepath.Join(bin, "python3"), []byte(launcher), 0o700)); err != nil { //nolint:gosec // a program is run
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	where, err := exec.Command(python, "-c", "import site; print(site.getusersitepackages())").Output() //nolint:gosec // the python3 of this machine
	if err != nil {
		t.Fatal(err)
	}
	site := strings.TrimSpace(string(where))
	if !strings.HasPrefix(site, home) {
		t.Fatalf("the packages of the user lie in %s, not under %s", site, home)
	}
	if err := errors.Join(os.MkdirAll(site, 0o700), os.WriteFile(filepath.Join(site, "planted.py"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	const rule = "\n\ndef one(input, answer):\n    \"\"\"What it sees of this machine.\"\"\"\n    return {'faults': sorted(os.environ)}\n"
	r, err := ruleOfScript(t, filepath.Join(t.TempDir(), "rules.py"), "import os"+rule)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.faults(t.Context(), json.RawMessage(`{}`), json.RawMessage(`{}`)); err != nil || len(got) != 0 {
		t.Errorf("the rule sees %v, %v", got, err)
	}
	if _, err := ruleOfScript(t, filepath.Join(t.TempDir(), "rules.py"), "import os\nimport planted"+rule); err == nil || !strings.Contains(err.Error(), "No module named 'planted'") {
		t.Errorf("a package of the user's: got %v", err)
	}
}
