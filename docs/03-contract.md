# 03　共享契约 v1

A01 提交的 v1 基线供独立评审。合并前仍处于候选状态。控制面 1.0.0 的 [OpenAPI 3.1](../contracts/openapi.yaml) 使用相对引用，请将目录中的两份 Schema 一起分发。清单用 hos.dev/v1，页面用 hos.page/v1。Schema 的 $id 只用作稳定标识，加载本地副本。产品、服务与 SDK 独立演进。

生成类型只是传输结构，JSON Schema 与语义校验共同决定输入是否合法。读取端先发布，写入端再按能力启用扩展。只为可选且能兼容已部署读端的字段提升次版本。删除、改名、收紧输入或扩大旧读端拒绝的枚举值须开新主版本并保留旧读端。先在变更说明标记弃用、迁移样例与回退方法，完成双版本回放和消费方确认后方可移除。v1 当前无已弃用字段。

## 清单

YAML 1.2 单文档，最多 64 KiB。v1 的数值字段使用不带前导零的十进制整数，避免将端口误读为八进制。时间和代号按字符串处理，推荐加引号。禁止重复键、别名、合并键、自定义标签、未知字段。加载后验证 JSON Schema，再验证 argv[0] 是可信绝对可执行路径、目录权限、引用存在、依赖无环、无自依赖、无端口冲突、无明文秘密。摘要取规范化 JSON 的 SHA-256，仅标识内容。探测目标只允许回环且禁止重定向。manifest 不可注入任意控制环境变量。managed 接入只读，adapterRef 必须已安装且允许列表命中，禁止隐式下载。

| kind | desired | observed 与行为 |
|---|---|---|
| worker | stopped / running | stopped → starting → running → stopping → stopped，失败走 backoff 或 failed，身份冲突 unknown |
| job | disabled / enabled | idle → running → succeeded 或 failed，完成后等待下次触发。run-once 不改变计划 |
| managed | observed | available / unavailable / unknown，首版无写操作 |

健康独立取 unknown、healthy、degraded。apply 新建默认 stopped 或 disabled。正在运行时仅更新下次 revision，显式 restart 才切换。start 对 job 启用调度，stop 关闭后续触发，活跃任务默认排空。worker 停止依赖检查返回具体阻塞者。job 固定 UTC 每日 HH:MM，首版跳过错过的时点并审计，不自动补跑。手动补跑沿用原 logicalKey。同一任务不重叠，冲突记 skipped，不自动重试。job key 建议 service/date/input-version，追踪外部回执，外部结果不明必须人工核账。

## 控制面

基址 /api/v1。时间 RFC3339 UTC，容量字节，CPU 百分比数值，缺失为 null 并给 reason。下表路径相对基址。GET 同步 200。每次写入需 Idempotency-Key，有状态修改另需 If-Match 当前 revision，首次创建 If-None-Match: *。同一身份同键同载荷返回原结果，异载荷 409，操作记录保存至少 24 小时。业务去重表不能按该期限清理。

| CLI | HTTP | 输入 → 输出 |
|---|---|---|
| hos validate FILE | POST /validate | manifest → valid、warnings、fieldErrors，不写服务 |
| hos apply -f FILE | PUT /services/{id} | manifest → id、revision、digest，首次 201 |
| hos list / inspect ID | GET /services 或 /services/{id} | items、nextCursor 或 ServiceView |
| hos start/stop/restart ID | POST /services/{id}/actions | action、expectedRunId（若有）→ 202 operationId |
| hos run ID --key K | 同上 | action=run、logicalKey → 202 operationId |
| hos operation OP | GET /operations/{op} | pending / succeeded / failed、runId、error |
| hos logs ID --tail 50 | GET /services/{id}/logs?tail=50 | lines、nextCursor，最多 500 行 |
| hos metrics ID | GET /services/{id}/metrics?window=1h | samples、scope、stale |
| hos boost ID --rss-mib 2048 --minutes 30 | PUT /services/{id}/override | rssMiB、ttlSeconds（60–86400）→ mode=alert、expiresAt |
| hos events | GET /events | SSE id=seq，支持 Last-Event-ID，超出保留期发 reset 后全量刷新 |
| hos doctor | GET /system | version、capabilities、host、storage、clock、recentErrors |
| hos remove ID | DELETE /services/{id} | 只解除已停止且无引用的注册，保留数据和审计 |

ServiceView 示例：

~~~json
{"id":"fixture-worker","kind":"worker","revision":3,"activeRevision":3,"desired":"running","observed":"running","health":"healthy","runId":"r-7","pid":401,"capabilities":["stop","restart","rssAlert"],"sample":{"at":"2026-01-01T00:00:00Z","cpuPct":12.2,"rssBytes":10485760,"scope":"group","stale":false}}
~~~

错误统一为 {"error":{"code":"DEPENDENTS_ACTIVE","message":"仍有依赖者","retryable":false,"requestId":"req-7","details":{"ids":["client"]}}}。400 非法输入，401/403 鉴权，404 不存在，409 状态冲突，412 版本过期，422 语义或能力不支持，429 限流，503 依赖不可用。CLI 退出码 0 成功、2 参数、3 认证、4 冲突、5 运行失败、6 超时。--json 仅向 stdout 输出机器数据。异步 CLI 默认等待操作结束，超时保留 operationId，不暗示撤销。

## 服务侧最小协议

宿主注入 HOS_SERVICE_ID、HOS_RUN_ID、HOS_DATA_DIR、HOS_CACHE_DIR、HOS_TEMP_DIR、HOS_LOG_DIR，job 另有 HOS_LOGICAL_KEY。服务只写自己的目录。worker 若声明 healthPort 则 GET /healthz，200 且 status=ok 才就绪，503 表示等待。间隔 5 秒、超时 2 秒、连续 3 次失败标 degraded。未声明则只报告进程存活。stdout 每行 JSON 包括 at、level、event、message，单行上限 16 KiB，stderr 也要脱敏。job 退出 0 表示持久化完成，非 0 失败，未核对副作用前不重新投递。

## One Page 补充

AI 类型的 worker 与 job 强制声明 profile: ai 和 onePage.version，详见第 09 章与 contracts/onepage.schema.json。 见 [Catalog 契约](09-onepage.md)。
