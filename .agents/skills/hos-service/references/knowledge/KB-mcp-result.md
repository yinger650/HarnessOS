# KB-mcp-result MCP 已握手但读取 structuredContent 时报 NoneType

## 适用范围

HOS 开发桥接器与 Python MCP SDK 1.29.0，Linux 离线验收。适合工具已发现且调用后出现 TypeError 或 NoneType object is not subscriptable 的情况。尚未完成握手的 TimeoutError 应先检查进程与管道。

## 现象与影响

工具列表可见，读取能力或校验结果时自检中断。调用方得到的 structuredContent 是 None，无法判断清单和页面是否有效。

## 复现步骤

让测试替身返回 isError=false 和 structuredContent=None。模拟旧代码按字典取 mode 键即可复现异常。再分别测试 isError=true 和结构化对象含 valid=false，确认能区分工具失败与业务校验失败。

## 排查与根因

当时已确认响应缺少结构化对象，客户端仍直接取下标。检查返回注解、工具输入 Schema 和 isError。不能仅凭 None 认定是某个 SDK 版本或网络故障。早期调用同时存在无类型参数的 dict 返回注解和字符串化的页面参数。

## 修复与回退

bridge.py 使用带类型参数的字典返回值，hos_validate 接收 manifest_yaml 字符串和 snapshot 对象。重启客户端刷新工具清单。smoke.py 在取键前检查 isError 和结构化对象类型。若仍失败，先用 validate.py 校验本地两份样例，并把 MCP 状态保留为失败。

## 回归验证

tests/test_knowledge.py::test_structured_content_contract 检验缺对象、错误响应和合法的否定结果。运行 python3 -m unittest discover -s tests -p test_knowledge.py。再以全新目录运行 smoke.py，确认 MCP 校验接受匹配页面、拒绝不匹配的服务 ID。旧代码对空对象直接下标会失败，现有检查会报告缺少结构化结果。

## 预防规则

升级 SDK 或变更工具时，除列表发现外要真实调用并验证返回内容。禁止用空字典默认值把协议错误转成业务成功。只把脱敏样例传给工具。
