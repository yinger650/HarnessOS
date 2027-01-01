package logpipe

import "syscall"

// Linux containers can lack a reaping init process. Confine intentional
// orphans to this test process. Never change subreaper status in hosd.
func init() {
	const prSetChildSubreaper = 36
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0, 0, 0, 0); errno != 0 {
		panic(errno)
	}
}
