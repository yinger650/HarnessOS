# KB-go-worktree 独立工作树构建出现 error obtaining VCS status

## 适用范围

A01 构建 Go 1.26.12 命令行程序。Linux 工作树使用 .git 指针文件，父目录存在不可用的 .git 目录。

## 现象与影响

仓库中的 git status 正常，go test 通过，go build 编译命令入口时退出 1，报告 VCS status 和 exit status 128。

## 复现步骤

在隔离测试根下建立空 .git 目录，将工作树放在其子目录。从工作树运行 go build -x -o 临时目标 ./cmd/hos，核对 git status 的执行目录。不要变更已有仓库的元数据。

## 排查与根因

Go 编译时尝试嵌入版本控制信息，在父目录执行 git status --porcelain。该目录并非可用检出，当前工作树的提交和依赖都正常。

## 修复与回退

本地开发构建与冒烟测试指定 -buildvcs=false。交接证据单独记录提交号。若发布流程需要嵌入 VCS 信息，在干净的独立仓库恢复默认选项，并先验证产物内的版本。

## 回归验证

tests/test_contracts.py::test_command_skeleton_and_no_implicit_start 覆盖两个可执行文件，早期在构建第一个程序时失败。修复后 make integration 能编译并检查版本、合法清单、脱敏错误和未实现操作的退出码。

## 预防规则

先检查实际命令的工作目录。严禁删除上级目录、修改全局 Git 配置或关闭模块校验来绕过构建问题。
