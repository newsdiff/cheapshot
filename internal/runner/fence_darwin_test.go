package runner

import (
	"os/exec"
	"strings"
	"testing"
)

// The question put to authd here is one that never opens a window, also where the fence would let it through.
func TestFence_NoWindowForAKeychain(t *testing.T) {
	run := func(args []string) (string, error) {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput() //nolint:gosec // security, alone or through sandbox-exec
		return string(out), err
	}
	question := []string{"authorizationdb", "read", "system.keychain.create.loginkc"}
	b := bounds{home: t.TempDir(), temp: t.TempDir(), dir: t.TempDir(), command: "/usr/bin/security"}
	if out, err := run(append([]string{b.command}, question...)); err != nil {
		t.Skipf("authd does not answer outside the fence either: %v: %s", err, out)
	}
	if out, err := run(b.confine(question)); err == nil {
		t.Errorf("authd answered inside the fence: %s", out)
	}
	// It ends with 1 also when all is well.
	if out, _ := run(b.confine([]string{"error", "0"})); !strings.Contains(out, "No error") {
		t.Errorf("the command did not start inside the fence: %s", out)
	}
}
