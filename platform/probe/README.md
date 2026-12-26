# A02 · Mac mini 只读基线（T03）

**现场状态 BLOCKED。** 当前开发机为 Linux。需要平台负责人提供已授权的 Mac mini 独立测试账户、前台桌面会话和一个待核对的随机测试 TCP 端口。模拟结果只验证探针行为。验收依据见 [T03](../../tests/cases.csv)、[登录策略](../../docs/07-operations.md) 和 [测试手册](../../docs/06-testing.md)。

## 在测试账户的终端采集

从可信仓库根目录运行，使用 Python 3.10+ 标准库。先将 `HOS_TEST_PORT` 设为获准核对的单个端口号。以下命令只在新建的本地证据目录内创建临时目录和报告。不要使用 sudo、生产账户、真实服务目录或共享 CI 的 GUI 会话。

~~~sh
(
  set -eu
  umask 077
  : "${HOS_TEST_PORT:?请先指定获准核对的测试 TCP 端口}"
  base="$PWD/evidence/A02/$(git rev-parse --short HEAD)/T03"
  mkdir -p "$base"
  out=$(mktemp -d "$base/run.XXXXXXXX")
  export HOS_HOME="$out/home"
  mkdir "$HOS_HOME"
  printf '%s\n' "$out/report.json"
  python3 -I -B platform/probe/mac_probe.py --port "$HOS_TEST_PORT" > "$out/report.json"
)
~~~

脚本只向 stdout 输出一份 JSON。退出码 0 表示 `RECORDED`，仍需填写下方人工核验表。退出码 1 表示 `BLOCKED`，查看 `reason` 或逐项的 `reasons`，缺测值为 `null`。参数语法错误退出 2。Linux 实际输出如下。

~~~json
{"case": "T03", "status": "BLOCKED", "reason": "macos_required"}
~~~

| 字段 | 数据来源及判读 |
|---|---|
| architecture / macos_version | `uname -m` 与 `sw_vers -productVersion`。转译环境下另核对物理芯片。 |
| gui_domain / active_console | 只看 `launchctl print gui/<当前 UID>` 是否成功、`/dev/console` 是否归当前用户。不会判断锁屏、后台项是否获准或注销后是否可用。 |
| private_home | 临时 HOS_HOME 须为不含 `..` 的绝对路径，末级为当前用户拥有的 0700 目录且非符号链接，检查读、写和遍历权限，不创建探测文件。 |
| idle_sleep_minutes | 从 `pmset -g` 提取当前电源配置的 `sleep` 分钟数。0 表示关闭空闲系统睡眠。唤醒实测留给 T32。 |
| tcp_listener | `lsof` 仅筛选指定端口的 TCP LISTEN。看到监听则阻塞，请另选测试端口。无诊断且退出 1 只记 `not_observed`，仍可能受可见性或并发影响。警告、超时和其他错误记未知。 |

子命令路径固定，逐项 3 秒超时。不连接、不绑定、不发信号、不改电源或调度配置。报告不含 UID、用户名、主机名、路径、端口号、PID、服务列表或原始命令输出。不要上传 evidence/。回退时保留证据，确认目录无关数据后用 `rmdir` 移除本次空的 home 即可。

## 真机人工核验表

在同一证据目录内独立记录。由平台负责人和非作者复核，明确受限项和未测项后再评定 T03。只核对已知依赖及已获授权的范围，无需探针申请权限、读取密钥或启动业务。

| 项目 | 现场结果 / 限制 |
|---|---|
| UTC、提交哈希、测试机代号、执行者与复核者代号 | |
| 物理芯片、RAM、文件系统、剩余空间、时区、电源设置 | |
| 构建与签名状态、测试端口代号与监听结果 | |
| desktop · 是否依赖前台桌面、窗口或交互登录 | |
| tcc · 需要的隐私权限及是否具备 | |
| login_keychain · 是否依赖登录钥匙串、锁定时的限制 | |

离线复现使用 `python3 -m unittest discover -s tests -p 'test_mac_probe.py' -v`。Darwin 路径全部使用模拟输入。
