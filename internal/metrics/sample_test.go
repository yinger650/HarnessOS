package metrics

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSampleGroup(t *testing.T) {
	now := time.Date(2026, 1, 1, 1, 0, 0, 0, time.FixedZone("local", 3600))
	rows := []process{
		{pid: 10, ppid: 1, pgid: 10, start: "a", cpu: 2 * time.Second, rss: 1024},
		{pid: 11, ppid: 10, pgid: 10, start: "b", cpu: 3 * time.Second, rss: 2048},
		{pid: 12, ppid: 1, pgid: 12, start: "c", cpu: 9 * time.Second, rss: 9999},
	}
	s := NewSampler()
	first := s.observe(10, now, rows, nil)
	if first.At != "2026-01-01T00:00:00Z" || first.CpuPct != nil || first.Reason == nil || first.RssBytes == nil || *first.RssBytes != 3072 || first.Stale {
		t.Fatalf("first %+v", first)
	}
	for i := 1; i <= 30; i++ {
		rows[0].cpu += 2 * time.Second
		rows[1].cpu += time.Second
		rows[2].cpu += 10 * time.Second
		// A member can appear in both the group and the parent's child list.
		got := s.observe(10, now.Add(time.Duration(i)*2*time.Second), append(rows, rows[1]), nil)
		if got.CpuPct == nil || *got.CpuPct != 150 || got.RssBytes == nil || *got.RssBytes != 3072 || got.Scope != "group" || got.Stale || got.Reason != nil {
			t.Fatalf("tick %d: %+v", i, got)
		}
	}
}

func TestMissingOrChangedProcess(t *testing.T) {
	s := NewSampler()
	now := time.Now()
	root := process{pid: 10, pgid: 10, start: "a", cpu: 2 * time.Second, rss: 100}
	child := process{pid: 11, ppid: 10, pgid: 10, start: "b", cpu: 3 * time.Second, rss: 200}
	s.observe(10, now, []process{root, child}, nil)
	next := func(rows ...process) {
		now = now.Add(2 * time.Second)
		got := s.observe(10, now, rows, nil)
		if got.Scope != "partial" || got.Reason == nil || got.RssBytes == nil || *got.RssBytes != 100 || (got.CpuPct != nil && *got.CpuPct != 0) {
			t.Errorf("partial %+v", got)
		}
	}
	escaped := child
	escaped.pgid = 11
	next(root, escaped)
	broken := child
	broken.unavailable = true
	next(root, broken)
	reused := root
	reused.start = "replacement"
	reused.cpu = 100 * time.Second
	next(reused)
	reused.cpu = time.Millisecond
	next(reused)
	for _, err := range []error{nil, errors.New("test permission failure")} {
		got := s.observe(10, now, nil, err)
		if !got.Stale || got.Scope != "partial" || got.RssBytes != nil || got.CpuPct != nil || got.Reason == nil {
			t.Fatalf("missing %+v", got)
		}
	}
	if got := s.Sample(0, now); !got.Stale || got.RssBytes != nil || got.Reason == nil {
		t.Fatal("invalid pgid", got)
	}
}

func TestClockReset(t *testing.T) {
	now := time.Now()
	rows := []process{{pid: 10, pgid: 10, start: "a", rss: 10}}
	s := NewSampler()
	for _, delta := range []time.Duration{0, -time.Second, 7 * time.Second, time.Hour} {
		s.observe(10, now, rows, nil)
		got := s.observe(10, now.Add(delta), rows, nil)
		if got.CpuPct != nil || got.Reason == nil || got.RssBytes == nil {
			t.Fatal(delta, got)
		}
	}
	if Stale(now, now.Add(6*time.Second)) || !Stale(now, now.Add(6*time.Second+1)) || !Stale(now, now.Add(-time.Second)) || !Stale(time.Time{}, now) {
		t.Fatal("stale boundary")
	}
}

func TestSharedTick(t *testing.T) {
	count := 0
	cache := sharedSnapshot{load: func() ([]process, error) {
		count++
		return []process{{pid: count}}, nil
	}}
	now := time.Now()
	for i, tc := range []struct {
		pgid int
		at   time.Time
		want int
	}{
		{1, now, 1}, {2, now, 1}, {2, now, 2}, {3, now.Add(2 * time.Second), 3},
	} {
		rows, err := cache.read(tc.pgid, tc.at)
		if err != nil || rows[0].pid != tc.want {
			t.Fatalf("tick %d count=%d err=%v", i, count, err)
		}
	}
}

func TestPSFormat(t *testing.T) {
	for raw, want := range map[string]time.Duration{
		"1:02.34": 62340 * time.Millisecond, "01:02:03": 3723 * time.Second,
		"2-00:00:01.01": 48*time.Hour + 1010*time.Millisecond,
	} {
		row, err := parsePS(" 128 1 128 S+ Tue Jun  2 02:00:00 2026 " + raw + " 1024 ")
		if err != nil || row.pid != 128 || row.ppid != 1 || row.pgid != 128 || row.cpu != want || row.rss != 1<<20 || row.start == "" {
			t.Fatal(raw, row, err)
		}
	}
	for _, bad := range []string{"", "10", "1 2 3 S day month dd hh:mm:ss year bad 9", "1 2 3 S day month dd hh:mm:ss year 1:01.00 -1"} {
		if _, err := parsePS(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// The same test runs on macOS CI. The A04 parent and its child block on
// sigwait/read after their ready events, so ps and the sampler see steady RSS.
func TestProcessGroupFixture(t *testing.T) {
	fixture, err := filepath.Abs("../../tests/fixtures/process.py")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	id := filepath.Base(filepath.Dir(home))
	seconds := 25
	if os.Getenv("HOS_T14_STEADY") == "1" {
		seconds = 360
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds+5)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", fixture, "spawn", "--timeout", strconv.Itoa(seconds))
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "HOS_HOME=" + home, "HOS_RUN_ID=" + id, "PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Error(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	var child, claimed int
	decoder := json.NewDecoder(out)
	for range 2 {
		var event struct {
			Event, RunID     string
			PID, PPID, Child int
		}
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if event.Event != "ready" || event.RunID != id {
			t.Fatal("invalid fixture event")
		}
		if event.PID == cmd.Process.Pid {
			claimed = event.Child
		} else if event.PPID == cmd.Process.Pid {
			child = event.PID
		}
	}
	if child <= 0 || child != claimed {
		t.Fatal("invalid child identity")
	}
	s := NewSampler()
	now := time.Now()
	first := s.Sample(cmd.Process.Pid, now)
	if first.RssBytes == nil || *first.RssBytes <= 0 || first.Scope != "group" {
		t.Fatal(first)
	}
	reference := func() (int64, time.Duration) {
		ref, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(cmd.Process.Pid)+","+strconv.Itoa(child), "-o", "pid=", "-o", "rss=", "-o", "time=").Output()
		if err != nil {
			t.Fatal(err)
		}
		columns := strings.Fields(string(ref))
		if len(columns) != 6 {
			t.Fatalf("expected two rows of counters, saw %d fields", len(columns))
		}
		seen := map[int]bool{}
		var rss int64
		var cpu time.Duration
		for i := 0; i < 6; i += 3 {
			pid, err := strconv.Atoi(columns[i])
			if err != nil || seen[pid] || (pid != cmd.Process.Pid && pid != child) {
				t.Fatal("invalid PID in reference")
			}
			seen[pid] = true
			kb, err := strconv.ParseInt(columns[i+1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			elapsed, err := psTime(columns[i+2])
			if err != nil {
				t.Fatal(err)
			}
			rss += kb * 1024
			cpu += elapsed
		}
		return rss, cpu
	}
	// Short CI replay checks group identity, not the ten-second acceptance gate.
	rss, prior := reference()
	got := s.Sample(cmd.Process.Pid, now.Add(2*time.Second))
	if got.Scope != "group" || got.Stale || got.RssBytes == nil || rss == 0 || math.Abs(float64(*got.RssBytes-rss)/float64(rss)) > .10 || got.CpuPct == nil || *got.CpuPct < 0 || *got.CpuPct > 5 {
		t.Fatalf("expected two idle processes, ps RSS %d, sample %+v", rss, got)
	}
	t.Logf("group RSS=%d ps RSS=%d cpuPct=%.2f", *got.RssBytes, rss, *got.CpuPct)
	if os.Getenv("HOS_T14_STEADY") != "1" {
		return
	}

	// T14 on the test host: 30 windows of five real two-second intervals.
	s = NewSampler()
	last := time.Now()
	s.Sample(cmd.Process.Pid, last)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var cpuErrors, rssErrors []float64
	for i := 1; i <= 30; i++ {
		begin := last
		var weighted float64
		for range 5 {
			at := <-ticker.C
			got = s.Sample(cmd.Process.Pid, at)
			if got.Scope != "group" || got.Stale || got.RssBytes == nil || got.CpuPct == nil {
				t.Fatal("unreliable window", i)
			}
			weighted += *got.CpuPct * at.Sub(last).Seconds()
			last = at
		}
		refRSS, refCPU := reference()
		secs := last.Sub(begin).Seconds()
		cpu, expected := weighted/secs, 100*(refCPU-prior).Seconds()/secs
		prior = refCPU
		if refRSS <= 0 {
			t.Fatal("missing reference memory")
		}
		t.Logf("window=%d cpuPct=%.3f psCpuPct=%.3f rss=%d psRSS=%d", i, cpu, expected, *got.RssBytes, refRSS)
		cpuErrors = append(cpuErrors, math.Abs(cpu-expected))
		rssErrors = append(rssErrors, math.Abs(float64(*got.RssBytes-refRSS)/float64(refRSS)))
	}
	median := func(values []float64) float64 { slices.Sort(values); return (values[14] + values[15]) / 2 }
	cpuError, rssError := median(cpuErrors), median(rssErrors)
	t.Logf("median CPU absolute error %.3f points, RSS relative error %.2f%%", cpuError, 100*rssError)
	if cpuError > 5 || rssError > .10 {
		t.Fatal("T14 median thresholds exceeded")
	}
}

// Compare a nonzero CPU delta against the child's own process clock, avoiding
// shared assumptions between /bin/ps and the macOS sampler.
func TestBusyGroup(t *testing.T) {
	const program = `
import time
print("ready",flush=True)
input()
start=time.process_time()
while time.process_time()-start<0.6:
    sum(range(10000))
print(time.process_time()-start,flush=True)
input()
`
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", program)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "HOS_HOME=" + home, "PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Write([]byte{'\n'})
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	reader := bufio.NewReader(out)
	if ready, err := reader.ReadString('\n'); err != nil || ready != "ready\n" {
		t.Fatal("busy fixture not ready", err)
	}
	s := NewSampler()
	start := time.Now()
	s.Sample(cmd.Process.Pid, start)
	if _, err := in.Write([]byte{'\n'}); err != nil {
		t.Fatal(err)
	}
	row, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now()
	got := s.Sample(cmd.Process.Pid, end)
	cpu, err := strconv.ParseFloat(strings.TrimSpace(row), 64)
	expected := 100 * cpu / end.Sub(start).Seconds()
	if err != nil || got.CpuPct == nil || expected <= 0 || math.Abs(*got.CpuPct-expected) > 5 {
		t.Fatalf("measured %+v process clock %.2f", got, expected)
	}
	t.Logf("measured %.2f process clock %.2f", *got.CpuPct, expected)
}

func TestExitedPSFormat(t *testing.T) {
	for _, state := range []string{"Z", "Z+", "Zs+", "X"} {
		p, err := parsePS("128 1 128 " + state + " Tue Jun  2 02:00:00 2026 0:00.00 0")
		if err != nil || !p.unavailable || p.pid != 128 || p.pgid != 128 {
			t.Errorf("unrecognized exit state %q", state)
		}
	}
	// The remaining live members are still measurable as a partial group.
	live := process{pid: 9, pgid: 9, rss: 1024, start: "parent"}
	dead, _ := parsePS("10 9 9 Z+ Tue Jun  2 02:00:00 2026 0:02.34 50")
	got := NewSampler().observe(9, time.Now(), []process{live, dead}, nil)
	if got.Stale || got.Scope != "partial" || got.RssBytes == nil || *got.RssBytes != 1024 {
		t.Fatalf("mixed group %+v", got)
	}
}
