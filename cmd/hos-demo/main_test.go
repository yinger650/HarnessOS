package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/onepage"
)

func dir(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestExecutableAndReader(t *testing.T) {
	exe := filepath.Join(dir(t), "演示 包", "hos-demo")
	if err := os.Mkdir(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-buildvcs=false", "-mod=readonly", "-o", exe, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %s %v", output, err)
	}
	link := filepath.Join(dir(t), "alias")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	output := filepath.Join(dir(t), "one-page.json")
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, link, args...)
		cmd.Dir = filepath.Dir(link)
		cmd.Env = []string{"HOS_SERVICE_ID=demo-brief", "HOS_RUN_ID=synthetic-run",
			"HOS_ONEPAGE_FILE=" + output, "HOS_CONTROL_SECRET=fake-private-marker"}
		return cmd
	}
	raw, err := command("--manifest").Output()
	if err != nil || !json.Valid(raw) {
		t.Fatalf("expected a JSON manifest: %v", err)
	}
	parsed, err := contracts.ParseManifest(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	w, ok := parsed.(*contracts.Worker)
	if !ok || w.ID != "demo-brief" || len(w.Argv) != 1 || w.Argv[0] != exe || w.CWD != filepath.Dir(exe) ||
		w.Profile == nil || *w.Profile != "ai" || w.OnePage == nil || w.OnePage.Version != "hos.page/v1" || w.HealthPort != nil {
		t.Fatal("manifest did not resolve its own offline AI worker")
	}
	if err := command("--manifest", "anything").Run(); err == nil {
		t.Fatal("accepted extra arguments")
	}
	if _, err := os.Lstat(output); !os.IsNotExist(err) {
		t.Fatal("manifest operation produced a service frame")
	}
	cmd := command()
	cmd.Path, cmd.Args, cmd.Dir = w.Argv[0], w.Argv, w.CWD
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	reader := onepage.New(w.ID, "synthetic-run", output, 0)
	decoder := json.NewDecoder(out)
	var previous os.FileInfo
	begin := time.Now()
	for i := int64(1); i <= 3; i++ {
		var log map[string]string
		if err := decoder.Decode(&log); err != nil {
			t.Fatal(err)
		}
		if _, err := time.Parse(time.RFC3339Nano, log["at"]); err != nil {
			t.Fatal(err)
		}
		if len(log) != 4 || log["level"] != "info" || log["event"] != "demo.progress" ||
			!strings.Contains(log["message"], "模拟资料整理") || strings.Contains(log["message"], "synthetic-run") ||
			strings.Contains(log["message"], "fake-private-marker") || strings.Contains(log["message"], output) {
			t.Fatal("invalid progress log")
		}
		info, err := os.Lstat(output)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 ||
			(previous != nil && os.SameFile(previous, info)) {
			t.Fatal("expected an atomic private file replacement")
		}
		previous = info
		page, changed := reader.Refresh(begin.Add(time.Duration(i-1)*3*time.Second), false, false)
		if !changed || page.Freshness != "fresh" || page.Snapshot == nil || page.Snapshot.Sequence != i ||
			*page.Title != "本地资料简报" || page.Snapshot.Stages == nil || len(*page.Snapshot.Stages) != 3 ||
			page.Snapshot.Metrics == nil || len(*page.Snapshot.Metrics) != 3 {
			t.Fatalf("bad host projection at step %d: %s", i, page.Freshness)
		}
		frame := page.Snapshot
		if i < 3 && (frame.State != "working" || frame.Report != nil) {
			t.Fatal("premature report")
		}
		if i == 3 && (frame.State != "needs_review" || frame.Report == nil || frame.Report.Label != "查看简报" ||
			!strings.HasPrefix(frame.Report.Text, "社区周末活动简报（模拟数据）") || (*frame.Metrics)[0].Value != "100%") {
			t.Fatal("missing completed report")
		}
	}
	if time.Since(begin) < 5500*time.Millisecond {
		t.Fatal("worker did not pace three-second updates")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || stderr.Len() != 0 {
		t.Fatalf("unclean stop: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(output))
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(output) {
		t.Fatal("unexpected output files")
	}
}

func TestCompletedHeartbeat(t *testing.T) {
	page := snapshot("r-1", 4)
	if page.Sequence != 4 || page.RunID != "r-1" || page.State != "needs_review" || page.Report == nil {
		t.Fatal("finished heartbeat lost report")
	}
	if len(*page.Metrics) != 3 || (*page.Metrics)[1].Value != "6 条" || (*page.Metrics)[2].Value != "4 条" {
		t.Fatal("deduplication metrics")
	}
	if strings.Count(page.Report.Text, "• ") != 4 {
		t.Fatal("expected four distinct notes")
	}
	for _, stage := range *page.Stages {
		if stage.Status != "done" {
			t.Fatal("unfinished stage")
		}
	}
}

func TestInvalidHost(t *testing.T) {
	t.Chdir(dir(t))
	path := filepath.Join(dir(t), "page.json")
	for _, tc := range []struct{ service, run, file string }{
		{"other", "r-1", path}, {"demo-brief", "", path}, {"demo-brief", strings.Repeat("r", 101), path},
		{"demo-brief", "r-1", ""}, {"demo-brief", "r-1", "relative.json"},
		{"demo-brief", "r-1", filepath.Dir(path) + "/../outside.json"},
	} {
		t.Setenv("HOS_SERVICE_ID", tc.service)
		t.Setenv("HOS_RUN_ID", tc.run)
		t.Setenv("HOS_ONEPAGE_FILE", tc.file)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		var out bytes.Buffer
		err := serve(ctx, &out)
		cancel()
		if err == nil || out.Len() != 0 {
			t.Fatal("accepted invalid host environment")
		}
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("wrote a frame")
	}
}

func TestRefuseExistingOutput(t *testing.T) {
	home := dir(t)
	target := filepath.Join(home, "existing")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(home, "alias")
	if err := os.Symlink(target, linked); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "outside")
	if err := os.Symlink(dir(t), alias); err != nil {
		t.Fatal(err)
	}
	shared := dir(t)
	if err := os.Chmod(shared, 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{target, linked, filepath.Join(alias, "page.json"), filepath.Join(shared, "page.json")} {
		if p, err := openPublisher(path); err == nil {
			p.root.Close()
			t.Fatal("accepted pre-existing or unsafe destination")
		}
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep" {
		t.Fatal("changed an existing file")
	}
}

func TestOutputReplacement(t *testing.T) {
	path := filepath.Join(dir(t), "frame.json")
	p, err := openPublisher(path)
	if err != nil {
		t.Fatal(err)
	}
	defer p.root.Close()
	if err := p.write(snapshot("r-1", 1)); err != nil {
		t.Fatal(err)
	}
	other := path + ".other"
	if err := os.WriteFile(other, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	if err := p.write(snapshot("r-1", 2)); err == nil {
		t.Fatal("replaced another writer's page")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatal("changed another writer's output")
	}
}
