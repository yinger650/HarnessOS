package metrics

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Keep the child unreaped until its actual /proc state is Z. Closing stdout
// alone would race the kernel's final transition to a zombie.
func TestExitedBeforeReap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", "print('ready',flush=True); import sys; sys.stdin.read()")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOS_HOME=" + cmd.Dir, "HOME=" + cmd.Dir, "PATH=" + os.Getenv("PATH")}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			in.Close()
			cmd.Wait()
		}
	}()
	if ready, err := bufio.NewReader(out).ReadString('\n'); err != nil || ready != "ready\n" {
		t.Fatal("missing live child", err)
	}
	pid := cmd.Process.Pid
	sampler := NewSampler()
	now := time.Now()
	if live := sampler.Sample(pid, now); live.Stale || live.RssBytes == nil || *live.RssBytes <= 0 {
		t.Fatal("missing live baseline")
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), ") Z ") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("did not observe child exit")
		case <-ticker.C:
		}
	}
	for tick := 1; tick <= 2; tick++ {
		if tick == 2 {
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		}
		sample := sampler.Sample(pid, now.Add(time.Duration(tick)*2*time.Second))
		if !sample.Stale || sample.RssBytes != nil || sample.CpuPct != nil || sample.Reason == nil || sample.Scope != "partial" {
			t.Errorf("after exit, reaped=%v: stale=%v scope=%s rssPresent=%v cpuPresent=%v", tick == 2, sample.Stale, sample.Scope, sample.RssBytes != nil, sample.CpuPct != nil)
		}
	}
}
