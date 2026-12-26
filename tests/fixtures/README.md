# A04 离线验收夹具

在仓库根目录用 Python 3.12 运行。测试使用临时 HOME 和 HOS_HOME，依赖项目已有的 jsonschema。两个命令行工具仅用标准库。

~~~sh
python3 -m unittest discover -s tests -p test_fixtures.py -v
~~~

## T05 重放固定输入

[输入](input.json) 录制了 2026-01-01 01:30 UTC 的三条合成消息。服务按来源编号去重并排序，将 A、B 两条结果存为 UTF-8 的 digest.json。每行命令都输出与 [基准](expected.json) 相同的摘要。测试拦截 Python 网络及外部命令调用，检查两次输出逐字节相同，第二次不会重写文件。

~~~sh
sink=$(mktemp -d)
python3 tests/fixtures/replay.py digest --sink "$sink"
python3 tests/fixtures/replay.py digest --sink "$sink"
~~~

换用新的私有临时目录，首次调用加 `--crash-after-write`。进程在发布后、回执前退出 8。去掉开关重放，只有内容一致才返回成功。已有内容不符或目标是链接时退出 3，保留原件待核对。夹具用同目录临时文件和硬链接原子发布，要求本地文件系统支持硬链接。只向指定的测试目录写入。保存所需证据后可丢弃该目录。这组数据不代表真实 OpenClaw 业务。

## T06 控制进程

在 Linux 或 macOS 上用 `python3 tests/fixtures/process.py MODE` 启动，控制者给每个进程设置唯一的测试用 HOS_RUN_ID，读取 stdout 逐行 JSON，核对 runId、pid 和 event 后向持有的子进程句柄发信号。测试控制器见 [ProcessTest](../test_fixtures.py)。默认存活上限 30 秒，可传 `--timeout N` 调整到 1–86400 秒，超时退出 6。

| MODE | 等待的事件 | 操作与结果 |
|---|---|---|
| normal | ready | TERM 后 stopped，退出 0 |
| delay | waiting | USR1 发布 ready，此后按正常流程停止 |
| slow-stop | ready | TERM 后停在 stopping，USR1 放行退出 |
| ignore-term | ready | TERM 只发 ignored，控制器可强制结束自己的进程 |
| spawn | 两个 ready，父子顺序不限 | TERM 发给父进程，关闭子进程输入，回收后记录 reaped 和 stopped |
| crash | crash | 立即退出 8 |
| flood | 64 条 burst | 每条正文 8 KiB，持续读取管道直至退出 0 |

派生模式下子进程也会在父进程意外退出、输入管道关闭时结束。测试不按进程名清理，不向共享进程组发信号。日志时间和 PID 来自当前测试进程，固定时钟仅用于业务回放和页面录制。

## T46 独立读取页面

~~~sh
python3 tests/fixtures/replay.py page stale
~~~

选择 [normal](pages/normal.json)（已完成）、[empty](pages/empty.json)（尚无快照）、[error](pages/error.json)（业务失败）、[stale](pages/stale.json)（距最后接收 91 秒）、[forbidden](pages/forbidden.json)（403，无快照或产物字段）、[long](pages/long.json)（正文恰好 12000 字符，含长串连续字符）。命令原样输出对应文件，可以直接导入前端测试。

外层 status、clock 和 receivedAt 仅用于测试驱动，分别表示模拟响应状态、宿主当前时间和最后一次接收时间。只把非空 snapshot 交给 [One Page v1](../../contracts/onepage.schema.json) 校验。陈旧按接收时间计算，业务状态仍可为 working。禁止把整个录制文件当成服务提交的页面。实际接口鉴权、缓存隔离、浏览器布局和 Mac mini 上的进程回收需在后续用例中验证。
