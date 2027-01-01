# KB-control-ownership 停止或重启中失去进程归属时仍启动新实例

## 适用范围

B04 / T20，基线 a904081。独立复核在 Linux、临时 SQLite 和可控运行器中复现。仅适用于本机进程组归属检查，未对生产进程发送信号。

## 现象与影响

Stop 返回后，Wait 报告无法验证进程归属。重启仍启动第二个实例，停止被报告为成功。另一条路径中 Stop 报错，Wait 一直阻塞，关闭守护进程无法完成。

## 复现步骤

创建一个运行器替身，Stop 释放等待中的 Wait，随后 Wait 返回身份不确定。分别请求 stop 和 restart，核对启动总数、实例状态和活动记录。另令 Stop 直接返回错误并保持 Wait 未完成，验证 Shutdown 能否退出，测试结束时释放替身。

## 排查与根因

原观察分支先处理期望停止和重启，再判断 Wait 错误。关闭时忽略 Stop 错误却无条件等待所有观察者。运行器已确认进程结束但无法取得退出码，与仍无法证明进程组归属，需要不同处理。

## 修复与回退

身份冲突优先隔离，保留未结束的运行记录。Stop 失败后注销本次等待，迟到的结果不得改库。仅在已经核实进程消失的情况下使用 ErrExitUnknown 并审计无退出码。若后续发现状态不符，冻结该服务的启动，保留运行记录和事件，经人工核对归属后再恢复。

## 回归验证

tests/test_control.py::test_exit_and_failed_shutdown 检查 TestReviewUnknownExit、TestAdoptedExitWithoutStatus、TestVerifiedGoneCanStartManually 和 TestFailedStopDuringShutdown。Linux 首轮重启启动两次，停止误报 stopped，关闭超时。修复后保留 unknown 和活动记录，已确认的退出可手工接续，避免误报 BUSY_OR_UNKNOWN，模拟关闭不再等待失败实例。

## 预防规则

进程替身分别注入停止失败、退出码缺失和身份丢失。即使用户已请求重启，也只能在确认旧实例消失后启动新实例。无法取消的 Wait 仍可能等到该进程退出，不能让它再接触已关闭数据库。
