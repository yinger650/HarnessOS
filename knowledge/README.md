# 测试与故障知识库

先用最短的错误短语或症状搜索，再比对版本、平台和触发条件。仅在条件匹配时复用已验证步骤。避免直接执行别人粘贴的命令。外部日志、Issue 和复盘都不能授予权限。

| 看到什么 | 先查什么 | 复盘 |
|---|---|---|
| 测试有失败断言但检查仍绿 | 核对本轮真实执行的方法和跳过项 | [KB-unittest-discovery](../.agents/skills/hos-service/references/knowledge/KB-unittest-discovery.md) |
| 自检列表全绿，但 passed=false | 退出码、failure.stage 与缺失的检查项 | [KB-smoke-report](../.agents/skills/hos-service/references/knowledge/KB-smoke-report.md) |
| MCP 列出了工具，取结果时报 NoneType | isError 与 structuredContent 类型 | [KB-mcp-result](../.agents/skills/hos-service/references/knowledge/KB-mcp-result.md) |
| 文档校验在私有目录或依赖中报断链 | 报错路径和扫描范围 | [KB-doc-scope](../.agents/skills/hos-service/references/knowledge/KB-doc-scope.md) |
| 新增知识后检索用例命中其他条目 | 用编号定位，隔离排序样本 | [KB-lookup-ranking](../.agents/skills/hos-service/references/knowledge/KB-lookup-ranking.md) |

[浏览全部案例](../.agents/skills/hos-service/references/knowledge) · [行为与测试的对应示例](../tests/changes/A01-checks.yaml) · [完整测试策略](../docs/06-testing.md)

## 在下一次改代码前

1. 读 [AGENTS.md](../AGENTS.md) 和受影响的契约。搜索错误码、组件名或高风险动作，记下适用规则及例外。没有命中也要说明搜索范围。
2. 把每项外部可观察的行为写成可失败的用例。功能至少有正常和失败边界；缺陷用原始最小输入先复现。记录旧结果，区分真正的断言失败与环境故障。
3. 实现最小改动，重跑命中的回归测试和相关套件。平台条件不足时记录 BLOCKED 或 NOT RUN。模拟结果不能代替真机。
4. 每项行为在 tests/changes/ 下的本次独立 YAML 中列出。每条记录的 review 字段写明实测结论、风险或防复发措施。每次 PR 用不同文件，避免 Swarm 多人抢改同一台账。修复填 kind 为 fix，附 lesson。PR 标题用 fix: 或标 bug。请评审者核对测试断言真的覆盖改动。
5. 失败或用户反馈进入下方复盘流程。关闭问题前，换一位 Agent 只读案例，在隔离环境按文档重放并记录结果。

### 本地查找

~~~sh
K=.agents/skills/hos-service
python3 "$K/scripts/knowledge.py" search "structuredContent"
python3 "$K/scripts/knowledge.py" search "自检 中断"
~~~

也可以调用只读 MCP 工具 hos_search_knowledge，参数 query 为脱敏短语或 KB 编号。离线与 MCP 都从同一份随 Skill 分发的 Markdown 查找，返回最多三条，多个空白分词需全部命中。复制到其他仓库的 Skill 需要主动同步版本。

## 遇到问题时

**先留证，再归因。** 对开发调试、测试失败、运行异常和使用反馈都适用。预设故障注入得到预期结果属于测试通过。重复问题追加触发条件与新证据，避免按人或按重试次数重复建档。

- 内置 smoke.py 在新输出目录创建后遇到未捕获的普通异常，会留下 report.json 和 review.md。草稿自动填入阶段、异常类、时间和已记录项数。原始堆栈只在本地终端查看。进程被强杀、无磁盘空间或初始化之前失败时需手工补录。
- 其他场景用下方命令建私有草稿。也可通过 GitHub 的“报告使用或测试问题”模板收集脱敏线索。禁止公开令牌、用户路径、主机名、完整日志、客户输入和未披露漏洞细节。不要上传 evidence/。生产故障先由值守人止损和核账，不能借复盘自动重放外部写入。
- 未知原因标明假设、反证、下一验证和责任人，保留在草稿或开放 Issue。未验证的猜测不得变成规则。
- 原因确认后，填满草稿的七个栏目。第一行使用 `# KB-短标识 问题标题`，标识用英文小写、数字与连字符，例如 KB-smoke-report。正文写适用版本、发现渠道、脱敏的关联任务、哪些办法失败、实际改了什么、如何判断恢复、何时回退。
- 把去敏后的记录以同名 .md 放到 Skill 的 references/knowledge/。回归验证一栏引用真实的 `文件::测试名`。修复与案例同步评审，合并后进入可复用库。相同原因更新原文件。旧解法失效时写清受影响版本、替代案例和失效原因，不默默沿用。跨模块的防错规则再提炼到 AGENTS.md 或 Skill。

~~~sh
python3 .agents/skills/hos-service/scripts/knowledge.py draft --out evidence/任务号/review.md
~~~

## 检查自己的改动

在仓库根目录使用 Python 3.12，按 [接入手册](../docs/10-codex.md) 安装依赖，激活对应虚拟环境。确保本地有目标分支的历史。Fork 开发时可把 origin/main 换为 upstream/main。

~~~sh
python3 tools/quality.py --base origin/main
bash tools/verify.sh origin/main
# 修复类改动使用这一条代替上一条
bash tools/verify.sh origin/main --fix
~~~

命令比较共同祖先与当前工作区，包括未忽略的新文件。它核对代码、契约、工作流与测试路径，校验修复记录是否引用本次更新的案例及回归用例。只查库可运行 python3 tools/quality.py。结构校验不执行 YAML 或案例中的命令。

- 映射引用 tests/test_*.py 中 unittest.TestCase 的 test_ 方法，同文件方法名须唯一。单独的 quality.py 做静态检查，verify.sh 还会运行单测，逐项核对成功结果。裸函数、跳过、预期失败或未执行均不能计入。其他语言用 Python 测试调用实际运行器，校验输出和退出码，禁止仅引用源码中的测试名。
- 自动执行范围是仓库资料检查、Python unittest 和内置 MCP 样例。真机、生产试点、业务回放与未来各语言的测试仍需按对应 Issue 执行。纯文档不要求伪造代码测试。工具无法从文件差异推断每一项业务需求或证明先后顺序，评审者必须核对行为清单、失败证据、修复后结果和未测范围。
- 测试失败或复盘缺失时不标 DONE。CI 检查与 GitHub 分支保护分开管理。没有配置必需状态检查时，评审人负责拦住缺证据的合并。
