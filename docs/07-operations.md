# 07　Mac mini 安装与值守

## 登录策略

首版采用用户 LaunchAgent。在该用户登录的 gui/<uid> 域中运行，锁屏与注销不同。FileVault 冷启动可能等待解锁，机器睡眠期间不能承诺准点执行。先确认是否允许登录后才恢复。若要求断电恢复后无人登录即服务，另开 ADR 评估 LaunchDaemon、专用低权限账户、系统域数据、网络和密钥可用性。依赖桌面、TCC 或登录钥匙串的任务留在用户域。禁止为使测试通过擅自关闭 FileVault、开启自动登录或授予全盘权限。

## 安装演练（待实现后，在测试用户执行）

1. 核实系统、CPU、空间、当前 UID、登录域和旧端口。检查产物来源、校验值与签名。将版本化二进制放入用户拥有且不可被其他用户改写的目录。保留上版。启动前显式设置日志目录、权限和 HOS_HOME。
2. 由安装器生成 ~/Library/LaunchAgents/dev.harnessos.hosd.plist。Label 为 dev.harnessos.hosd，ProgramArguments 用 hosd 绝对路径和 --foreground，RunAtLoad=true，KeepAlive 字典 SuccessfulExit=false，ThrottleInterval=10，WorkingDirectory 和日志采用绝对路径。launchd 不展开波浪号和 shell 变量。启动日志另行轮转。只在用户域安装一个守护进程。
3. 下面是新安装的人工核验顺序。若已注册先检查现有实例，不重复 bootstrap。不要使用 sudo 混用域。

~~~sh
domain="gui/$(id -u)"
label=dev.harnessos.hosd
plist="$HOME/Library/LaunchAgents/$label.plist"
plutil -lint "$plist"
launchctl print "$domain"
# 仅在确认测试实例尚未注册后执行
launchctl bootstrap "$domain" "$plist"
launchctl print "$domain/$label"
hos doctor
hos list
hos ui
~~~

4. 用干净环境重启夹具，验证绝对解释器、工作目录、权限和健康。分别验证锁屏、注销重登、重启后登录。核验菜单中的登录与后台项目是否被禁用。记录实际唤醒和密钥可用时间。

## 诊断与处置

| 现象 | 先看 | 安全处置 |
|---|---|---|
| 终端能跑、登录后失败 | launchctl print、工作目录、解释器、TCC、Keychain | 修正绝对路径与最低权限，不读取用户 shell 启动脚本 |
| 端口冲突 | lsof -nP -iTCP:<端口> -sTCP:LISTEN，替换端口 | 确认旧实例所有人，改测试端口，禁止按名称杀进程 |
| 不断重启 | 退出码、频率、最后一次变更、磁盘 | 停止目标、冻结版本、排查后手动恢复 |
| unknown / 子进程脱离 | PID、启动时刻、UID、进程组、boot_id | 只读隔离，先核归属再恢复 |
| 磁盘空间不足 | 日志轮转、缓存与快照 | 暂停新写，备份后清理可再生缓存，不删数据库 |
| 漏跑或重复 | 时区、睡眠、触发租约、回执 | 冻结入口，按 logicalKey 确认后补偿 |

## 升级、恢复与卸载

冻结新调度，等待在途任务收尾。用 SQLite 在线备份保存注册库，再用业务一致性快照保存数据、清单、版本与校验值。Keychain 引用单独核对，禁止把明文导出进包。临时根目录恢复，执行 integrity_check、对照服务数和游标，禁写启动验证。先前台验证新版本，再在窗口内用 launchctl bootout "$domain/$label" 移除旧测试注册，切换版本与 plist，重新 bootstrap 并检查 doctor。迁移失败恢复旧版本和兼容快照，按迁移手册处理期间写入。卸载先逐个停受管服务、确认无人依赖，再 bootout，移走该实例 plist 和二进制，默认保留数据，记录恢复位置。不得操作 OpenClaw 的系统注册项。
