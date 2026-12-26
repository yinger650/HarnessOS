# KB-schema-line-end 清单标识符尾部换行导致校验不一致

## 适用范围

A01 的服务与页面 Schema，Python 3.12 和 Go 1.26.12，复核 7f04595 时发现。

## 现象与影响

同一个代号在 Skill 预检通过，交给 CLI 却被拒绝。受影响的有 id、version、dependsOn、secretRefs、dailyUTC、adapterRef 和快照 serviceId。

## 复现步骤

从合法示例复制一份对象，给上述任一字段的合法字符串末尾添加单个 LF，再用 JSON 序列化为清单。确保换行是字段值的一部分。分别交给两种校验器，对照原样例。

## 排查与根因

Python 正则中的美元符号还可以匹配最后一个换行前的位置。Go 按严格末尾匹配。即便对象解析后的值相同，Schema 的判断也可能不同。

## 修复与回退

给完整格式匹配字段添加明确的换行排除条件，更新两个 Skill 副本及 HTTP 路径参数。回退时保持两端版本同步，在接入前先核对原字段，不要自动去掉字符或改写参数。

## 回归验证

tests/test_contracts.py::test_identifiers_require_a_full_string_match 修正前七个断言失败，修复后所有反例均拒绝，普通多行参数仍被保留。tests/test_contracts.py::test_control_plane_and_one_page 同时检查 URL 参数约束。运行 make integration。

## 预防规则

为每个跨语言的整串格式约束提供带终止换行的边界样本。自然语言摘要、报告、程序参数不套用标识符规则。
