# KB-manifest-path 绝对路径中包含父目录分量

## 适用范围

A01 / T02，Linux，基线 4569e7c 的服务清单和 Skill。涵盖 worker、job 的 argv 首项与 cwd。

## 现象与影响

原校验器接受 /opt/../bin/job 和 /opt/jobs/..。不同实现可能在预检与最终打开时解析成不同路径。离线重放未执行这些文件。

## 复现步骤

在示例的内存副本中替换 argv 首项或 cwd，再调用 Skill 的 validate。对照组只在第二个参数放入 ../literal。另用 Go 编译嵌入的同一份 Schema。

## 排查与根因

旧正则只检查开头的斜线。首次修复中空字符转义多了一层，Python 通过而 Go 报 SCHEMA_UNAVAILABLE，编译器报告 invalid escape sequence。并非示例清单不完整。

## 修复与回退

两个路径字段禁止独立的父目录分量。参数排除 NUL，由 JSON 解码转义后交给正则引擎。同步 Skill 副本。需回退时保持注册关闭，成对回退两个副本，先复核路径来源。

## 回归验证

运行 make integration。tests/test_contracts.py::test_skill_and_schema_reject_traversal_without_rejecting_literal_args 验证旧版误放行和新版拒绝。tests/test_contracts.py::test_executable_go_contracts 在 Go 验证两类非法输入、Schema 编译、合法样例和符号按字面值传递。实际测试只调用固定的 printf 程序。

## 预防规则

每次改动正则都在所有消费端编译并验证同一组正反例。词法检查无法验证符号链接、访问权限和运行期身份，仍需注册和启动时核验。
