# 02　开发手册

## 本地工程约定

采用 Go 守护进程 hosd 与命令行 hos，共享领域类型。SQLite 本地持久化，React + TypeScript 构建静态资源由 Go embed 提供。建议纯 Go SQLite 驱动，若 macOS 采样需 cgo，记录编译与签名影响。A01 在 go.mod、工具版本文件和 lockfile 固定实测版本。Apple Silicon 优先，先以 uname -m 核实架构。无 Docker 前置条件。

目标工程目录和依赖方向：

    cmd/hos → internal/client → 本地 API
    cmd/hosd → internal/api → internal/control → ports
                            ↘ internal/store  SQLite
                              internal/runtime/darwin
                              internal/metrics
    web/ → 生成类型和本地 API
    services/<id>/ → 仅依赖公开服务契约
    tests/fixtures/ → 健康、慢停、崩溃、子进程、定时任务

仅 control 能改期望状态。API、CLI 和 UI 均不直接向 PID 发信号。每服务串行命令队列，跨服务限制并发。运行、时钟、探针、存储和外部输出均经可替换接口。外部适配器分 Detect、Inspect、Health、Metrics、可选 Control，先检查 capabilities。禁止通过导入 YAML 执行 shell 片段。

## A01 已提供的离线入口

使用 go.mod 中的 Go 1.26.12、.node-version 中的 Node 24.22.3 与 Python 3.12。避免使用同名的棋类游戏程序，先检查 go version。开发使用虚拟环境，依赖来自固定版本和锁文件。

~~~sh
python3 -m venv .venv
. .venv/bin/activate
make bootstrap
make generate
make check BASE=origin/main
make smoke
dist/hos validate examples/worker.yaml
~~~

`make integration` 验证 OpenAPI、清单、两个命令和生成代码，`make web-test` 只做 TypeScript 编译与协议往返。生成到 contracts/types.gen.go、contracts/types.gen.ts 和 tests/examples.gen.ts，禁止手改。协议源文件有改动时执行 make generate 并提交差异。CI 核对干净检出、静态检查、实际用例、macOS 原生构建与 CLI 冒烟。make mac-test 仅适用于 Darwin 构建机，不能代替 T03。make package 产生当前架构的本地开发包，不签名或上传。

`hos validate FILE` 输出脱敏 JSON，成功退出 0，无效输入退出 2。只验证单文件大小、语法、清单 Schema 和自依赖。不会启动服务、打开网络、解析秘密或修改状态。路径只做词法检查，可信可执行文件、权限、实际依赖、适配器与端口由注册阶段复核。hosd 目前只支持 --version。B05 合并后接手 cmd/hos 和 cmd/hosd 中的运行入口，不得绕过控制面直接操作进程。A01 继续维护契约、生成器和构建目标。

## 后续里程碑的完整目标

1. 安装 Git、固定版本 Go 和 Node LTS、Xcode Command Line Tools，确认 go env GOARCH 与目标架构。A01 创建目标 make bootstrap（锁文件安装）、generate（从契约生成）、check（格式、静态检查及单测）、integration、web-test、build、smoke、mac-test、package。CI 每次从空缓存可重建。
2. make build 先跑前端类型检查与生产构建再嵌入，生成 dist/hos 和 dist/hosd。开发热更新走同源代理，禁止通配 CORS。开发数据不得与登录实例共用。
3. 实现后用下列流程冒烟，make smoke 负责模板路径替换、随机端口、等待就绪和按实例回收。本例仅展示命令顺序。

~~~sh
export HOS_HOME="$(mktemp -d)"
make bootstrap && make generate && make check && make build
make smoke
# 手动联调时由一个终端运行 dist/hosd --foreground
# 另一个终端使用同一个 HOS_HOME，以下文件由 smoke 的 prepare 模式生成
make smoke PREPARE_ONLY=1
dist/hos validate "$HOS_HOME/fixture.yaml"
dist/hos apply -f "$HOS_HOME/fixture.yaml"
dist/hos start fixture-worker
dist/hos inspect fixture-worker --json
dist/hos logs fixture-worker --tail 50
dist/hos stop fixture-worker
~~~

## 持久化和恢复顺序

默认 HOS_HOME 为 ~/Library/Application Support/HarnessOS，目录 0700，配置、数据库、控制套接字和凭据文件 0600。服务按合法 ID 分配 services/<id>/{data,cache,tmp,logs,releases}，源码在外部 Git 仓库。日志和临时文件不参与恢复。拒绝越界路径与符号链接逃逸。目录约定不构成对同 UID 代码的安全隔离。

| 表 | 约束与用途 |
|---|---|
| services | id 主键，manifest_json、digest、revision、desired、active_revision、last_error |
| runs | run_id 主键，service_id、revision、boot_id、pid、start_time、pgid、状态、退出码、心跳、起止时间。每服务最多一个未结束实例 |
| operations | actor + idempotency_key 唯一，request_hash、状态、结果、过期时间 |
| triggers | service_id + logical_key 唯一，输入摘要、检查点、投递回执、持有者 |
| events | 单调 seq、UTC 时间、服务、run_id、操作者、动作、结果、错误码 |
| samples / overrides | 服务和时间索引，归属范围、数值、过期时间、原阈值、临时阈值 |

SQLite 开 foreign_keys、WAL 和有界 busy_timeout。事务内写期望、操作和事件，提交后执行 OS 副作用，再持久化观察结果。禁止跨网络调用持事务。版本迁移前用在线备份 API 创建快照并校验可恢复性。独占锁限制一个 hosd 写入。恢复时先处理未完成操作，再按依赖拓扑收敛。创建子进程和 PID 落盘之间存在崩溃窗口，使用受控启动器握手、落盘后放行 exec，父进程先死则子进程退出。无法证明归属时隔离，禁止盲目重跑。

## macOS 运行器

用户 LaunchAgent 只守护 hosd。hosd 创建前台子进程组，argv 数组启动，最小环境和绝对路径。拒绝二次 daemonize。比较 boot_id、PID、启动时间、UID、PGID 和运行记录后才能接管或停止。通过组和父子快照去重统计，记录无法归属的后代。先终止接单并 TERM，等待 stopGraceSeconds，再次验证组身份后才可 KILL。已逃逸、PID 复用、身份冲突或重启后非子进程退出码不可知时写明确事件。非子进程不可 wait，轮询身份直至退出。

运行失败按 1、2、4、8、16 秒加有限抖动退避，10 分钟最多重拉 5 次并持久化，超出进入 failed 等人工重置。手动停止先落 desired=stopped，禁止自动复活。健康超时只标 degraded，不默认重启。依赖环拒绝，未就绪阻止启动，运行期依赖失败发事件，禁止级联重启。

## 采样与安全

每 2 秒采 CPU 时间差 / 单调墙钟时间差 × 100%，单核为 100%，进程组可超过 100%。主机按逻辑核数归一。RSS 求和标明共享页重复风险，每 60 秒统计受管目录逻辑字节且不跟随链接，主机磁盘另取系统值。短命 job 记录退出与持续时间。超过三周期显示 stale。原始数据 24 小时，分钟聚合 7 天，事件 30 天，日志每服务 5 × 10 MiB，限流并统计丢弃量。休眠唤醒重置 CPU 基线，过期覆盖恢复后发事件。

CLI 用 Unix socket 校验对端 UID。Web 默认只监听 127.0.0.1，hos ui 经本地 socket 取一次性短码，以 URL fragment 交给页面立即清除、换取 HttpOnly SameSite=Strict 会话。短码 60 秒一次有效，写请求校验 Host、Origin 和 CSRF，拒绝跨域、DNS 重绑定和未授权 SSE。禁止未登录读取日志。使用 Keychain 或权限受控引用，缺凭证显式阻塞。子进程不继承控制密钥，日志脱敏在落盘之前。首版只托管可信程序，第三方不可信代码等待容器或不同用户隔离。
