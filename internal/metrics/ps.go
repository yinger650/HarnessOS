package metrics

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

var errProcess = errors.New("invalid process counters")

// Exited processes remain visible until their parent reaps them. BSD ps
// appends flags to the state letter. Linux may expose dead tasks as X or x.
func exited(state string) bool {
	return len(state) > 0 && (state[0] == 'Z' || state[0] == 'X' || state[0] == 'x')
}

// parsePS decodes BSD ps with LC_ALL=C and no command, environment or arguments.
// Keep the parser portable so Linux CI also replays macOS-format samples.
func parsePS(raw string) (process, error) {
	f := strings.Fields(raw)
	if len(f) < 4 {
		return process{}, errProcess
	}
	pid, err1 := strconv.Atoi(f[0])
	ppid, err2 := strconv.Atoi(f[1])
	pgid, err3 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil || err3 != nil || pid <= 0 || ppid < 0 || pgid <= 0 {
		return process{}, errProcess
	}
	p := process{pid: pid, ppid: ppid, pgid: pgid, unavailable: exited(f[3])}
	if p.unavailable {
		return p, nil
	}
	if len(f) != 11 {
		return p, errProcess
	}
	p.start = strings.Join(f[4:9], " ")
	kb, err := strconv.ParseInt(f[10], 10, 64)
	if err != nil || kb < 0 || kb > math.MaxInt64/1024 {
		return p, errProcess
	}
	p.rss = kb * 1024
	p.cpu, err = psTime(f[9])
	return p, err
}

func psTime(raw string) (time.Duration, error) {
	// [[dd-]hh:]mm:ss.xx
	var total time.Duration
	if days, rest, ok := strings.Cut(raw, "-"); ok {
		n, err := strconv.ParseUint(days, 10, 16)
		if err != nil {
			return 0, errProcess
		}
		total = time.Duration(n) * 24 * time.Hour
		raw = rest
	}
	fields := strings.Split(raw, ":")
	if len(fields) == 3 {
		h, err := strconv.ParseUint(fields[0], 10, 16)
		if err != nil {
			return 0, errProcess
		}
		total += time.Duration(h) * time.Hour
		fields = fields[1:]
	}
	if len(fields) != 2 {
		return 0, errProcess
	}
	minutes, err := strconv.ParseUint(fields[0], 10, 24)
	if err != nil {
		return 0, errProcess
	}
	seconds, err := time.ParseDuration(fields[1] + "s")
	if err != nil || seconds < 0 || seconds >= time.Minute {
		return 0, errProcess
	}
	return total + time.Duration(minutes)*time.Minute + seconds, nil
}
