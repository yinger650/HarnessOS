# A03 · OpenClaw 离线盘点

**T04 BLOCKED**。尚无经授权的目标、旧任务源码、触发与写入证据、凭据来源或回退人。未选择真实试点。下一步由服务所有者明确只读范围、提供脱敏材料，由迁移负责人逐项核对，独立评审者核验后交协调者。禁止据此操作调度器、网关、凭据或生产数据。

## 先试虚构样本

在仓库根目录运行，使用 Python 3.10+ 标准库。检查器只读标准输入，不查主机、打开材料中的路径或执行操作。

~~~sh
python3 -I inventory/redacted/check_inventory.py < inventory/redacted/fixture.json
python3 -I inventory/redacted/check_inventory.py < inventory/redacted/template.json
python3 -m unittest discover -s tests -p 'test_inventory.py' -v
~~~

[虚构样本](fixture.json) 预期退出 0，`mode=fixture`、`status=OFFLINE_ONLY`、`shortlist=["unit-001"]`。[空表](template.json) 预期退出 2，`BLOCKED`，缺授权引用。退出 1 表示所有卡均有阻塞，退出 2 表示材料缺失、格式错误或存在冲突。检查器不验证授权或证据的真实性，任何结果都不能证明 T04 通过或批准切换。

## 授权后填写

复制空表及[迁移卡](../../templates/service.md)至私有 `evidence/A03/<commit>/T04/`。每个单元填一张卡，所有候选放入同一个 `cards` 数组。按[迁移手册](../../docs/04-openclaw.md)交叉核对实际源码、版本对应的只读任务清单、所有 profile、登录项、系统调度、端口、队列、回调及手动入口。旧流程保留唯一生产写权。未查明的项留空并记录阻塞，禁止用猜测补齐。

UTF-8 JSON 上限 64 KiB。只用固定枚举和三位编号的代号，例如 `unit-001`。同一对象在不同卡上复用代号。编号映射和原件由所有者私下保管。不要输入用户名、主机名、路径、真实任务名、收件人、提示词、私有地址、凭据值或真实业务键。手工复核脱敏后再提交。工具拒绝重复键、未知字段和自由文本，错误输出仅含固定类别。

| 盘点字段 | 填写与核对 |
|---|---|
| mode、scope、authorization | 填 `redacted`、`inventory-only`、`grant-NNN`。仅供虚构演示时，mode 和 authorization 均填 `fixture`。 |
| id、owner、profile、source、audit | 依次为 unit、role、profile、source、proof 代号。audit 指向本机交叉核对记录，含触发、作用目标和凭据来源。 |
| kind、classification | `job` 或 `worker`，`ai` 或 `ordinary`。在迁移卡写分类依据。AI 补记[概括页](../../docs/09-onepage.md)的业务问题、进展、失败、产物脱敏与终帧验收。 |
| triggers | 逐项给出 trigger 代号、source 和 state。来源选 openclaw、launchd、cron、queue、webhook、manual、hos。仅一个旧入口 active，其余 disabled。复杂 cron 或夏令时无法等价迁移时保留旧入口，HOS 禁用计划，独立运行仍阻塞。 |
| context、tools | 输入和依赖选 snapshot、file、clock、model、shared-service、session、memory、gateway。工具填 tool 代号列表。记录模型、会话、共享服务、时钟和目录依赖的替代方法。 |
| credentials | ref 填 cred 代号，source 选 keychain、env、file、profile、service，access 选 read 或 write。确认无凭据或无工具后，对应数组才可填 `[]`。 |
| legacyWriter、outputs、receipt | 填 writer 代号。每个 target 仅列一次，writers 只含该旧写者。effect 选 artifact（独占本地产物）、shared-write、external、queue-ack。receipt 代号指向本地结果或回执账本。 |
| offlineReplay、oldOutput | 分别用 proof 代号指向离线回放和旧结果。缺证据填 `null`。 |
| rollback | owner 填回退人 role 代号，scope 固定 unit，switch 填单元独占的 switch 代号，proof 指向隔离恢复证据。无已核验的独立开关时整项填 `null`。 |

`graph` 从左到右为五组节点，表示该单元经过的阶段。虚构样本为 `trigger-001 → snapshot + model + cred-001 → tool-001 → target-001 → receipt-001`。禁用入口留在原卡。分支、重试和逐工具权限在本地迁移卡另画连线，检查器无法发现遗漏的依赖。

按可离线回放、无生产写入、无会话依赖、有旧输出、可逆开关各计一分。写权限按有写入风险处理。首轮保守排除缺回放、存在写入、依赖会话或网关、无独立回退的单元。其余最高分并列展示，由所有者核对稳定输入、旧结果、迁移成本和独立性后选一项。缺少旧结果须先补齐基线，才可做对照。

## 本机核对记录（空表）

| 必填材料 | 脱敏证据代号 / 结论 |
|---|---|
| 授权目标、范围、版本、安装来源、用户与登录方式、时区、架构 | |
| 源码入口、调度时区与夏令时、漏跑和并发规则、活动及禁用入口 | |
| 每个工具所用凭据的来源与最小权限、网络出口、TCC、存储所有者 | |
| 输入键、写入目标、唯一写者证明、去重、游标、未决回执与核账人 | |
| 最近三次旧结果、配置摘要、快照、恢复耗时、失败阈值、回退人 | |
| 回退开关作用域、隔离演练证据、独立性阻塞、试点结论与独立评审 | |

回退预案只在隔离副本演练。出现重复、漏单、未知回执、泄露或不可解释的差异时，冻结该单元的新入口与重拉，排空并保存检查点，确认新写权已撤销。按业务键区分已提交、未提交和未知，未知项先隔离人工核账。核对状态兼容性，保留已接受的新写入，按核账结果恢复旧游标。仅恢复一个旧入口，验证下一输入只处理一次并记录耗时。禁止整体停用 OpenClaw。现场切换或回退均另需目标、范围、窗口明确的授权。
