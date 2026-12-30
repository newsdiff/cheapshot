// Package paths finds the project a file lies in and the files that the files of a project name.
package paths

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The files that make a folder a project, a workflow or a step.
const (
	Pipeline = "pipeline.yaml"
	Workflow = "workflow.yaml"
	Step     = "step.yaml"
)

// ProjectOf returns the project a folder lies in: the nearest folder, itself or one above it, that holds pipeline.yaml.
// It is "" for a folder in no project.
func ProjectOf(dir string) (string, error) { return Nearest(dir, Pipeline) }

// Nearest returns the folder, dir or one above it, that holds the file, "" when none does.
func Nearest(dir, file string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		_, err := os.Stat(filepath.Join(dir, file))
		switch above := filepath.Dir(dir); {
		case err == nil:
			return dir, nil
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		case above == dir:
			return "", nil
		default:
			dir = above
		}
	}
}

// TopOf returns the folder that the paths in a file start from: its project's; in no project its workflow's; in no
// workflow its step's; and else the file's own.
func TopOf(file string) (string, error) {
	own, err := filepath.Abs(filepath.Dir(file))
	if err != nil {
		return "", err
	}
	for _, name := range []string{Pipeline, Workflow, Step} {
		if top, err := Nearest(own, name); err != nil || top != "" {
			return top, err
		}
	}
	return own, nil
}

// Named returns the file that the file from names: a bare name lies beside from, a path with a folder starts at its top
// folder.
func Named(from, name string) (string, error) {
	top, err := TopOf(from)
	if err != nil {
		return "", err
	}
	switch {
	case !fs.ValidPath(name):
		return "", fmt.Errorf("%q is no path of a project file: %s", name, instead(top, from, name))
	case strings.Contains(name, "/"):
		return filepath.Join(top, name), nil
	default:
		return filepath.Join(filepath.Dir(from), name), nil
	}
}

// instead says what to write for a name that is read from the folder of the file it stands in.
func instead(top, from, name string) string {
	own, err := filepath.Abs(filepath.Dir(from))
	if err != nil || filepath.IsAbs(name) || name == "" {
		return "write a path from " + top
	}
	path := filepath.Join(own, name)
	within, err := filepath.Rel(top, path)
	switch {
	case err != nil || !filepath.IsLocal(within):
		return "it leads out of " + top
	case filepath.Dir(path) == own:
		return "write " + filepath.Base(path) + ", the name of a file in the same folder"
	case !strings.Contains(filepath.ToSlash(within), "/"):
		return "it leads to a file in the top folder itself, which only a file beside it can name"
	default:
		return "write " + filepath.ToSlash(within) + ", the path from the top folder"
	}
}
