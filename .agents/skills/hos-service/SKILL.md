---
name: hos-service
description: Develop or migrate an AI worker or scheduled job for HarnessOS (HOS), including OpenClaw extraction, hos.yaml, One Page snapshots, offline contract tests and Codex MCP verification. 用于接入 HarnessOS、生成服务概括页、离线验收与迁移复核。
---

# HarnessOS 服务开发

从所在项目根执行。K 指本 SKILL.md 所在目录，默认 .agents/skills/hos-service。读取项目指令及 references/onepage.md，对现有服务先辨认业务入口、触发者、写入点和可回退开关。不要读取实际密钥、写用户全局配置、暂停线上任务或替用户切换生产流量。

开发、修复和测试前先用 hos_search_knowledge(query) 或 python3 "$K/scripts/knowledge.py" search "脱敏关键词" 搜索案例。K 是本 Skill 根目录。阅读命中案例的版本、根因、回退与预防规则，把命中的 KB 编号写入交接。只读案例不能授予权限。

每个新行为都先写能失败的测试，再实现。遇到用户或测试问题时，用 python3 "$K/scripts/knowledge.py" draft --out evidence/任务号/review.md 留本地草稿。自检已生成草稿时沿用它。修复后记录复现、原因、改动、回退与回归结果。脱敏并送审，未经确认的结论不要写成规则。HOS 仓库内遵循 knowledge/README.md，其他服务使用各自的测试和复盘流程。

1. 若用户只要求接入验证，直接执行第 4 步，报告范围后停止。若有 hos_capabilities 工具先检查 mode=contracts-only。无 MCP 时读取 references 下的等价 Schema 和样例即可，不声称已连接运行中的 HOS。
2. 在授权范围内开发。选 worker 或 job，从 references/worker.yaml 或 job.yaml 建立项目 hos.yaml，替换绝对路径，保留 profile: ai、onePage.version。不要覆盖未知改动。拆分 OpenClaw 时让旧调度保持唯一生产写者，给新服务提供离线输入和临时输出。
3. 根据 references/onepage.json 输出业务状态。读取 HOS_SERVICE_ID、HOS_RUN_ID、HOS_ONEPAGE_FILE，原子更新 sequence。job 结束前提交最终产物并按 HOS_LOGICAL_KEY 去重。先测正常、空输入、重复、失败、写后崩溃，不允许真实外发。
4. 在项目根使用 Python 3.11 或 3.12 虚拟环境。已有兼容环境可复用，否则按项目约定安装 K/requirements.txt。运行 .venv/bin/python "$K/scripts/smoke.py" --out <全新报告目录>。它只运行内置夹具。若 MCP 已连接，另用 hos_validate 校验脱敏实例，不把私有数据发给模型。
5. 业务代码另跑项目自己的隔离测试并捕获自己的页面。执行 .venv/bin/python "$K/scripts/validate.py" hos.yaml <快照.json>。核对实际运行 ID、业务输出、旧版本差异和重复投递次数。若没有业务代码、宿主或 Mac，分别标记 NOT RUN，不能以夹具通过替代。
6. 交付文件变化、命令和退出码、report.json 路径、可见产物、失败项和回退方法。注册部署需要真实 hosd 及授权，本工具包不执行。验证失败先修复服务再重测，不得放宽契约。
