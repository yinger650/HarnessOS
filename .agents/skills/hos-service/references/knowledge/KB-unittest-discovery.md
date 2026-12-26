# KB-unittest-discovery 测试有失败断言，CI 却通过

## 适用范围

HarnessOS 4569e7c 的行为映射和 Python 3.12 unittest。Swarm 独立复核在 Linux 发现。适用于用例未被发现、跳过或报告空套件。

## 现象与影响

新功能的测试名在 YAML 中存在，函数含必败断言，质量检查仍成功。单测总数保持 17。其他模块通过无法说明这个新行为经过验证。

## 复现步骤

旧版本的隔离副本中新增一个简单函数及其映射，把测试写为 tests/test_sample.py 的顶层函数 `def test_start(): assert False`。运行 `python3 tools/quality.py --base HEAD` 和 `python3 -m unittest discover -s tests`。对照组把函数改为 unittest.TestCase 的实例方法，第二条命令才会失败。

复核时还需把成功的 TestCase 保留在同名 test_sample.py 中，运行完整套件。606d717 在测试中再次发现同名模块，导致外层报 is a built-in class。改为不同文件名可通过。

## 排查与根因

先查详细输出是否有该文件和方法。静态语法树能找到顶层函数，但 unittest 不收集它。即使找到类方法，跳过用例时整个命令也可能成功。仅靠测试数量和退出码不足以确认映射。同样，复盘正文提及方法名而回归段列出其他测试也会产生错误关联。

同名误报源于测试夹具删除了外层真实模块，并将临时路径留在模块搜索路径里。此时 inspect 无法确定文件来源，并非测试类属于内置类型。

## 修复与回退

用 TestCase 的唯一命名方法写测试。工具把 addSuccess 回调中的文件与方法逐条对照映射，空套件和缺结果均返回非零。复盘只接受回归验证段中完整匹配的测试名。内嵌测试要隔离并恢复 sys.modules 及 sys.path。回退时还原验证脚本与映射格式，并在重新加固前暂停合并。

## 回归验证

运行 `python3 -m unittest discover -s tests -p test_gate_execution.py`。修复前顶层失败断言被接受。修复后 tests/test_gate_execution.py::test_undiscovered_and_skipped_methods_never_count 覆盖遗漏、跳过、失败和通过四种结果。tests/test_gate_execution.py::test_unexecuted_references_and_empty_suite_fail_closed 验证空套件和其他路径不能代替映射用例。tests/test_quality.py::test_fix_needs_matching_changed_case 验证在其他段落引用不能代替回归证据。

tests/test_gate_execution.py::test_nested_discovery_preserves_real_test_module 在隔离修复前发现外层模块变为 None。修正后验证模块身份与搜索路径均保持不变。

## 预防规则

复核新用例时先看旧版本是否因目标断言失败。为新语言接入真正的执行器，并用会校验退出码和输出的测试封装，禁止把仅存在的文件或函数名当作通过证据。
