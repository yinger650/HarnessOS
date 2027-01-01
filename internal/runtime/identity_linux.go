package runtime

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func systemBootID() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data)), err
}

func inspect(pid int) (Identity, error) {
	// Pin /proc/<pid> so that owner and start time cannot be mixed across
	// two processes when the PID is reused between reads.
	proc, err := os.OpenRoot("/proc/" + strconv.Itoa(pid))
	if errors.Is(err, os.ErrNotExist) {
		return Identity{}, os.ErrProcessDone
	}
	if err != nil {
		return Identity{}, err
	}
	defer proc.Close()
	entry, err := proc.Stat(".")
	if err != nil {
		return Identity{}, err
	}
	data, err := proc.ReadFile("stat")
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return Identity{}, os.ErrProcessDone
	}
	if err != nil {
		return Identity{}, err
	}
	// comm can contain spaces and parentheses. Fields after it are indexed
	// from state (3), with pgrp at 5 and starttime at 22.
	row := string(data)
	end := strings.LastIndexByte(row, ')')
	fields := strings.Fields(row[end+1:])
	if end < 0 || len(fields) < 20 {
		return Identity{}, ErrIdentity
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return Identity{}, os.ErrProcessDone
	}
	pgid, err := strconv.Atoi(fields[2])
	if err != nil {
		return Identity{}, err
	}
	started, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return Identity{}, err
	}
	boot, err := bootID()
	return Identity{PID: pid, PGID: pgid, UID: int(entry.Sys().(*syscall.Stat_t).Uid), BootID: boot, StartTime: started}, err
}

func group(pgid int) (members, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	live := members{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		if actual, err := unix.Getpgid(pid); err != nil || actual != pgid {
			continue
		}
		member, err := inspect(pid)
		if errors.Is(err, os.ErrProcessDone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if member.PGID == pgid {
			live[pid] = member
		}
	}
	return live, nil
}
