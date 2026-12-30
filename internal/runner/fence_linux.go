package runner

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// landlockNeeded came with Linux 6.2. Under an older version a file outside the fence could still be emptied.
const landlockNeeded = 3

// fileRights are those a rule on a single file may give.
const fileRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
	unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE

const allRights = fileRights | unix.LANDLOCK_ACCESS_FS_READ_DIR | unix.LANDLOCK_ACCESS_FS_REFER |
	unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
	unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SYM |
	unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
	unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK

func fenceFault() error {
	version, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return landlockFault(int(version), errno)
}

func landlockFault(version int, errno unix.Errno) error {
	switch {
	case errno == unix.EOPNOTSUPP:
		return errors.New("the Landlock of this kernel was switched off when it started (its lsm= setting)")
	case errno != 0:
		return fmt.Errorf("this kernel offers no Landlock: %w", errno)
	case version < landlockNeeded:
		return fmt.Errorf("the Landlock of this kernel is version %d, and the fence needs %d, which came with Linux 6.2", version, landlockNeeded)
	}
	return nil
}

// fencedStart as the first argument makes this program fence itself in and become the command after the bounds, which
// end at endOfBounds: all of them are whole paths, so none can be read as it.
const (
	fencedStart = "start-in-fence"
	endOfBounds = "--"
)

func (b *bounds) confine(args []string) []string {
	return slices.Concat([]string{"/proc/self/exe", fencedStart, b.home, b.temp, b.dir}, b.signIn, []string{endOfBounds, b.command}, args)
}

// The start is no command of cheapshot's main, because a test binary has another one: started with these arguments, it
// would run all its tests again, and they would start it again.
func init() {
	end := slices.Index(os.Args, endOfBounds)
	if end < 5 || end+1 == len(os.Args) || os.Args[1] != fencedStart {
		return
	}
	command := os.Args[end+1:]
	b := bounds{home: os.Args[2], temp: os.Args[3], dir: os.Args[4], signIn: os.Args[5:end], command: command[0]}
	fmt.Fprintln(os.Stderr, "not started inside the fence:", b.become(command))
	os.Exit(1)
}

// become returns only when it fails. Landlock has no rule that closes a folder: what no rule opens is closed. So all
// that lies beside the closed folders is opened, piece by piece.
func (b *bounds) become(args []string) error {
	// The rules bind the thread that asks for them, and the command takes over from that thread alone.
	runtime.LockOSThread()
	attr := unix.LandlockRulesetAttr{Access_fs: allRights}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0) //nolint:gosec // x/sys has no function for it
	if errno != 0 {
		return fmt.Errorf("the rules of Landlock: %w", errno)
	}
	rules := int(fd) //nolint:gosec // a file descriptor

	closed := []string{b.home, b.temp}
	for _, shared := range []string{"/tmp", "/var/tmp", "/dev/shm", "/run/user"} {
		if path, err := filepath.EvalSymlinks(shared); err == nil {
			closed = append(closed, path)
		}
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	for _, path := range slices.Clone(closed) {
		closed = append(closed, alsoAt(path, string(mounts))...)
	}
	for _, path := range outside("/", closed) {
		_ = open(rules, path, allRights) // what is gone by now, or takes no rule, stays closed
	}
	opened := map[string]uint64{b.dir: allRights, b.command: unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE}
	for _, file := range b.signIn {
		opened[file] = fileRights
	}
	for path, rights := range opened {
		if err := open(rules, path, rights); err != nil {
			return fmt.Errorf("a rule for %s: %w", path, err)
		}
	}

	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); errno != 0 {
		return fmt.Errorf("taking on the rules of Landlock: %w", errno)
	}
	return fmt.Errorf("%s: %w", b.command, syscall.Exec(b.command, args, os.Environ())) //nolint:gosec // the command of the line-up
}

// outside returns path, or when a closed folder lies in it, what lies beside that. A folder that cannot be listed stays
// closed.
func outside(path string, closed []string) (paths []string) {
	if slices.Contains(closed, path) {
		return nil
	}
	if !slices.ContainsFunc(closed, func(c string) bool { _, ok := within(path, c); return ok }) {
		return []string{path}
	}
	entries, _ := os.ReadDir(path)
	for _, entry := range entries {
		paths = append(paths, outside(filepath.Join(path, entry.Name()), closed)...)
	}
	return paths
}

// within returns the way from folder to path when path lies in it or is it.
func within(folder, path string) (way string, ok bool) {
	way, err := filepath.Rel(folder, path)
	return way, err == nil && filepath.IsLocal(way)
}

// alsoAt returns every place where path, or a part of it, is mounted, by the text of /proc/self/mountinfo: a rule
// holds for a place, and what is closed at one would be open at another.
func alsoAt(path, mountinfo string) (places []string) {
	type mount struct{ device, root, at string }
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var mounts []mount
	var holder mount
	var inHolder string
	for line := range strings.Lines(mountinfo) {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		m := mount{fields[2], unescape.Replace(fields[3]), unescape.Replace(fields[4])}
		mounts = append(mounts, m)
		if way, ok := within(m.at, path); ok && len(m.at) >= len(holder.at) {
			holder, inHolder = m, filepath.Join(m.root, way)
		}
	}
	for _, m := range mounts {
		if m.device != holder.device {
			continue
		}
		if way, ok := within(m.root, inHolder); ok {
			places = append(places, filepath.Join(m.at, way))
		} else if _, ok := within(inHolder, m.root); ok {
			places = append(places, m.at)
		}
	}
	return places
}

// open gives the rights to path and all in it. A link is not followed: it may lead into a closed folder.
func open(rules int, path string, rights uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd) //nolint:errcheck // nothing was written
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		rights &= fileRights
	}
	rule := unix.LandlockPathBeneathAttr{Allowed_access: rights, Parent_fd: int32(fd)}                                                                                  //nolint:gosec // a file descriptor
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(rules), unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 { //nolint:gosec // as above
		return errno
	}
	return nil
}
