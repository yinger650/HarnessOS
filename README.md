# HarnessOS

面向常驻 AI 应用和公共服务的本地工作台。首版优先支持 Mac mini。打开服务目录，查看每个应用正在做什么、产出了什么，以及哪些任务需要处理。

![HarnessOS 服务目录原型](prototype/HOS.png)

## 测试与复盘

先查 [故障知识库](knowledge/README.md)，再写可复现的测试。每个功能关联命名用例，每项修复保留原因、改动、回归结果与预防规则。使用 Agent 时可以直接询问 “请用 hos_search_knowledge 搜索 structuredContent，核对适用版本再排查”。

## Fork 与扩展

欢迎在 GitHub 上 Fork 本仓库，在自己的分支中扩展服务模板、One Page 示例和适配器。可从 [页面协议](docs/09-onepage.md) 和 [示例快照](examples/onepage.json) 入手。修改后运行 `python3 tools/check.py`，希望贡献回主仓库时请提交 Pull Request，附上脱敏样例和测试结果。

社区插件市场属于后续规划，具体分发方式待定。项目采用 [MIT 许可证](LICENSE)，再分发请保留版权和许可声明。原型中的 Lucide 图标另见 [图标许可](prototype/LUCIDE-LICENSE.txt)。

## Mac mini 首发手册

**Codex 开发入口**　[Skill、MCP 与离线验收](docs/10-codex.md) 已随包提供。开发中心可以导入 report.json。
**HOS / 0.1 · M0 开发中**　首个交付物是一个能从 Mac mini 登录环境启动、独立于 OpenClaw 网关完成一项工作、且能安全退回旧流程的服务。成功的标志是同一份输入得出可核对的结果，生产副作用只发生一次，用户在看板里能解释它的状态和开销。

## 从这里开始

1. 先阅读 [仓库协作约定](AGENTS.md)。给 Swarm 协调者发送 [首轮提示词](swarm/START.md)。本包未绑定任何 Swarm 产品。
2. 首批只并行 **A01 契约、A02 Mac 探针、A03 服务盘点、A04 验收夹具**。有源码才能盘点，有真机才能验证登录域。缺失时记录阻塞和替代夹具，其他线继续。
3. 拿到第一张服务卡后决定选常驻进程还是定时任务。先用临时目录跑无副作用样本，比较结果，再安排单写者切换演练。
4. 发布负责人查看 [测试手册](docs/06-testing.md) 和 [验收报告模板](templates/release.md)。未执行的测试一律记 NOT RUN。

| 想做的事 | 入口 | 产出 |
|---|---|---|
| 对齐产品和页面 | [范围与体验](docs/01-product.md) · [交互原型](prototype/HOS.html) | 验收路径 |
| 开发 HOS | [工程手册](docs/02-engineering.md) · [接口](docs/03-contract.md) | 守护进程、CLI、Web |
| 拆 OpenClaw | [迁移手册](docs/04-openclaw.md) · [服务卡](templates/service.md) | 可独立运行单元 |
| 开发原生服务 | [Service Kit](docs/08-service-kit.md) · [Agent 指令](templates/service-agent.md) | 服务清单、测试、升级记录 |
| 管理 Swarm | [协作手册](docs/05-swarm.md) · [任务表](swarm/tasks.csv) | 任务、评审、合并依据 |
| 质量与值守 | [测试](docs/06-testing.md) · [用例表](tests/cases.csv) · [运维](docs/07-operations.md) | 真机证据、回退演练 |

## 使用边界

当前已有 [离线验证 CLI、构建与契约测试](docs/02-engineering.md)。原型的数据、版本、命令和部署状态均为演示。hos 支持 validate 和 --version，hosd 仅提供版本入口，注册和运行仍待开发。没有读取真实 OpenClaw 配置，也没有在 Mac mini 上安装或执行任何服务。示例名称、端口和资源预算不能替代现场盘点。本文以用户登录后常驻为基线；冷启动无人登录另设决策门。

校验资料包可在装有 Python 3.10+、PyYAML 6 和 jsonschema 4.18+ 的环境从根目录运行 `python3 tools/check.py`。检查通过仅代表资料内部一致。开发内容以契约为准，变更通过 A01 负责人评审。

## Catalog 更新 · 先读这里

[One Page 主界面与协议](docs/09-onepage.md) 是首版必读。AI 服务交付清单时同时交付业务概括页。[快照示例](examples/onepage.json) · [页面契约](contracts/onepage.schema.json)。打开 prototype/HOS.html，试用简报审阅、Redis 键名样本和 Docker 日志。原型是模拟展示，尚未连接运行时。
