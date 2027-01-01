// hos-demo is an offline native worker. It uses only the synthetic notes
// below and publishes one host-assigned page. It has no import or fetch mode.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/yinger650/HarnessOS/contracts"
)

const serviceID = "demo-brief"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--manifest" {
		if err := manifest(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "无法生成演示清单。")
			os.Exit(5)
		}
		return
	}
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "用法  hos-demo [--manifest]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := serve(ctx, os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法发布演示页面，请检查服务身份和私有运行目录。")
		os.Exit(5)
	}
}

func manifest(out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	ai := "ai"
	return json.NewEncoder(out).Encode(contracts.Worker{
		APIVersion: "hos.dev/v1", ID: serviceID, Kind: "worker", Version: "0.1.0",
		Argv: []string{exe}, CWD: filepath.Dir(exe), Restart: "never", StopGraceSeconds: 5,
		Profile: &ai, OnePage: &contracts.WorkerOnePage{Version: "hos.page/v1"},
	})
}

func serve(ctx context.Context, out io.Writer) error {
	run := os.Getenv("HOS_RUN_ID")
	if os.Getenv("HOS_SERVICE_ID") != serviceID || strings.TrimSpace(run) == "" ||
		!utf8.ValidString(run) || utf8.RuneCountInString(run) > 100 {
		return os.ErrInvalid
	}
	pages, err := openPublisher(os.Getenv("HOS_ONEPAGE_FILE"))
	if err != nil {
		return err
	}
	defer pages.root.Close()
	log := json.NewEncoder(out)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for seq := int64(1); ctx.Err() == nil; seq++ {
		frame := snapshot(run, seq)
		if err := pages.write(frame); err != nil {
			return err
		}
		if err := log.Encode(map[string]string{
			"at":      time.Now().UTC().Format(time.RFC3339Nano),
			"level":   "info",
			"event":   "demo.progress",
			"message": "模拟资料整理进度 " + (*frame.Metrics)[0].Value,
		}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}

func snapshot(run string, seq int64) contracts.Snapshot {
	notes := []string{
		"周六 09:00，共享花园开放 4 个种植区，现场可借用工具。",
		"周六 14:00，街角书屋举行亲子阅读会，新增 12 本绘本。",
		"周六 09:00，共享花园开放 4 个种植区，现场可借用工具。",
		"周日 10:00，旧物交换会开放 8 个摊位，请自带收纳袋。",
		"周六 14:00，街角书屋举行亲子阅读会，新增 12 本绘本。",
		"周日 15:00，社区地图工作坊还需 2 名志愿者。",
	}
	var unique []string
	for _, line := range notes {
		if !slices.Contains(unique, line) {
			unique = append(unique, line)
		}
	}
	phase := min(seq, 3)
	var stages []contracts.SnapshotStagesItem
	for i, label := range []string{"读取内置模拟资料", "合并重复记录", "撰写周末简报"} {
		status := "waiting"
		if int64(i) < phase {
			status = "done"
		} else if int64(i) == phase {
			status = "active"
		}
		stages = append(stages, contracts.SnapshotStagesItem{Label: label, Status: status})
	}
	result := "整理中"
	if phase >= 2 {
		result = fmt.Sprintf("%d 条", len(unique))
	}
	metrics := []contracts.SnapshotMetricsItem{
		{Label: "进度", Value: []string{"33%", "67%", "100%"}[phase-1]},
		{Label: "模拟资料", Value: fmt.Sprintf("%d 条", len(notes))},
		{Label: "去重后", Value: result},
	}
	page := contracts.Snapshot{
		Version: "hos.page/v1", ServiceID: serviceID, RunID: run, Sequence: seq,
		Title: "本地资料简报", State: "working", Stages: &stages, Metrics: &metrics,
		Summary: "已读取 6 条内置模拟资料，正在合并重复的活动记录。",
	}
	switch phase {
	case 2:
		page.Summary = "已合并 2 条重复记录，正在按时间整理周末活动。"
	case 3:
		page.State = "needs_review"
		page.Summary = "4 项模拟活动已整理完毕。周日的地图工作坊还缺 2 名志愿者，请审阅简报。"
		page.Report = &contracts.SnapshotReport{
			ID: "demo-weekend-v1", Label: "查看简报",
			Text: "社区周末活动简报（模拟数据）\n\n• " + strings.Join(unique, "\n• ") + "\n\n审阅提示\n请核对工作坊的志愿者名额。所有资料均为内置样例。",
		}
	}
	return page
}
