# KB-metrics-exit 进程已退出但回收前被显示为零开销运行中

## 适用范围

B03 / T14，a2f562c 的独立复核。Linux 的 /proc/PID/stat 返回 Z、X 或 x，或 macOS 的 ps 状态以 Z 开头。Linux 真实进程和 BSD 文本回放已验证。未据此判断可否发送信号。

## 现象与影响

单进程组已经退出，父进程尚未 wait。CPU 和 RSS 显示为有效零值，scope 仍为 group。父进程回收后才变为缺样，短暂误导使用者。

## 复现步骤

临时目录创建带独立 PGID 的只读管道夹具。收到 ready 事件后先采样，关闭输入让子进程自行退出。读取该子进程的状态，确认进入 Z 后再采一次，最后 wait 并采第三次。仅回收本测试直接创建的子进程。

## 排查与根因

Linux 进程表在 wait 之前保留 PID 和 PGID。原解析器读取它的累计时间与驻留页计数，跳过了状态字段。Darwin 命令也没有请求状态。进程表中仍有条目不能证明它还在运行。

## 修复与回退

保留进程身份，显式标记终止状态的计数不可用。BSD ps 额外请求状态，按首字符识别终止状态和附加标志。组内还有活动成员时只计入它们并标记 partial。全组不可用时同时返回 stale、原因和空 CPU/RSS。若采样格式不兼容，暂停展示受影响指标，保留回收和身份检查，单独回退采样层。

## 回归验证

tests/test_observability.py::test_exited_group_is_unavailable 检查 TestExitedPSFormat 以及 Linux 上的 TestExitedBeforeReap 和 TestProcStat。可在 Linux 执行 go test -count=3 -run 'Test(ExitedBeforeReap|ExitedPSFormat|ProcStat|PSFormat)$' ./internal/metrics。首次在回收前得到 stale=false 且 CPU/RSS 都有值。修复后三次通过，回收前后都为缺样，含活动成员的组仍保留其 RSS。

## 预防规则

把进程存活、退出待回收、已回收三段分开测试。用真实进程状态同步，不能把 stdout 关闭等同于内核已完成退出。不要单凭 RSS 为零判断终止。
