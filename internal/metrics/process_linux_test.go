package metrics

import (
	"strings"
	"testing"
	"time"
)

func TestProcStat(t *testing.T) {
	// comm can include parentheses and whitespace. Child ticks are excluded.
	raw := "7 (name ) \nx) S 2 7 0 0 0 0 0 0 0 0 120 25 100 100 0 0 0 0 410 999 8"
	p, err := parseStat(raw, 100, 4096)
	if err != nil || p.pid != 7 || p.ppid != 2 || p.pgid != 7 || p.cpu != 1450*time.Millisecond || p.start != "410" || p.rss != 32768 {
		t.Fatal(p, err)
	}
	for _, state := range []string{"Z", "X", "x"} {
		dead, err := parseStat(strings.Replace(raw, ") S ", ") "+state+" ", 1), 100, 4096)
		if err != nil || !dead.unavailable || dead.pid != 7 || dead.pgid != 7 {
			t.Errorf("exit state %q treated as live", state)
		}
	}
	for _, bad := range []string{"7 (broken) S 2 7", "", raw + "oops"} {
		if _, err := parseStat(bad, 100, 4096); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
