# HShell 验证记录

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

## 压力测试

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
$env:HSHELL_TEST_EXE = (Resolve-Path 'build/bin/HShell.exe').Path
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

仓库已提供预生成的 PNG。只有改动图标或启动页插图时才需要重新生成。应用图标使用 `go run tools/art/appicon.go` 生成。可选的矢量资源生成脚本在项目根目录执行。

```powershell
npm.cmd ci --prefix tools/art --no-fund --no-audit
node tools/art/render.mjs
```
