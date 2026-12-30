package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

const agyState = ".gemini/antigravity-cli"

// A sign-in lies in one of two files, by the way it was made and not by the system. The unified one can have a session
// file beside it.
const (
	agyToken   = agyState + "/antigravity-oauth-token"
	agyUnified = agyToken + "-unified"
	agySession = agyUnified + "-session"
)

// bounds are the real paths a fence is drawn by.
type bounds struct {
	home, temp string   // closed
	dir        string   // open for reading and writing
	signIn     []string // files, open for reading and writing
	command    string   // open for reading
}

const agentName = "cheapshot"

// agentHeader leaves the model our prompt alone: without excludeDefaultComponents it stands after agy's own, with its
// skills and tools. finish is the tool an answer in a given shape is handed in by; without it agy asks for it in vain,
// turn after turn, and returns no shaped answer.
const agentHeader = `---
name: ` + agentName + `
description: Answers one request.
mainAgent: true
excludeDefaultComponents: true
tools: [finish]
---

`

// fence stands in for the switch agy lacks: its own --sandbox confines only the shell commands it runs, never its file
// tools. dir holds an empty folder to start in and a home of the call's own, so that its conversation, which no flag of
// agy turns off, goes with dir. The sign-in is reached by a link: a copy would be a second place that holds a secret.
func fence(args []string, dir, agent string) (fenced []string, cwd, home string, err error) {
	command, err := exec.LookPath(args[0])
	if err != nil {
		return nil, "", "", err
	}
	// A fence matches real paths only; the temporary folder of macOS is reached through a link.
	paths := []string{command, dir, os.Getenv("HOME")}
	for i, path := range paths {
		if path, err = filepath.Abs(path); err != nil {
			return nil, "", "", err
		}
		if paths[i], err = filepath.EvalSymlinks(path); err != nil {
			return nil, "", "", err
		}
	}
	command, dir = paths[0], paths[1]
	signIn, err := findSignIn(paths[2])
	if err != nil {
		return nil, "", "", err
	}

	cwd, home = filepath.Join(dir, "work"), filepath.Join(dir, "home")
	agents := filepath.Join(home, ".gemini", "config", "agents")
	for _, folder := range []string{cwd, filepath.Join(home, agyState), agents} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return nil, "", "", err
		}
	}
	for name, path := range signIn {
		if err := os.Symlink(path, filepath.Join(home, name)); err != nil {
			return nil, "", "", err
		}
	}
	if err := os.WriteFile(filepath.Join(agents, agentName+".md"), []byte(agent), 0o600); err != nil {
		return nil, "", "", err
	}
	b := bounds{home: paths[2], temp: filepath.Dir(dir), dir: dir, signIn: slices.Sorted(maps.Values(signIn)), command: command}
	return b.confine(args[1:]), cwd, home, nil
}

// findSignIn returns the real paths of the files of the sign-in by their names in the home. Where both tokens are there
// both are taken: which one counts is for agy to say, and an old one given alone would fail every call.
func findSignIn(home string) (map[string]string, error) {
	found := make(map[string]string)
	for _, name := range []string{agyToken, agyUnified, agySession} {
		if name == agySession && found[agyUnified] == "" {
			continue
		}
		path, err := filepath.EvalSymlinks(filepath.Join(home, name))
		if err == nil {
			found[name] = path
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if len(found) == 0 {
		return nil, unserved(notSignedIn, fmt.Errorf("no sign-in found, `agy login` makes one: neither %s nor %s is in %s",
			filepath.Base(agyToken), filepath.Base(agyUnified), filepath.Join(home, agyState)))
	}
	return found, nil
}
