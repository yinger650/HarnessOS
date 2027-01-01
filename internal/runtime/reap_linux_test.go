package runtime

import "golang.org/x/sys/unix"

// Keep intentional orphans in the test process so exited() can reap them on
// container hosts whose PID 1 ignores child exits. Never applied in hosd.
func init() {
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		panic(err)
	}
}
