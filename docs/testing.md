# HShell 验证记录

## 构建目录与故障恢复

保留仓库中的 `build/go.mod`，使根模块的 `go test ./...` 和 `go vet ./...` 跳过构建产物。Windows 构建脚本还会显式测试 `./internal/...`、`./native/...` 和 `./tools/...`。旧版 QA 演示目录可以保留。清理时只删除构建目录内的产物。

Linux 的 `linux/test.sh` 在临时目录运行整目录删除测试，覆盖中断保存、取消、确认后文件替换和上传断点保护。GTK 测试会选择自定义空闲时间，并模拟保存过程中失去核心响应和输入队列已满，检查未提交的文本可复制、窗口可关闭。

## Windows 崩溃日志

下列测试使用临时目录和独立子进程，覆盖正常退出、窗口回调与后台任务 panic、Go 致命错误、强制结束、归档与保留范围。内存测试只限制一次性子进程的提交量，验证报告能保留 Windows 进程上限、VirtualAlloc 失败原因和堆栈。请在支持嵌套作业的 Windows 测试环境运行。

```powershell
$env:HSHELL_UI_TEST = '1'
$env:HSHELL_CRASH_MEMORY_TEST = '1'
go test -trimpath -ldflags='-s -w -H=windowsgui' -mod=readonly -p 1 -count=1 -v -run '^Test(CrashLog.*|UnmarkedFilesNeverAdopted|ReentrantPeekMessage)$' ./native
```

`TestReentrantPeekMessage` 使用跨线程通知在隐藏窗口取消息期间触发回调，让 Go 调用栈增长，验证取回的窗口、消息号和参数仍然正确。

## 连接分组与浮窗

分组存储测试使用临时加密连接簿，覆盖旧版组名、空组重启、重名校验、变更成员、删除分组保留连接及写入失败回滚。Windows 在隐藏窗口验证筛选、多选、滚动、150% 缩放、可选下拉框和浮窗收回。Linux 的 `linux/test_ui.py` 使用打包后的 GTK 客户端创建和删除分组，并用保留的连接登录回环服务器。

Windows 的 `TestWindowFrameTheme` 检查标题栏深色状态、菜单背景、Alt 访问键、版本提示宽度和菜单与工具栏交界处的点击位置。`TestWindowFrameRepeatedSwitches` 在独立监控和文件窗口打开时切换明暗，比较切换前后的焦点、GDI 和 USER 对象数。系统高对比度下保留系统颜色，跳过对深色外观的断言。

```powershell
$env:HSHELL_UI_TEST = '1'
$env:HSHELL_SILENT_AUDIO_TEST = '1'
go test -mod=readonly -count=1 -v -run '^Test(ConnectionGroup.*|GroupRollbackAndLegacy|OpenSSHSafeImportExport|FloatingPanelTerminals|FloatingPanels|WindowFrame.*|ConnectionButton)$' ./internal/profiles ./native
```

## Windows 监控明细和输入

使用隐藏测试窗口、本机回环 SSH 和示例数据。验证长刷新间隔下的首次读数、同时打开两张设备表时的终端和文件操作、跨标签和断线时的显示，以及持续输出时的消息调度。监控范围测试还会检查切换选项、保存设置、分屏时的后台曲线，以及多个会话采样过程中关闭标签和隐藏侧栏。测试不需要真实服务器。

```powershell
$env:HSHELL_UI_TEST = '1'
$env:HSHELL_SILENT_AUDIO_TEST = '1'
go test -mod=readonly -count=1 -v -run '^Test(MonitorScope.*|MonitorDiskChangeOnReturn|MonitorInitialDelay|MonitorDisabledOnConnect|MonitorFirstRates|MonitorDetails|DetachedMonitorDetails|DetailsAlongsideShell|DevicePagingAndDPI|FloatingPanels|PostedMessageDuringContinuousWork|DialogClickBeforeRepaint)$' ./native
```

单独验证监控栏与终端之间的焦点切换时，设置 `HSHELL_UI_TEST=1`，运行以下命令。测试用本机回环 SSH 连接，先将监控栏拖出，两边各停留 10 分 30 秒，最后连续切换 40 次。请使用独立的测试桌面，其他窗口抢走键盘焦点会中断长测。

```powershell
$env:HSHELL_FOCUS_SECONDS = '630'
go test -count=1 -timeout 27m -v -run '^TestDetachedMonitorFocus$' ./native
Remove-Item Env:HSHELL_FOCUS_SECONDS
```

## 安装进度和静默更新

`TestWindowFrameEdges` 检查 Windows 10 深色标题栏下方以及左右、底部边框，覆盖主窗口、监控、文件、网卡和磁盘明细窗口。使用 DWM 原生配色或高对比度时跳过自绘像素检查。

`TestScheduleAndCancelUpdate` 和 `TestMSIOnlyOnExplicitInstall` 验证预约、取消、重启选择和异常退出。`TestInAppInstallerCommand` 仅核对系统安装程序路径及静默参数，不启动安装。`TestSignedMSIHandoffAndCleanup` 验证签名、文件锁和未完成更新的提示。真实升级只在独立测试账户运行，`installer/test-msi.ps1` 检查缺少旧版时拒绝静默安装，并用已锁定的 MSI 模拟退出时升级。

使用 Windows Installer 的界面预览查看 `HSPrepare` 和 `HSProgress`。确认初始状态、中文高度和取消按钮。在完整安装界面中，准备阶段显示滚动动画，实际进度由 MSI 的 `SetProgress` 事件驱动。静默模式跳过界面。

## 安装向导的备份文件提示

常规构建会编译并运行 `installer/test-rollback-ui.cpp`，用 MSI 记录验证向导保留原界面级别，只在 `RollbackCleanup` 阶段自动确认符合条件的 1926 / 1307 提示。其他错误码、程序或配置路径、回滚操作以及提供取消或重试的对话框仍走默认处理。此项测试不会安装产品。带安装、升级和卸载的集成测试仅在无现有 HShell 安装的专用测试环境中进行。

## v1.5.0 全局超时、监控、独立窗口和文件夹

[实测结果与边界](validation-1.5.0.md)包含默认 30 分钟的等待结果、不同标签的到期行为、面板资源、回环 SSH 负载和单次采样开销。以下命令在 Windows x64 的干净源码目录中执行。使用测试账户的独立 PowerShell 窗口，旧版配置由脚本在测试目录生成。预览测试使用示例会话和临时配置，部分交互测试会操作系统剪贴板。

```powershell
$env:HSHELL_UI_TEST = '1'
$env:HSHELL_SILENT_AUDIO_TEST = '1'
# 指向本机 POSIX shell。缺少时 Windows 会跳过两项脚本测试。
$env:HSHELL_TEST_SH = 'C:\Program Files\Git\bin\bash.exe'
.\build.ps1 -DesktopTests
$env:HSHELL_PAYLOAD_DIR = (Resolve-Path 'build\obj\app').Path
go test -mod=readonly -p 1 -count=1 -v -run '^TestReleaseProcessIcons$' ./native
go mod verify
go vet -mod=readonly -p 1 ./...
.\tools\check-upgrade.ps1

$remote = '^Test(Folder.*|Monitor.*|DeviceCounters|Disk.*|ProcessPagingAndSorting|StackedDiskAndDisabledProbes|LoginWithoutSaving|JumpAndInteractiveAuthentication|Idle.*|ResumeAcrossRestartAndVerifyBytes)$'
$ui = '^Test(AdaptiveInterval|DevicePagingAndDPI|UnavailableMetricsLast|MonitorDetails|FloatingPanels|HomeLighting|PanelChoicesAndMonitor|GlobalTimeoutLabels|CustomIdle|IdleSessionMenu|ConnectionButton|FolderPanel|LiveTerminalSearch|SearchAcrossSoftWrap|FileMenuAndOrdering)$'
go test -mod=readonly -count=1 -v -run $remote ./internal/remote
go test -mod=readonly -count=1 -v -run $ui ./native

# 可选，Go 竞态检测需要兼容的 x64 C 编译器。外部链接只用于测试。
$env:CGO_ENABLED = '1'
go test -race -ldflags=-linkmode=external -p 1 -mod=readonly -count=1 -run $remote ./internal/remote
go test -race -ldflags=-linkmode=external -p 1 -mod=readonly -count=1 -run $ui ./native
$env:CGO_ENABLED = '0'

# 一分钟全局设置、触发输入和永不自动断开，约需两分钟
$env:HSHELL_GLOBAL_IDLE_TEST = '1'
go test -p 1 -count=1 -v -timeout 4m -run '^TestGlobalIdleWallClock$' ./native
$env:HSHELL_REAL_IDLE_TEST = '1'
go test -p 1 -count=1 -v -timeout 35m -run '^TestDefaultIdleWallClock$' ./native

# 计数器解析与连续采样对照
$env:GOMAXPROCS = '1'
$env:GOGC = '45'
$env:GOMEMLIMIT = '96MiB'
go test -mod=readonly -p 1 -run '^TestMonitorDeviceBounds$' -bench '^BenchmarkMonitorCounters$' -count=3 -benchtime=450ms -benchmem ./internal/remote
$env:HSHELL_MONITOR_LOAD = '1'
go test -mod=readonly -p 1 -count=1 -v -run '^TestMonitorFootprint$' ./native

# 监控、文件和两个明细窗口的收起及恢复。8 小时或 24 小时另调秒数和超时。
$env:HSHELL_TEST_FLOATING = '1'
$env:HSHELL_SOAK_SECONDS = '900'
go test -mod=readonly -p 1 -count=1 -timeout 20m -v -run '^TestSoak$' ./native

$env:GOMAXPROCS = '2'
$env:GOGC = '70'
$env:GOMEMLIMIT = '225MiB'
foreach ($n in 1,10,30,31,50) {
    $env:HSHELL_MATRIX = "$n"
    go test -mod=readonly -p 1 -count=1 -timeout 5m -v -run '^TestWindowsMatrix$' ./native
}
$env:HSHELL_CYCLES = '500'
$env:HSHELL_BATCHES = '200'
go test -mod=readonly -p 1 -count=1 -timeout 8m -v -run '^Test(SessionChurn|ContinuousOutput)$' ./native
$env:HSHELL_CYCLES = '1500'
go test -mod=readonly -p 1 -count=1 -timeout 8m -v -run '^TestSessionChurn$' ./native
```

测试结束后关闭测试 PowerShell，以免把负载测试的环境变量带入正常构建。采样对照时在另一个干净目录检出 `67e0e71`，仅同步 `native/monitor_load_windows_test.go` 和 `internal/testssh/server.go`，两个目录分别用 Go 1.26.12 执行 `go tool go-winres make --arch amd64 --out native/rsrc`，保持两个版本的资源生成步骤、窗口尺寸、计时方式和回环响应一致。计数器微基准是 v1.5.0 新增的用例。

多会话对照也使用上述两份源码，同一会话数先后跑两个版本，第二轮交换顺序。另有一轮为核对系统计时波动，仅在两边的测试副本中用 Go `-overlay` 替换 [matrix_windows_test.go](../native/matrix_windows_test.go) 的持续输出负载。把 125 和 250 毫秒的定时器分别改为 127 和 254 毫秒，把前台循环条件改成 `len(echo) < 40`。每个输出标签仍发送 80 批，产品代码保持一致。

[分项诊断](validation-1.5.0.md#连续采样和绘制分项检查)使用 Go `-overlay` 作用于测试文件，不修改产品代码。长采样只将 `TestMonitorFootprint` 的 3 组增加到 60 组。界面单项使用同样的 1364 × 821 测试窗口，保持一个回环会话，先预热 30 轮。以每轮 3 次 `render` 对照 `settings → render → dismiss → manager → render → dismiss → render`，各跑 1,000 轮。每 250 轮清空测试消息队列、执行 `debug.FreeOSMemory` 后读取进程指标。不要把这类手动回收加入产品。

发布前另在一次性 Windows 测试环境按下文的安装说明核验 MSI。正式签名后再验证本地清单，在新版成为最新公开 Release 后才把 `HSHELL_VERIFY_RELEASE` 设成 `1.5.0` 运行公开渠道检查。

## v1.4.2 粘贴、删除确认与安装

该版本数据见 [v1.4.2 验证结果](validation-1.4.2.md)。[v1.4.1 验证结果](validation-1.4.1.md) 记录了并发传输、断线续传和性能测试。[v1.4.0 验证结果](validation-1.4.0.md) 记录了引入 MSI 和旧版导入时的测试。复现旧版构建或更新行为时请检出对应标签。

在 Windows x64 上按 [构建说明](../README.md#开发者构建) 准备工具。在测试账户打开独立的 PowerShell 窗口，以下命令从仓库根目录运行。DPAPI 测试要在同一账户下生成和读取模拟凭据。

```powershell
$env:HSHELL_SILENT_AUDIO_TEST = '1'
.\build.ps1 -DesktopTests
Remove-Item Env:HSHELL_SILENT_AUDIO_TEST
go mod verify
go vet -mod=readonly -p 1 ./...

# 需要本地有脚本列出的历史提交。也可以提供离线源码目录。
.\tools\check-upgrade.ps1
# .\tools\check-upgrade.ps1 -SourceRoot D:\fixtures

$parallel = '^Test(ParallelTransferChannels|ParallelMixedReconnect|ParallelCancelStalledSetup|TransferBuffer|ParallelBatchResizing|CancelParallelUploads)$'
go test -mod=readonly -p 1 -count=5 -shuffle=on -run $parallel -v ./internal/remote

# 第一次测版本默认值，第二次测 20 并发。测试限值只影响计时用例。
$env:HSHELL_TRANSFER_BENCH = '1'
go test -mod=readonly -count=3 -run '^TestTransferLatency$' -v ./internal/remote
$env:HSHELL_TRANSFER_BENCH_LIMIT = '20'
go test -mod=readonly -count=3 -run '^TestTransferLatency$' -v ./internal/remote
Remove-Item Env:HSHELL_TRANSFER_BENCH, Env:HSHELL_TRANSFER_BENCH_LIMIT
$pattern = '^Test(ReselectUpload|ParallelBatch|InterruptedLarge|ResumeAcross|NetworkLoss|UploadPermission|DownloadResume|CancelActive|CancelQueued|ConcurrentTabs|DeleteTree|IdleRealSession)'
go test -mod=readonly -p 1 -count=15 -timeout=5m -shuffle=1798332146066707100 -v -run $pattern ./internal/remote
go test -mod=readonly -run '^$' -fuzz '^FuzzGuard$' -fuzztime 30s -parallel 3 ./internal/guard

# 在其他 HShell 程序和测试已退出后单独运行。前者使用隐藏窗口，后者实际等待半小时。
$env:HSHELL_UI_TEST = '1'
$guard = '^Test(FileDeletion|DeleteTreeConfirmation|CommandGuardWire|GuardWrappedPrompt|TerminalKeys|PathDraft|PasteGuardWire)$'
go test -mod=readonly -count=5 -p 1 -shuffle=on -run $guard -v ./native
go test -mod=readonly -count=1 -v ./internal/guard
$env:HSHELL_PAYLOAD_DIR = (Resolve-Path 'build\obj\app').Path
$env:HSHELL_TEST_EXE = Join-Path $env:HSHELL_PAYLOAD_DIR 'HShell.exe'
$env:HSHELL_CONNECTED_SECONDS = '60'
go test -count=1 -p 1 -timeout 5m -v -run '^(TestWindowsArtwork|TestPackaged|TestPackagedSession)$' ./internal/brand ./native
Remove-Item Env:HSHELL_TEST_EXE, Env:HSHELL_PAYLOAD_DIR, Env:HSHELL_CONNECTED_SECONDS
$env:HSHELL_REAL_IDLE_TEST = '1'
go test -count=1 -timeout 35m -v -run '^TestDefaultIdleWallClock$' ./native
Remove-Item Env:HSHELL_REAL_IDLE_TEST, Env:HSHELL_UI_TEST
```

历史源码的离线目录按 `D:\fixtures\1.3.2\internal\profiles` 组织，每个版本单独一份。使用原版序列化代码写入临时数据。v1.0.0 的偏好用当时的明文 JSON 格式。测试不会读取真实的旧版通讯录。

**安装测试会实际注册、升级及卸载程序。** 仅在没有现有 HShell 安装、进程和同名快捷方式的测试账户中运行。以下第二个包仅用于模拟未来升级，不能发布。

```powershell
.\installer\build.ps1 -Exe .\build\obj\app\HShell.exe -Version '1.5.1' -OutputDirectory .\build\upgrade-qa
.\installer\test-msi.ps1 -UpgradePackage .\build\upgrade-qa\HShell-x64.msi
```

**服务器端删除测试**在一次性 Linux 测试环境执行 `python3 -I -S tools/testdata/test_delete_tree.py`。它会在临时目录中创建并删除测试文件。仅在独立的纯内存虚拟机中，具备 BusyBox 和挂载权限时，设置 `HSHELL_RAMFS_MOUNTS=1` 增测绑定挂载保护。常规 Go 测试只通过本机模拟的 SSH 服务检查协议，不执行被测的终端命令。

**安装预演**另用 `-PreviousPackage` 指向经校验的 v1.4.2 正式 MSI，检查连接数据、手工桌面图标和原有开始菜单选项。再测试本版修复、未选桌面、勾选登录启动、异常同名文件、模拟下版升级和卸载。只允许在独立测试账户执行。

**发布校验**需要维护者用项目密钥签过的本地更新清单。可选的 `HSHELL_RELEASE_JSON` 指向 GitHub API 返回的单条公开 Release JSON。第二组命令仅在 v1.5.0 为最新版本期间运行，会访问 GitHub 和下载 MSI，不启动安装。

```powershell
$env:HSHELL_RELEASE_DIR = (Resolve-Path 'build\release').Path
go test -count=1 -v -run '^TestPublisherArtifacts$' ./internal/update
Remove-Item Env:HSHELL_RELEASE_DIR
$env:HSHELL_VERIFY_RELEASE = '1.5.0'
go test -count=1 -timeout 5m -v -run '^TestPublicRelease$' ./internal/update
Remove-Item Env:HSHELL_VERIFY_RELEASE
```

## Windows 环境

这组测试在 Windows x64 上使用 Go 1.26.8 运行。图形界面测试需要有可用的交互式桌面和 Explorer。测试使用临时配置、随机生成的密钥和密码、绑定至 `127.0.0.1` 的 SSH 服务及内存文件系统。服务只回显测试输入和固定采样内容，不执行本机命令。

| 范围 | 验证方式 |
| --- | --- |
| 连接记录 | 新建、修改、重载、删除、Windows DPAPI 凭据、写入失败回滚 |
| SSH | 密码、加密私钥、指纹首次确认、指纹变化拒绝、失败重试、断线重连、多标签隔离 |
| 终端 | 跨包 UTF-8 与 GB18030、双击复制中文路径、长文本粘贴、命令历史、光标键、Ctrl+C、备用屏幕、滚动上限 |
| SFTP | 中文路径、建目录、改名、前进后退、空文件、二进制上传下载逐字节比对、取消、同名保护 |
| 界面 | 100%、125%、150%、175% 缩放、编辑表单、局部与完整绘制像素比对、键盘消息优先级 |
| 托盘 | Explorer 注册与移除、单击事件、显示、隐藏和退出三个菜单分支 |

## v1.3.2 提示音与静音

[Windows 实测报告](validation-1.3.2.md) 记录提示音生成开销、WinMM 静音设备测试、Win32 菜单交互和升级验证。常规测试捕获事件，不向扬声器播放声音。测试窗口使用独立配置、内存剪贴板和本机回环服务。

```powershell
$env:HSHELL_UI_TEST = '1'
go tool go-winres make --arch amd64 --out native/rsrc
go test -mod=readonly -p 1 -count=1 -v -run '^TestSound' -bench '^BenchmarkSound' -benchmem ./native

# 可选。在本机音频设备上播放全零采样，并在指定目录导出可手动试听的 WAV。
$env:HSHELL_SILENT_AUDIO_TEST = '1'
$env:HSHELL_SOUND_DIR = (New-Item -ItemType Directory -Force build\sound-preview).FullName
go test -mod=readonly -p 1 -count=1 -v -run '^TestSound(Waves|SilentWinMM)$' ./native
Remove-Item Env:HSHELL_SILENT_AUDIO_TEST, Env:HSHELL_SOUND_DIR
```

手工验收时，分别在扬声器和耳机上试听传输完成、传输异常与意外断开，确认容易区分。上传和下载一个新文件，再测试多个小文件、已存在的目标、暂停、取消、断网及重连。收进托盘后再完成一次传输。勾选全部静音，退出重开，确认原有事件开关仍在、试听不可用、实际传输无声。取消静音并检查底部扬声器图标。

本次新旧版本对照使用 `tools/measure.ps1 -Baseline 4186a80a81f94087ab9a5301d6a7a75519d3fe7c -Repeat 2`，另有一轮在加入周期计数前完成。每档用同一组回环数据运行，不测物理声卡。详见[逐轮数据](measurements-v1.3.2.csv)。`tools/check-upgrade.ps1` 已增加 v1.3.0 和 v1.3.1 的更新器。

## v1.3.1 外观与绘制

[Windows 实测报告](validation-1.3.1.md) 包括默认像素、字体来源、绘制开销、并发、连接循环、异常样本和未验证项。[每轮矩阵数据](measurements-v1.3.1.csv) 中的时间单位为毫秒，内存单位为 MiB。测试进程包括回环服务器、Windows 窗口和测试驱动。

以下命令在新的 PowerShell 窗口中从仓库根目录运行。建议分开做负载、构建和竞态检测。不要把连接配置或实际服务器输出放入截图目录。

```powershell
$env:HSHELL_UI_TEST = '1'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
$env:GOMAXPROCS = '3'
$env:GOMEMLIMIT = '256MiB'
go tool go-winres make --arch amd64 --out native/rsrc
go vet -mod=readonly -p 1 ./...
go test -mod=readonly -p 1 -count=1 -timeout=180s ./...
.\tools\check-dependencies.ps1

# 仅使用程序绘制的测试窗口，覆盖原始字体、预览和三种应用后的外观
$env:HSHELL_SNAPSHOT_DIR = (New-Item -ItemType Directory -Force build\appearance).FullName
go test -p 1 -count=1 -v -run '^(TestPreview|TestAppearancePreview)$' ./native
$env:HSHELL_SNAPSHOT_DIR = ''

# 同一段 120 列 × 24 行文字。每项预热后采集 5 轮，每轮绘制 200 次
$env:HSHELL_PAINT_BENCH = '1'
foreach ($history in @('0', '1')) {
    $env:HSHELL_PAINT_HISTORY = $history
    foreach ($mode in @('', 'cached', 'dirty')) {
        $env:HSHELL_PAINT_MODE = $mode
        go test -p 1 -count=1 -v -run '^TestTerminalPaintCost$' ./native
    }
}
$env:HSHELL_PAINT_BENCH = ''

# 置 1 为舒适阅读并开启两项着色，置 0 为默认外观
$env:HSHELL_TEST_APPEARANCE = '1'
foreach ($n in @(1, 10, 30, 31, 50)) {
    $env:HSHELL_MATRIX = "$n"
    go test -v -p 1 -count=1 -timeout=4m -run '^TestWindowsMatrix$' ./native
}
$env:HSHELL_MATRIX = ''
$env:HSHELL_CYCLES = '1500'
go test -p 1 -count=1 -v -timeout=12m -run '^TestSessionChurn$' ./native
$env:HSHELL_BATCHES = '200'
go test -p 1 -count=1 -v -timeout=5m -run '^TestContinuousOutput$' ./native
$env:HSHELL_SOAK_SECONDS = '600'
go test -p 1 -count=1 -v -timeout=12m -run '^TestSoak$' ./native
```

- `TestAppearanceLegacy` 和 `TestAppearanceWindow` 验证旧配置、加密重载、预览取消、父窗口的未提交设置和重置范围。`TestBundledFontNotices` 按[来源记录](../native/assets/fonts/SOURCES.md)核对压缩包内的字体和许可。
- `TestAppearanceFontsAndDPI` 通过 Windows GDI 核对实际选用的家族和字重。`TestAppearanceResources` 和 `TestAppearanceHideRestore` 检查反复切换、隐藏和恢复后字体句柄、草稿与 SSH 状态。
- `TestColorSynchronizedFrame`、`TestVisibleMarksFollowHeldWideWrap` 和 `TestLocalColorPrecedence` 覆盖同步更新、中文换行、历史滚动、ANSI 和本地标记的优先级。`TestDraftColorKeepsNativeEditing` 核对命令栏的选择、光标、组合输入标志、右键粘贴、撤销与历史翻阅。
- 绘制测试的空模式使用原有字体且关闭新着色，`cached` 复用着色标记，`dirty` 每次重算。要对照旧版，可把相同的 `native/paintcost_windows_test.go` 放入 `f926747` 的独立测试副本，仅移除旧版不存在的 `z.prepareFonts()`、两个着色赋值和 `tab.invalidateColors()`。旧版只运行空模式。比较默认界面时用两版 `TestPreview` 的 `workspace.png` 客户区，左闭右开取 x 为 246 至 1364，y 为 43 至 549。
- `.\tools\measure.ps1 -Baseline f926747 -Repeat 1` 可按仓库常规负载设置复测新旧两版的默认外观。该脚本另设 Go 并行度和内存参数，数据应与上述 `GOMAXPROCS=3` 配置分开比较。

## v1.3.0 的验证和复测入口

本轮数据见 [v1.3.0 Windows 对照报告](validation-1.3.md) 和 [分轮实测值](measurements-v1.3.csv)。下文较早版本的结果保留作历史记录。各轮测试使用临时凭据和回环服务。关闭其他占用较大的程序有助于减少计时波动。

```powershell
# 运行当前模块的回归，再检查锁定依赖的上游用例与 CVT 差异
go vet -mod=readonly ./...
.\build.ps1 -DesktopTests -OutputDirectory build\verification
.\tools\check-dependencies.ps1

# 使用相同测试代码、独立的进程比较两个版本，日志保存在输出的 build\bench-* 下
.\tools\measure.ps1 -Repeat 3 -Churn -SoakSeconds 600

# 单独检查历史行写入、连接循环和驻留
$env:HSHELL_UI_TEST = '1'
$env:GOMAXPROCS = '4'
go test -mod=readonly -count=3 -run '^$' -bench '^BenchmarkHistory$' -benchtime=450ms ./native
$env:HSHELL_CYCLES = '1500'
go test -v -count=1 -timeout=12m -run '^TestSessionChurn$' ./native
$env:HSHELL_LARGE_DIR = '1'
go test -v -count=3 -timeout=3m -run '^TestSFTPLargeDirectoryAndFreshNavigation$' ./native
$env:HSHELL_SOAK_SECONDS = '2400'
go test -v -count=1 -timeout=45m -run '^TestSoak$' ./native

# 当前分支的旧版数据迁移复测见上方 v1.5.0 章节。
```

如需 **8 小时或 24 小时** 驻留测试，分别设置 `HSHELL_SOAK_SECONDS` 为 `28800` 或 `86400`，使用上面的 `TestSoak`，将测试超时分别改为 `-timeout=9h` 或 `-timeout=25h`。如要在新旧两版各运行一次，可用 `.\tools\measure.ps1 -SoakSeconds 28800` 或 `86400`，总时长约为两倍加上多终端测量时间。脚本不会注册计划任务，不会启动已安装的 HShell。

**控制测试峰值**　基线版本在 50 会话时可能占用超过 1 GiB 的私有提交量。请在任务管理器“性能 → 内存”中核对可用内存与提交余量，将矩阵、竞态检测和构建分开执行。若指定 `GOTMPDIR`，请对照时使用同一磁盘。仓库内临时目录宜用 `build\_tmp` 这样的下划线目录，避免 Go 在遍历包时读入编译中间文件。

单独验证新版某一档时，设置 `HSHELL_UI_TEST=1`、`HSHELL_MATRIX=31` 后执行 `go test -v -p 1 -count=1 -timeout=155s -run '^TestWindowsMatrix$' ./native`。可将 31 替换为 1、10、30 或 50。对比数据采用 `tools/measure.ps1` 中的 `GOMAXPROCS`、`GOGC` 和 `GOMEMLIMIT`。需要复测中文连续输出时，设置 `HSHELL_BATCHES=100`，仅运行 `TestContinuousOutput`。

- `TestCheckpointConcurrentCapacity` 保留 255 个断点名额，让三个任务竞争最后一项。验证正在原子改名的断点只计一次，已满时原有任务仍能推进，新任务不会覆盖已有记录。
- `TestLateSFTPReplyKeepsStderrBounded` 让已取消的管道收到迟到的应答，确认所有读写协程退出后再释放桥接名额。
- `TestCheckpointSurvivesProcessExit` 在测试临时目录内启动独立的 Go 测试进程，分别在上传和下载即将校验时退出，再启动新进程恢复。单独运行 `TestCheckpointChild` 会跳过，父测试会检查子进程退出码、实际传输字节数、文件内容与清理。
- `TestBoundedQueueAndCrossTabReservations` 固定占满执行名额，使任务停留在可检测的排队状态，验证每标签和全局限制、跨标签目录和临时文件保护、撤销待办与工作协程退出。
- `TestLongSearchAndDirectorySupersession` 使用合成目录，`TestSFTPLargeDirectoryAndFreshNavigation` 通过回环服务逐批生成 10 万条 SFTP 记录。真实服务器的读取时间还取决于 SSH 往返延迟及每次 READDIR 返回的条目数。
- `TestSessionChurn` 只对当前测试进程汇总内核句柄类型。Windows 无法提供可选类型统计时，仍以总句柄数、GDI 和 USER 计数为准。持续增长需要再与工作线程数、事件、网络连接及实际堆做交叉检查。
- 依赖复测使用 `go.sum` 锁定的原版 CVT 和 SFTP 测试源，运行前先比对模块校验值。首次运行可能需要下载模块。发布包不包含上游测试和演示代码。

## v1.2.1 新增验证

- 用隐藏的原生测试窗口向自身发送 `WM_GETICON`。修复前 5 档 DPI 下的 15 组大小图标请求都返回空值。修复后在 100%、125%、150%、175%、200% 下，三种请求均返回对应尺寸。另用 `ExtractIconExW` 分别读取发布程序的第一个图标和快捷方式指定的资源 3，核对 16、32 像素图标的颜色与形状。不同 Windows 版本及其图标缓存可能影响任务管理器实际显示。
- 在 9 档缩放之间切换 900 次，预热后按尺寸复用 14 个图标，GDI 对象数保持 66。校验窗口销毁后缓存释放。测试长达 10 位的 PID、复制操作、系统任务管理器路径及托盘提示内容。
- 逐个使用 Git 标签 v1.1.0、v1.1.1、v1.2.0 的更新器源码，测试时只将起始版本号改为对应标签。三者均在临时目录直接校验、安装签名版 v1.2.1 并清理备份。另验证旧连接、凭据、主机指纹和偏好设置迁移。
- 用临时签名包模拟 5 组跨度和两条下载路径，含 `1.9.9 → 1.10.0` 和 `1.1.0 → 12.34.56`。后者仅为测试数据。验证检查时不取 EXE、确认后只取一个包、重命名的程序原位更新、同版本不更新及不降级。

## v1.2.0 新增验证

- 自动检查、“关于”和“帮助”均走相同的版本查询。验证普通下载地址与 GitHub API 备用通道。连续检查三次都不获取 EXE、不创建临时包。覆盖暂不更新、关闭、回车、Esc、重复点击、过期确认和重新检查。只下载确认过的版本，重启须另行同意。
- 在原生窗口验证右键菜单和子菜单、空白处的操作、切换选择后的保护、文件名中的数字、大小与修改时间的升降序、目录置顶、筛选和复制快捷键。
- 临时服务器模拟权限位的修改与回读。验证三位八进制输入与勾选同步、非法权限拦截、中文配置编辑、保存后重新打开、同大小内容冲突及临时文件清理。覆盖 UTF-8、BOM、GB18030、LF、CRLF、大文件与二进制只读预览。
- 将含中文名、隐藏文件和空目录的测试目录打包为 ZIP，逐一核对内容。验证取消、失败时保留原有本地文件，非空目录删除失败。传输中锁定源路径、目标路径和相关父目录，避免并发改名。

一次短时测试中，反复创建和销毁 300 个原生菜单、打开并关闭 30 次预览，回收后 Go 堆用量前后均为 4.94 MiB，工作集从 31.84 变为 32.61 MiB，GDI 对象均为 44。另一次 120 秒回环测试中，第 60、90、120 秒的进程句柄数分别为 244、244、244。这些读数来自测试进程，不能代表所有机器或长时间运行的结果。

## v1.1.1 新增验证

- 在临时 SSH 服务器中删除中文文件，校验目录、链接、异常路径、文件大小或修改时间发生变化、正在传输等情况不会执行删除。单独检查 SFTP 删除目录请求被拦截。
- 从文件列表按 Delete 或点击工具栏，在弹窗中核对服务器和路径。测试回车、Esc、取消、选项改变、明确删除、自动刷新和 SSH 会话保留。终端、筛选框和命令输入栏里的 Delete 不会触发文件删除。
- 使用上一版的版本号模拟启动检查，验证更新说明与下载签名。全程使用临时目标文件。

## v1.1.0 新增验证

以下数据来自 Windows x64 的本地回环测试。工作集是测量时驻留在物理内存中的部分，提交内存是 Windows 为进程承诺的虚拟内存，两者的意义不同。实际占用会随窗口、输入法、系统组件、连接数和输出量变化。

- 检查旧版连接列表、主机指纹、最近使用时间、密码和偏好设置的加密迁移。验证 JSON 外层没有测试主机、用户名或口令，损坏与只读场景保留原文件。
- 用程序自己的不可见窗口和测试剪贴板，验证拖选即复制、选区优先粘贴、复制后日志滚动、中文路径双击、三击整行、按词扩选、矩形选择、点击行号复制、将选区放入命令栏。分别用 UTF-8 和 GB18030、120 和 121 列终端回显 32,000 个汉字，逐字节比较。
- 验证本屏实时搜索不滚动、当前项和其余匹配分别着色、忽略大小写、模糊匹配、中文宽字符位置、自动换行与硬换行、F3 前后定位。持续输出时的键盘优先级、合并唤醒、边缘拖选和实时搜索连续通过 3 轮。
- 验证悬停菜单、断开后保留标签、批量重连、逐个询问未保存的密码、原生菜单及弹窗状态。连接页面打开“关于”不会发送网络请求。已连接时下载完成不会自动退出。
- 每个启动进程只做一次版本探测。验证只读取清单、签名日志防篡改、离线运行、摘要提示、顶部入口、明细翻页、历史日志和点击返回。验证空闲、连接中、收进托盘和其他表单打开时均不自动重启。测试“稍后”保留会话，只有明确选择“现在重启”才发起重启。
- 托盘测试模拟残留注册、500 次重复任务栏通知、任务栏重建及重复清理。在 Windows 上额外使用隐藏图标验证注册、单击事件与注销。常规桌面测试不会创建真实托盘图标，隐藏图标集成测试可加 `-TrayTests`。
- 对照同一绘制源码检查 ICO 中 16 组独立图像。当前版本设置 `HSHELL_PAYLOAD_DIR` 后还会检查这些图像是否都已链接至实际 EXE。
- 使用临时 Ed25519 测试密钥验证签名错误、版本降级、包体篡改、内容过大、下载截断、取消、安装前二次修改、并发更新、目录中已有备份和文件被占用。用正在运行的临时测试进程验证原路径替换和旧版备份。测试不会启动合成的更新文件。

### 资源与消息队列

- 在同一进程内运行不可见测试窗口和回环 SSH 服务，持续 15 分钟，共 180 次监控采样。3 次模拟收进托盘时暂停采样。第 5 分钟和第 15 分钟的 GDI 对象均为 35，协程均为 40，句柄均为 249，工作集分别为 29.04 和 29.55 MiB。
- 测试进程连续开关 180 次会话，并另外接收 262,144 行中文输出，检查滚动缓冲上限和末尾标记。输出测试预热后的 Go 堆为 16.74 MiB，结束时为 16.69 MiB。
- 独立 EXE 测试另行暴露出窗口队列中最后一个采样结果可能未被处理的问题。已改为等待 Windows 事件和窗口消息，始终处理尚未消费的回调。测试会模拟通知合并，确保最后一个回调仍能运行。独立测试包只隔离窗口类名和单实例互斥量，测试配置目录与回环 SSH 服务均独立于用户环境。
- 修正后单会话运行 48 秒，实际收到 12 次采样，累计进程 CPU 时间约 109 毫秒，结束时工作集 68.16 MiB，提交内存 98.31 MiB。保持连接并收进托盘 10 秒后工作集 61.29 MiB，没有新增采样，未测到新增 CPU 时间，中文输入仍有回显。

以上是有限时长的测量。不同 Windows 环境和服务器可能有差异。

## v1.0.0 历史压力测试

工作集包含当前驻留在物理内存中的代码与共享组件。私有提交量表示进程申请的私有提交内存，Go 堆只统计 Go 管理的分配。几项指标的统计范围不同，不能相加。CPU 时间是进程在测试时段累计使用处理器的时间。

### 发布程序

独立启动发布的 `HShell.exe`（7,505,920 字节），使用默认运行时参数，单独读取这个进程的资源计数。测试窗口隐藏，连接测试在每次监控更新后触发实际绘制。本机 SSH 测试服务器位于另一个进程。各场景均单独扣除启动预热时间。

| 场景 | 观察时长 | 新增监控采样 | 累计 CPU 时间 | 结束时工作集 | 结束时私有提交 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 空白配置，直接收进托盘 | 135 秒 | 0 | 未测到增长 | 19.25 MiB | 52.02 MiB |
| 一条 SSH 连接，监控开启 | 300 秒 | 75 | 546.875 毫秒 | 81.27 MiB | 101.16 MiB |
| 保持这条连接，收进托盘 | 10 秒 | 0 | 未测到增长 | 74.34 MiB | 94.22 MiB |

空白配置下，主窗口、托盘和消息队列在一次启动中约 1.30 秒就绪。空闲时 GDI 对象 9 个、USER 对象 7 个、句柄 208 个。Windows 的 `GetProcessTimes` 计时有精度限制，“未测到增长”不能解释为绝对零消耗。

单连接测试从“最近使用”打开测试记录，密码通过当前 Windows 用户的 DPAPI 加密保存。客户区为 1364 × 821，缩放 100%，采样间隔 4 秒，终端处于空闲状态。预热后工作集为 79.79 MiB，之后每分钟依次为 80.23、81.24、81.48、81.16 和 81.27 MiB。五次测量中 GDI 对象均为 131 个，句柄从预热后的 544 个变化至 562 个。同一轮测试中额外查询 Windows 性能计数器时，工作集 80.58 MiB，其中专用工作集为 46.51 MiB。收进托盘后再次输入中文，测试服务器仍能收到。测试结束后服务器主动断开，程序正常退出。

### 组件压力测试

以下测试把客户端、回环服务和 Go 测试运行时放在同一进程中。会话开关和持续输出测试在记录 Go 堆前显式运行垃圾回收。500 次开关、百万行输出和 20 分钟驻留测试运行在 `GOMAXPROCS=2`、`GOMEMLIMIT=128MiB` 的测试进程中。

- 在不可见原生测试窗口中保持**单会话驻留 20 分钟**。运行 Windows 消息循环，按默认 4 秒间隔采样，模拟 4 次收进托盘，每次暂停 1 分钟。共完成 240 次采样。第 5 分钟至第 20 分钟，恢复可见状态后的 GDI 对象数均为 134，后台协程数为 40。第 20 分钟工作集 69.40 MiB，进程累计 CPU 时间 2.33 秒。这里包含同进程的测试 SSH 服务。
- 连续完成 **500 次会话开关**，每轮连接 SSH、读取目录、监控采样、打开设置和连接管理、发送中文输入，并轮换正常关闭、服务器断线、远程 EOF 和标签切换。预热后工作集 77.15 MiB，结束时 77.30 MiB。两次记录均为 100 个 GDI 对象和 3 个 Go 协程。
- 使用默认运行时参数（本机 `GOMAXPROCS=12`）完成 **1,000 次会话开关**，逐次核对命令栏文本、服务器收到的字节和终端回显。第 5 次关闭后单独等待 2.5 秒，观察 Windows 初始化。第 50 次预热结束时工作集 81.84 MiB，Go 堆 0.85 MiB。全部完成后工作集 86.06 MiB，Go 堆 0.93 MiB，剩余会话 0。预热后及结束时均为 135 个 GDI 对象、72 个 USER 对象和 3 个 Go 协程。第 250 至第 1,000 次的每 50 次采样中句柄数均为 614。
- 连续接收 **1,048,576 行中文输出**，每批 4,096 行，共 256 批，定期隐藏和恢复窗口。每批验证末尾标记、可见文本和 1,000 行滚动上限。预热后 Go 堆 16.68 MiB，结束时 16.69 MiB。结束时测试进程工作集 94.95 MiB。
- 分别使用 UTF-8 和 GB18030 登录，在 120 列、121 列终端测试**粘贴 32,000 个汉字**。回显跨越多个 32 KiB 输入缓冲区和屏幕滚动区域。将屏幕与回滚文本拼接后，与原文的 96,003 个 UTF-8 字节逐字节核对。四组组合均在竞态检测下重复通过 3 次。
- 在 1364 × 821 客户区对比整窗绘制和**终端局部重绘**。每轮绘制相同内容 50 次，两轮完整绘制耗时 274 和 295 毫秒，单独刷新终端区耗时 63 和 64 毫秒。另对中文、彩色滚动日志和备用屏幕进行了像素比对。

实际占用还与终端列宽、回滚行数、字体、Windows 输入法和打开的标签数有关。短期压力测试无法排除所有长期问题，也没有覆盖每一种远端发行版、SSH 服务、交互式程序和真实广域网链路。

## 复现

首次运行公开更新集成测试前需要允许访问 GitHub。测试会按当前版本和较早版本各检查一次，将通过签名校验的更新下载到临时目录，关闭临时文件后保留原文件。

```powershell
$env:HSHELL_VERIFY_RELEASE = '1.2.0'
go test -count=1 -run TestPublicRelease -v ./internal/update
Remove-Item Env:HSHELL_VERIFY_RELEASE
```

该命令适用于 v1.2.0 仍为最新版本时，后续请替换为实际最新版本号。

在仓库根目录打开 PowerShell。基本构建和界面测试可使用下列命令。

```powershell
.\build.ps1 -DesktopTests
go vet ./...
go mod verify
```

按需运行压力测试。每个命令独立执行。窗口测试在不可见的测试窗口中调用本程序的处理函数，剪贴板由测试替身提供。

```powershell
$env:HSHELL_UI_TEST = '1'
go test -count=3 -v -run TestLongChinesePaste ./native

$env:HSHELL_CYCLES = '1000'
go test -count=1 -v -run TestIdleResourceBaseline ./native
$env:HSHELL_BATCHES = '256'
go test -count=1 -timeout 20m -v -run 'TestSessionChurn|TestContinuousOutput' ./native

$env:HSHELL_SOAK_SECONDS = '1200'
go test -count=1 -timeout 23m -v -run TestSoak ./native

$env:HSHELL_SNAPSHOT_DIR = Join-Path (Get-Location) 'output/native'
go test -count=1 -v -run TestPreview ./native
```

打包测试会启动指定的 EXE，使用独立临时目录，并在结束时发送正常的关闭消息。请先退出其他 HShell 实例。空闲测试和连接测试分别运行。连接测试用临时加密凭据加载最近记录，连至独立的本机 SSH 测试服务。它会在采样后重绘工作区，并在收进托盘后检查采样次数和 SSH 输入。

```powershell
$env:HSHELL_TEST_EXE = (Resolve-Path 'build\obj\app\HShell.exe').Path
$env:HSHELL_IDLE_SECONDS = '140'
go test -count=1 -timeout 5m -v -run '^TestPackaged$' ./native

$env:HSHELL_UI_TEST = '1'
$env:HSHELL_CONNECTED_SECONDS = '300'
$env:HSHELL_IDLE_SECONDS = '5'
go test -count=1 -timeout 7m -v -run '^TestPackagedSession$' ./native
```

如已安装支持 Go 竞态检测的 C 编译器，可单独运行 `go test -race -p 1 -count=2 ./...`。本机的 Windows 工具链使用下面的方式链接 `synchronization`。常规发布包禁用 CGO。

```powershell
$env:HSHELL_UI_TEST = '1'
$env:HSHELL_TRAY_TEST = '1'
go test -race -ldflags='-linkmode=external -extldflags=-lsynchronization' -p 1 -count=2 ./...
```

## 更新美术资源

仓库已提供预生成的 PNG 与多尺寸 ICO。只有改动图标或启动页插图时才需要重新生成。应用图标的源文件是 `internal/brand/mark.go`，在项目根目录用 `go run tools/art/appicon.go` 生成发布资源。可选的矢量资源生成脚本在项目根目录执行。

```powershell
npm.cmd ci --prefix tools/art --no-fund --no-audit
node tools/art/render.mjs
```
