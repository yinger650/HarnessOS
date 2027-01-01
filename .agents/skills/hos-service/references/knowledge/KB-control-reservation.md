# KB-control-reservation 定时任务已占用业务键却没有启动或核账提示

## 适用范围

B04 / T21，a904081。Linux 独立复核在任务触发事务已提交、执行器尚未开始时重现。单次手工运行也使用相同的业务去重表。

## 现象与影响

时钟触发的任务已经占用业务键。守护进程重启后它仍显示 idle。期间手工启用、停止、运行其他键或更新清单可能覆盖这次调度。

## 复现步骤

把测试数据库准备到定时器刚写入 Reserve 的状态。保存 Action 为 run 和逻辑键，Pending 留空。分别尝试用户动作和清单更新，再用独立样本执行 Recover，核对触发记录与进程启动次数。

## 排查与根因

原逻辑用 HTTP 操作 ID 作为任务未完成的唯一判断。调度器没有 HTTP 请求，已持久化的任务键未能阻止同服务的操作，也没有被纳入中断核账分支。

## 修复与回退

把已保留业务键的 run 也视作进行中。等待启动时拒绝覆盖，重启遇到未决触发保留业务键并提示核对回执。回退时先暂停该计划，保留触发台账，核清外部回执前禁止手工重投。

## 回归验证

tests/test_control.py::test_scheduler_reservation 对应 TestReviewSchedulerInterruption 与 TestReservedJobCannotBeReplaced。Linux 首轮保留 idle 且四种用户动作均可覆盖。修复后中断显示 RECONCILE_RECEIPT，未启动第二次，等待期间冲突请求返回 409。

## 预防规则

所有基于 pending 状态的判断同时测试人工操作和无请求 ID 的定时任务，覆盖提交与执行之间的中断窗口。
