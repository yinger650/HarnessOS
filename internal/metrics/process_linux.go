package metrics

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Linux reports per-process CPU in USER_HZ, not necessarily kernel HZ.
// AT_CLKTCK from the ELF auxiliary vector is the sysconf(_SC_CLK_TCK) value.
var clockTicks = sync.OnceValues(func() (int64, error) {
	data, err := os.ReadFile("/proc/self/auxv")
	if err != nil {
		return 0, err
	}
	const word = strconv.IntSize / 8
	value := func(b []byte) int64 {
		if word == 4 {
			return int64(binary.NativeEndian.Uint32(b))
		}
		return int64(binary.NativeEndian.Uint64(b))
	}
	for len(data) >= word*2 {
		if value(data) == 17 && value(data[word:]) > 0 {
			return value(data[word:]), nil
		}
		data = data[word*2:]
	}
	return 0, errors.New("missing Linux clock frequency")
})

func readProcesses() ([]process, error) {
	hz, err := clockTicks()
	if err != nil {
		return nil, err
	}
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	rows := make([]process, 0, len(dirs))
	for _, entry := range dirs {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		p, parseErr := parseStat(string(raw), hz, int64(os.Getpagesize()))
		if err != nil || parseErr != nil || p.pid != pid {
			// A short-lived process may have exited during enumeration.
			pgid, err := syscall.Getpgid(pid)
			if err != nil {
				continue
			}
			p = process{pid: pid, pgid: pgid, unavailable: true}
		}
		rows = append(rows, p)
	}
	return rows, nil
}

func parseStat(raw string, hz, pageSize int64) (process, error) {
	// /proc/PID/stat field 2 (comm) is unescaped, even for ')' and newlines.
	sep, end := strings.Index(raw, " ("), strings.LastIndexByte(raw, ')')
	if sep < 1 || end < sep+2 || hz < 1 || pageSize < 1 {
		return process{}, errProcess
	}
	fields := strings.Fields(raw[end+1:])
	if len(fields) < 22 {
		return process{}, errProcess
	}
	pid, err1 := strconv.Atoi(raw[:sep])
	ppid, err2 := strconv.Atoi(fields[1])
	pgid, err3 := strconv.Atoi(fields[2])
	user, err4 := strconv.ParseInt(fields[11], 10, 64)
	kernel, err5 := strconv.ParseInt(fields[12], 10, 64)
	_, err6 := strconv.ParseUint(fields[19], 10, 64)
	pages, err7 := strconv.ParseInt(fields[21], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil || err7 != nil ||
		pid <= 0 || ppid < 0 || pgid <= 0 || user < 0 || kernel < 0 || pages < 0 || pages > math.MaxInt64/pageSize || user > math.MaxInt64-kernel {
		return process{}, errProcess
	}
	// utime + stime only. cutime/cstime would double-count children.
	ticks := user + kernel
	cpu := time.Duration(ticks/hz)*time.Second + time.Duration(ticks%hz)*time.Second/time.Duration(hz)
	return process{pid: pid, ppid: ppid, pgid: pgid, start: fields[19], cpu: cpu, rss: pages * pageSize,
		unavailable: exited(fields[0])}, nil
}
