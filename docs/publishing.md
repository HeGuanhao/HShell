# 发布 HShell

## 用 GitHub 发布

日常发布可在任意电脑用仓库所有者账号操作，无需本机保存私钥或安装编译工具。适用于受保护的 `main`，不会因推送、标签或 PR 自动触发。

1. 核对 `native/window_windows.go`、`winres/winres.json` 和 [版本日志](../internal/update/CHANGELOG.md) 顶部的版本号，测试并合入 main。
2. 打开 [Actions → HShell 正式版](https://github.com/HeGuanhao/HShell/actions/workflows/release.yml)，选择 **Run workflow** 和 **main**。首次运行将编号留空。Windows 任务构建 MSI，测试安装、升级和卸载。Linux 任务构建 deb 和 tar.gz，在 Ubuntu 上安装，并在虚拟显示器中验证原生图形客户端。两个任务都通过后，独立的签发任务才会签署 Windows 更新清单并由客户端验证。预演不建标签也不发布。
3. 检查预演结果，记下摘要中的运行 ID。重新选 **Run workflow** 和 **main**，填入该 ID。发布任务只接受相同提交、由所有者成功预演且仍有效的原包。复验签名后上传草稿，对照 GitHub 的文件名、字节数、SHA-256 和清单，最后发布并检查 latest。预演包保留 5 天。若 main 已变化或过期，请重新预演。
4. 从已安装的版本检查更新，核对版本与改动。只有选择下载后才会获取 MSI。正常发布无需变更密钥，也无需用户先卸载。

在开发分支上手动触发同一工作流且不填编号时，仅运行无签名权限的 Linux 验证。开发分支的运行编号不能用于正式发布。Linux 包的 SHA-256 随发布说明提供，Windows 客户端的签名清单只覆盖 MSI 和同版更新说明。

签名任务使用仅限 main 的环境 `hshell-release-v2`。其中 `HSHELL_MSI_BACKUP_B64` 保存加密 OpenSSH 备份的标准 Base64，`HSHELL_MSI_PASSPHRASE` 保存独立口令。两项都只提供给签发步骤。构建步骤没有签名机密，发布步骤没有私钥。更改 main 的代码可能影响后续签发，必须审查工作流、签发工具和依赖。请保护 GitHub 账户与环境管理权限，另存离线加密备份。

如某次升级确实不能从过低版本直接安装，在签名日志的概览之后单独列一行 `- 兼容｜自动更新最低版本 v1.5.0`，将版本改为需要的下限。支持此规则的客户端从 v1.5.0 起会验证签名并在低于下限时显示 HS6005，停止自动下载。不要对常规升级设置门槛。早于该机制的客户端不能远程改变提示文本，需在发布页另写操作说明。

## 离线签发与换机恢复

已有客户端会用内置公钥验证更新。**换机请使用原发布密钥的加密备份，不要运行 `-init`。** 随机生成的新密钥无法给已安装的版本签发更新。GitHub 仓库的发布权限需另行配置。

按 [Windows 构建说明](../README.md#开发者构建) 准备工具，在仓库根目录打开 PowerShell。以下路径仅作示例。已有备份可直接从第二步开始。

## 1. 在已配置的电脑上导出一次

将备份保存在仓库、程序安装目录和发布目录以外。目标文件夹应已存在。

```powershell
go run -mod=readonly ./tools/release -export-key 'D:\Private\HShell-MSI.hshellkey'
```

按提示输入并重复一条至少 16 个字符的独立口令。输入时不回显。工具使用[加密的 OpenSSH 私钥格式](https://pkg.go.dev/golang.org/x/crypto/ssh#MarshalPrivateKeyWithPassphrase)，导出前会核对公钥并回读验证。操作保留原有的 Windows 密钥，也不会覆盖同名备份。

**分开保管备份和口令。** 建议通过独立渠道转移，口令存入密码管理器。拿到两者的人可以签发更新。请勿把它们提交到 Git、上传到 Release、粘贴到聊天或放进命令行。普通用户的连接、登录私钥和应用配置与发布密钥无关。

## 2. 在新电脑上选择一种方式

### 经常使用的电脑

复制 `.hshellkey` 文件，运行一次导入命令并输入口令。

```powershell
go run -mod=readonly ./tools/release -import-key 'D:\Private\HShell-MSI.hshellkey'
```

核对成功后，工具用新电脑当前账户的 [Windows DPAPI](https://learn.microsoft.com/zh-cn/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) 保存一份本地副本。重复导入同一密钥不会改写文件。存在其他或不可读取的本地密钥时，导入会停止并保留原文件。以后照常构建即可。

```powershell
.\build.ps1 -DesktopTests -SignUpdate
```

### 只用一次的受信任电脑

在构建时指定备份并按提示输入口令。此方式不需要导入，不读取或保存本机发布密钥。文件错误、口令错误或公钥不匹配时会停止，不会自动改用其他密钥。

```powershell
.\build.ps1 -DesktopTests -SignUpdate -ReleaseKey 'D:\Private\HShell-MSI.hshellkey'
```

只需构建本地测试包时，运行 `.\build.ps1 -DesktopTests` 即可，无需任何发布密钥。

在受信任的自动化环境中，直接运行 `./tools/release` 时可将 `-passphrase-stdin` 与 `-key`、`-export-key` 或 `-import-key` 中的一项配合使用。通过密码管理器将单行口令写入标准输入，避免命令回显和日志记录。交互式使用时无需这个选项。

## 3. 校验并发布

1. 正式构建前，同步修改 `native/window_windows.go`、`winres/winres.json` 和 [版本日志](../internal/update/CHANGELOG.md)。确保构建和签名命令成功，发布的提交与安装包相符。
2. 在下方命令中指定实际输出目录，验证清单、校验值和安装包。验证失败时停止发布。
3. 从同一提交按 [Linux 构建说明](../linux/README.md#从源码构建)生成并验证两个 Linux 包。在仓库创建对应版本的 Release，上传 `HShell-x64.msi`、`HShell-linux-amd64.deb` 和 `HShell-linux-amd64.tar.gz`。核对三个文件的 SHA-256，把 `msi-marker.txt` 中的完整 HTML 注释附在发布说明末尾。保留注释里的签名数据，供旧版客户端检查更新。

```powershell
$env:HSHELL_RELEASE_DIR = (Resolve-Path 'build\release').Path
go test -mod=readonly -count=1 -run '^TestPublisherArtifacts$' -v ./internal/update
Remove-Item Env:HSHELL_RELEASE_DIR
```

发布工具签的是 HShell 应用内更新清单，不需要 Windows Authenticode 证书。原 Windows 账户中的 `.dpapi` 文件不能单独用来换机。若丢失备份或忘记口令，请趁仍有已配置的电脑时重新导出。独立分支应建立自己的更新渠道和密钥对。
