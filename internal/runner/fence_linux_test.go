package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLandlockFault_SaysWhichMeansIsMissing(t *testing.T) {
	for _, tt := range []struct {
		version int
		errno   unix.Errno
		want    string
	}{
		{0, unix.ENOSYS, "this kernel offers no Landlock: function not implemented"},
		{0, unix.EOPNOTSUPP, "switched off when it started"},
		{1, 0, "is version 1, and the fence needs 3, which came with Linux 6.2"},
		{2, 0, "is version 2, and the fence needs 3"},
		{3, 0, ""},
		{7, 0, ""},
	} {
		err := landlockFault(tt.version, tt.errno)
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("version %d, %v: want %q, got %v", tt.version, tt.errno, tt.want, err)
		}
	}
}

func TestOutside_OpensAllButTheClosedFolders(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"etc", "home/me/.ssh", "home/me too", "home/other", "var/lib", "var/tmp/x"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	at := func(names ...string) (paths []string) {
		for _, name := range names {
			paths = append(paths, filepath.Join(root, name))
		}
		return paths
	}
	for _, tt := range []struct{ closed, want []string }{
		{at("home/me", "var/tmp"), at("etc", "home/me too", "home/other", "var/lib")},
		{at("home/me/.ssh", "home/me"), at("etc", "home/me too", "home/other", "var")},
		{at("home/gone"), at("etc", "home/me", "home/me too", "home/other", "var")},
		{[]string{"/"}, nil}, // a service may have the home /
	} {
		start := root
		if tt.want == nil {
			start = "/"
		}
		if got := outside(start, tt.closed); !slices.Equal(got, tt.want) {
			t.Errorf("closed %q: got %q, want %q", tt.closed, got, tt.want)
		}
	}
}

func TestAlsoAt_FindsEveryPlaceOfAFolder(t *testing.T) {
	const mounts = `22 1 8:1 / / rw - ext4 /dev/sda1 rw
30 22 8:2 / /data rw - ext4 /dev/sdb1 rw
31 22 8:2 /homes /home rw - ext4 /dev/sdb1 rw
32 22 8:2 /homes/me/my\040pictures /srv/pictures rw - ext4 /dev/sdb1 rw
33 22 8:2 /homes/other /srv/other rw - ext4 /dev/sdb1 rw
34 22 8:3 / /mnt rw - ext4 /dev/sdc1 rw
`
	for path, want := range map[string][]string{
		"/home/me":              {"/data/homes/me", "/home/me", "/srv/pictures"},
		"/home/me/my pictures":  {"/data/homes/me/my pictures", "/home/me/my pictures", "/srv/pictures"},
		"/data/homes/other/tmp": {"/data/homes/other/tmp", "/home/other/tmp", "/srv/other/tmp"},
		"/tmp":                  {"/tmp"},
	} {
		if got := alsoAt(path, mounts); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

func TestConfine_WithoutItsFenceTheCommandIsNotStarted(t *testing.T) {
	needsFence(t)
	dir := t.TempDir()
	b := bounds{home: dir, temp: dir, dir: filepath.Join(dir, "gone"), signIn: []string{"/dev/null"}, command: "/bin/echo"}
	args := b.confine([]string{"started"})
	var stderr strings.Builder
	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // this test binary
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil || len(out) != 0 || !strings.Contains(stderr.String(), "not started inside the fence: a rule for "+b.dir+": no such file or directory") {
		t.Errorf("got %q, %q, %v", out, stderr.String(), err)
	}
}
