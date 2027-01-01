# KB-runtime-empty-group 空进程组掩盖组长 PID 身份冲突

## 适用范围

B02 T10、T11 停止流程，基线 54e0d60 上的预提交实现。Linux、Go 1.26.12，隔离进程树反例。

## 现象与影响

一条伪旧记录的 PID 指向另一个组的成员。停止返回成功，实际该 PID 仍存活。未收到信号，但错误的停止结果可能导致控制层误判实例已回收。

## 复现步骤

在单独会话中启动三层测试夹具。复制组长记录，使副本的 PID、PGID 都为中间进程的 PID。尝试用副本调用停止。原记录保留用于安全清理，独立对照组不受影响。

## 排查与根因

副本的 PGID 没有成员。原流程只查组表，直接把空结果解释成已停止。核对该 PID 的实际 PGID 可见它仍是别组成员。此反例模拟旧记录和当前进程不一致，没有要求系统真正复用 PID。

## 修复与回退

组为空时也要用原身份核对 PID。只有系统确认进程不存在或已退出才返回成功，其余均返回 ErrIdentity。若不能核实，保留 unknown 并冻结自动重拉，回退运行器变更，不按旧 PID 补发信号。

## 回归验证

Linux 运行 python3 -m unittest discover -s tests -p test_runtime.py -v。tests/test_runtime.py::test_group_and_independent_peer 修复前提示 non-leader PID reported as safely stopped，修复后拒绝伪记录并正确清理目标组。tests/test_runtime.py::test_recovery_and_stale_identity 核对启动时刻、UID、引导标识、接管退出与强杀前复查。

## 预防规则

检查消失和身份冲突两类结果，保留真实独立进程作为负对照。停止、接管和升级信号时都要核对内核记录，发现冲突时不发送信号。
