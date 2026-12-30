//go:build unix

package runner

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDirectRunner_WriteErrorClosesTheFile(t *testing.T) {
	if os.Getenv("CHEAPSHOT_TEST_NO_WRITES") == "" {
		// In a process of its own: the limit below also stops the log go test keeps of this one.
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$") //nolint:gosec // this test itself
		cmd.Env = append(os.Environ(), "CHEAPSHOT_TEST_NO_WRITES=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	input := requestFile(t, "a")
	output := filepath.Join(t.TempDir(), "output.jsonl")
	var partial syscall.Stat_t
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := syscall.Stat(output+".partial", &partial); err != nil {
			t.Error(err)
		}
		writeChatResponse(w, "m")
	}))
	defer srv.Close()

	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	noWrites := limit
	noWrites.Cur = 0
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &noWrites); err != nil {
		t.Fatal(err)
	}
	_, err := NewDirectRunner("", srv.URL, "openai", 1, 0).Run(t.Context(), input, output, RunOpts{})
	if restoreErr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); restoreErr != nil {
		t.Fatal(restoreErr)
	}

	if err == nil || !strings.Contains(err.Error(), "writing output") {
		t.Errorf("expected a write error, got %v", err)
	}
	for fd := range 256 {
		var open syscall.Stat_t
		if syscall.Fstat(fd, &open) == nil && open.Dev == partial.Dev && open.Ino == partial.Ino {
			t.Errorf("the output file is still open as descriptor %d", fd)
		}
	}
	if _, err := os.Stat(output + ".partial"); err == nil {
		t.Error("an empty .partial file should be removed")
	}
}
