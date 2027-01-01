package metrics

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func readProcesses() ([]process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// BSD ps exposes CPU time in hundredths, RSS in KiB and a full start time.
	// Use cumulative time, not the kernel's smoothed %cpu.
	cmd := exec.CommandContext(ctx, "/bin/ps", "-A", "-ww", "-o", "pid=", "-o", "ppid=", "-o", "pgid=",
		"-o", "state=", "-o", "lstart=", "-o", "time=", "-o", "rss=")
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var rows []process
	for line := range strings.Lines(string(raw)) {
		p, err := parsePS(line)
		if p.pid <= 0 {
			continue
		}
		p.unavailable = p.unavailable || err != nil
		rows = append(rows, p)
	}
	return rows, nil
}
