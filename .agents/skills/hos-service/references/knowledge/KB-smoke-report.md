# KB-smoke-report 自检中断，已执行项全绿但整体验收失败

## 适用范围

HOS 开发工具的 smoke.py，Linux、Python 3.12。旧版 43309f8。关键词包括 report.json、复盘草稿、FileNotFoundError、握手超时。此条处理诊断信息缺失，不能据此推断 MCP 一定故障。

## 现象与影响

内置任务能产生产物，但测试可能在两次检查之间抛异常。先前的报告出现过 10 项或 13 项全通过、顶层 passed=false，没有失败阶段。只看已执行项会误判为通过。

## 复现步骤

在临时目录复制 Skill，复制时排除 references/job.yaml。将 smoke.py 的 --out 指向一个不存在的目录。首次读取模板即抛 FileNotFoundError，旧报告 checks 为空，读取 failure 字段会触发 KeyError。不要在工作仓库删除模板。

## 排查与根因

先看进程退出码与顶层 passed，再看失败阶段。旧脚本只在 verify() 时追加结果，finally 无条件写报告。读取模板、启动子进程或等待 MCP 抛出的异常都可能早于下一次 verify()，因而报告缺失上下文。检查记录全绿不能证明整条链路完成。

## 修复与回退

smoke.py 在每个阶段前标注位置，异常时只写阶段、异常类型和时间，生成本地 review.md 后保留非零退出。若缺模板，从同一版本恢复整套 Skill，再选全新输出目录复测。发现 MCP 返回值问题再查 KB-mcp-result。需要退回旧工具时保留失败目录并人工记录阶段，不复用旧报告。

## 回归验证

tests/test_report.py::test_unexpected_error_creates_private_draft 覆盖缺清单、失败退出和敏感路径排除。旧实现出现 KeyError，更新后能读到清单校验和 FileNotFoundError。执行 python3 -m unittest discover -s tests -p test_report.py。已有目录仍拒绝覆盖。

## 预防规则

消费方必须同时判断退出码、整体验收状态和预期检查项。发生错误时缺失步骤记为未执行。保留原始证据在私有目录，不把带主机路径或凭据的异常消息复制进知识库。
