# KB-doc-scope 文档检查因本地复盘草稿或依赖的链接失败

## 适用范围

HarnessOS tools/check.py，旧版 43309f8，Linux 与 Python 3.12。搜索词包括 AssertionError、断链、node_modules、.venv、evidence。

## 现象与影响

相同提交在干净工作区通过，在写入本地复盘或安装依赖后可能失败。提示中的 Markdown 文件位于私有证据或依赖目录，错误信息还可能包含原始链接。

## 复现步骤

在隔离工作区的 evidence、.venv 和 node_modules 中分别放一份引用不存在文件的 note.md。执行 python3 tools/check.py。再把同样的无效链接放入 docs 中作为对照。使用人工构造的链接，不要复制现场数据。

## 排查与根因

之前的递归扫描不区分仓库文档和本机产物。测试在 node_modules/note.md 处触发断言。排除依赖与证据后，把坏链接放到项目文档仍可触发失败，说明需要调整扫描范围。

## 修复与回退

在遍历时跳过 .git、.venv、node_modules、dist、evidence，并跳过符号链接文件。仍检查仓库自身的 Markdown。旧版可在不含本地证据的独立检出中验证，不要删除原始资料或关闭全部链接检查。

## 回归验证

tests/test_pipeline.py::test_private_evidence_not_treated_as_repository_docs 在修复前因私有目录断链失败。修复后前一组返回 0，项目文档断链仍返回非零。执行 python3 -m unittest discover -s tests -p test_pipeline.py。

## 预防规则

新增自动扫描时明确私有数据与第三方内容的边界，同时保留一条真正错误的反例。不要把私人日志提交到仓库来复现。
