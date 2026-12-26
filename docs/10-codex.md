# 10　Codex 接入与离线验收

建议在 Mac mini 上运行本地 Codex。将完整包解压到可信固定目录，打开含 README.md 与 .agents 的 HarnessOS 根目录。Finder 默认隐藏点目录，可用 Command + Shift + . 显示。若已有独立服务仓库，只把本包 .agents/skills/hos-service 整个目录放进该仓库的 .agents/skills/ 下，保留原有指令。不要只复制 SKILL.md。多仓库可共享一份固定 MCP 服务，确保各自 Schema 版本一致。

## 最短路径

在 Codex 新会话输入以下内容。Skill 随项目自动发现，也可以在技能列表选择 hos-service。只想跑离线演示时不用配置全局 MCP，测试程序会启动自己的临时客户端与服务。

~~~text
$hos-service 请先验证这个项目与 HarnessOS 的对接。检查可用 Python，使用项目虚拟环境安装配套依赖，跑内置离线验收，返回 report.json 和 onepage.json 的位置。不要修改我的全局配置，不要启动真实 OpenClaw 任务。
~~~

手动操作时在项目根执行。建议 Python 3.12，3.11 可用同一命令替换版本号。安装依赖需要访问包源，安装完成后的测试无需联网。已有虚拟环境请先检查兼容性。

~~~sh
K=.agents/skills/hos-service
python3.12 -m venv .venv
.venv/bin/python -m pip install -r "$K/requirements.txt"
.venv/bin/python "$K/scripts/smoke.py" --out "evidence/dev-$(date +%Y%m%d-%H%M%S)"
~~~

打开 prototype/HOS.html → 开发中心 → 导入报告，选择刚生成的 report.json。默认页面显示随包的 Linux 示例。导入仅在浏览器本地读取、未验证报告签名，不能当成受信任发布凭据。退出码非零时查 stderr 和已有检查项，未执行项不可计为通过。

## 在 Codex 中持续连接 MCP

这是可选的用户级配置。先确认目录可信、不会被不受信任的分支修改，检查 codex mcp list 是否存在同名项。不要覆盖已有配置。终端在安装好依赖的项目根运行。

~~~sh
codex mcp list
codex mcp add hos-dev -- "$PWD/.venv/bin/python" "$PWD/.agents/skills/hos-service/scripts/bridge.py"
codex mcp get hos-dev
~~~

在 Codex 新开会话，CLI 可用 /mcp 核对工具，然后发送：

~~~text
$hos-service 请调用 hos_capabilities 报告模式，用 hos_get_spec 读 onepage，hos_get_template 取 job 与 onepage，最后用 hos_validate 校验。再把示例 serviceId 改成不匹配的值，确认被拒绝。只使用脱敏样例。
~~~

| 工具 | 输入 | 期望结果 |
|---|---|---|
| hos_search_knowledge | query 为脱敏错误短语或 KB 编号 | 最多三条随包复盘及防错规则 |
| hos_capabilities | 无 | mode=contracts-only，runtime 和 deploy 均为 false |
| hos_get_spec | kind 为 service 或 onepage | JSON Schema |
| hos_get_template | kind 为 worker、job 或 onepage | 只读样例文本 |
| hos_validate | manifest_yaml 字符串，snapshot 可选 JSON 对象 | valid、errors，核对 AI 身份和服务 ID |

工具使用 stdio，Codex 启动同机 Python 子进程，无需常驻服务、API Key 或开放端口。远程云端 Codex 读取的是它所在环境的文件，不能经此配置控制另一台 Mac。不要将私有数据、令牌和个人文件交给模型。卸载只删除自己新增的项，执行 codex mcp remove hos-dev。项目移动后需更新绝对路径，版本升级后重启会话。

## 遇到问题

先读 [故障知识库](../knowledge/README.md)。内置自检的 15 项中，握手检查同时验证知识库检索。自检启动后异常退出时检查输出目录里的 review.md。手动查询可运行 python3 .agents/skills/hos-service/scripts/knowledge.py search "structuredContent"。工具包升级后重新打开 Codex 会话。

## 从样例到 OpenClaw 真实服务

1. 用新的项目分支给 Codex 下发下方任务，要求旧调度保持唯一生产写者。离线开发时不要求服务自己运行 MCP。
2. 业务测试使用临时数据目录、专用测试输入和本地输出。以 templates/service.md 为基线。真实输出的服务 ID、runId、序列、终态与工作结果由业务测试核对。
3. 单独执行下方本地校验，不经过模型转发私有快照。参数为服务清单和真实测试快照。校验器做结构、重复键和身份检查，不做端口、路径可信度、业务正确性或进程管理检查。YAML 使用安全子集，易混淆标量请引号包裹。
4. 最终验收仍须按 tests/cases.csv 在实现 hosd 后完成注册、登录恢复、真实 Catalog 加载、单写者与回退演练。报告分开写清夹具、业务、宿主三层证据。

~~~text
$hos-service 将当前仓库里的日报任务抽成独立 job。先识别旧触发和写入边界，缺少代码先报告。交付 hos.yaml、离线输入、One Page 终帧与业务回放测试。旧调度保持不变，禁止真实外发。把业务测试和工具包自检分开报告。
~~~

~~~sh
.venv/bin/python .agents/skills/hos-service/scripts/validate.py hos.yaml evidence/onepage.json
~~~

## 故障定位

- Skill 不可见时检查 .agents 隐藏目录、项目打开位置、Codex 技能启用状态和会话刷新。可让 Codex 直接阅读对应 SKILL.md 临时执行。
- MCP 不可用时核对 codex mcp get hos-dev 所示解释器、脚本和路径权限。stdio 需要允许本地子进程与管道，桥接脚本不能向 stdout 输出调试文本。出现握手超时先在本机可信终端复现。
- 依赖版本不匹配时用同一虚拟环境运行 pip 和脚本。验收输出目录必须全新，避免覆盖旧证据。Swarm 并行时每个代理独立目录，只有协调者管理共享 MCP 配置。
