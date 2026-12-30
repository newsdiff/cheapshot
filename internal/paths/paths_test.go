package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNamed(t *testing.T) {
	root := t.TempDir()
	for _, file := range []string{"project/pipeline.yaml", "project/a/b/workflow.yaml", "project/a/b/look/step.yaml", "alone/workflow.yaml", "alone/look/step.yaml", "step/step.yaml", "none/x"} {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const deep = "project/a/b/look/step.yaml"
	for _, tt := range []struct{ from, name, want, wrong string }{
		{deep, "prompt.md", "project/a/b/look/prompt.md", ""},
		{deep, "shared/retry.md", "project/shared/retry.md", ""},
		{deep, "look/prompt.md", "project/look/prompt.md", ""},
		{"project/pipeline.yaml", "a/b", "project/a/b", ""},
		{"alone/look/step.yaml", "shared/retry.md", "alone/shared/retry.md", ""},
		{"step/step.yaml", "sub/more.md", "step/sub/more.md", ""},
		{"none/x", "base/y", "none/base/y", ""},
		{deep, "../../../shared/retry.md", "", "write shared/retry.md, the path from the top folder"},
		{deep, "../look/prompt.md", "", "write prompt.md, the name of a file in the same folder"},
		{deep, "./prompt.md", "", "write prompt.md, the name"},
		{deep, "../../../lineup.yaml", "", "a file in the top folder itself"},
		{deep, "../../../../out.md", "", "it leads out of "},
		{deep, "/etc/out.md", "", "write a path from "},
		{deep, "", "", "write a path from "},
	} {
		got, err := Named(filepath.Join(root, tt.from), tt.name)
		if tt.wrong != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wrong) {
				t.Errorf("%s in %s: want an error with %q, got %v", tt.name, tt.from, tt.wrong, err)
			}
		} else if err != nil || got != filepath.Join(root, tt.want) {
			t.Errorf("%s in %s: want %s, got %s, %v", tt.name, tt.from, tt.want, got, err)
		}
	}
}
