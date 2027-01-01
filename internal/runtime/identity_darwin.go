package runtime

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func systemBootID() (string, error) { return unix.Sysctl("kern.bootsessionuuid") }

func snapshot(name string, arg int) (members, error) {
	boot, err := bootID()
	if err != nil {
		return nil, err
	}
	records, err := unix.SysctlKinfoProcSlice(name, arg)
	if err != nil && !errors.Is(err, unix.ESRCH) {
		return nil, err
	}
	live := members{}
	const zombie = 5 // Darwin sys/proc.h SZOMB
	for _, record := range records {
		proc, extra := record.Proc, record.Eproc
		if proc.P_stat == zombie {
			continue
		}
		pid := int(proc.P_pid)
		start := proc.P_starttime
		live[pid] = Identity{PID: pid, PGID: int(extra.Pgid), UID: int(extra.Ucred.Uid),
			BootID: boot, StartTime: start.Sec*1_000_000 + int64(start.Usec)}
	}
	return live, nil
}

func inspect(pid int) (Identity, error) {
	live, err := snapshot("kern.proc.pid", pid)
	if err != nil {
		return Identity{}, err
	}
	if id, ok := live[pid]; ok {
		return id, nil
	}
	return Identity{}, os.ErrProcessDone
}

func group(pgid int) (members, error) { return snapshot("kern.proc.pgrp", pgid) }
