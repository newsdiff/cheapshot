package runner

import (
	"fmt"
	"os"
	"slices"
)

const sandboxExec = "/usr/bin/sandbox-exec"

// agy offers a renewed sign-in to the keychain first. The home of a call has none, so the system would ask the user, in a
// window and through authd, to make one. Without authd that save fails at once, and agy turns to the file.
const fenceProfile = `(version 1)
(allow default)
(deny file-read-data file-write*
  (subpath (param "HOME")) (subpath (param "TEMP"))
  (subpath "/private/tmp") (subpath "/private/var/tmp") (subpath "/private/var/folders"))
(allow file-read-data (literal (param "AGY")))
(allow file-read-data file-write* (subpath (param "DIR")))
(deny mach-lookup (global-name "com.apple.authd"))`

func fenceFault() error {
	_, err := os.Stat(sandboxExec)
	return err
}

func (b *bounds) confine(args []string) []string {
	profile, params := fenceProfile, []string{"-D", "AGY=" + b.command, "-D", "DIR=" + b.dir, "-D", "TEMP=" + b.temp, "-D", "HOME=" + b.home}
	for i, file := range b.signIn {
		profile += fmt.Sprintf("\n(allow file-read-data file-write* (literal (param \"SIGN-IN-%d\")))", i)
		params = append(params, "-D", fmt.Sprintf("SIGN-IN-%d=%s", i, file))
	}
	return slices.Concat([]string{sandboxExec, "-p", profile}, params, []string{b.command}, args)
}
