# HShell Linux 桌面版

适用于 x86_64 Linux 图形桌面。界面使用 GTK 3、VTE 和系统 Python 3，SSH、主机指纹、监控及 SFTP 与 Windows 客户端共用 Go 核心。无需安装 Wine、Node.js 或 Go。

## 安装

Debian 12、Ubuntu 22.04 或更高版本可在下载目录执行以下命令，随后从应用菜单打开 HShell，或运行 `hshell`。

```sh
sudo apt install ./HShell-linux-amd64.deb
```

要使用通用压缩包，先安装发行版提供的 Python 3.9+、PyGObject、GTK 3、VTE 2.91（0.68+）、librsvg 和中文字体。在 Debian 系统中可以运行以下命令。

```sh
sudo apt install python3-gi gir1.2-gtk-3.0 gir1.2-vte-2.91 librsvg2-common fonts-noto-cjk
tar -xzf HShell-linux-amd64.tar.gz
./HShell/hshell
```

请以普通桌面用户身份启动。安装版和解压版共用本机配置。更新时先退出客户端，再安装新的 deb 或将压缩包解到新目录。Linux 暂不通过应用内更新，可在「关于与诊断」打开发布页。

## 使用

- 在起始页输入 `user@host:port`，或新建连接。支持密码、交互式认证、私钥文件和本机 `SSH_AUTH_SOCK`。设置跳板时先保存跳板连接。首次连接和指纹变化时，请核对指纹。
- 在连接管理的“我的连接”旁点 **新建分组**，可勾选多条已有连接或先创建空组。选择一个分组后，点旁边的 **管理分组** 可改名、调整成员或删除该组。每条连接可选一个已有分组，默认未分组。删除分组会保留所有连接并将组内成员移回“未分组”。
- 用 Ctrl+Shift+N 新建连接，Ctrl+Shift+T 复制会话，Ctrl+Shift+W 关闭标签，Ctrl+Shift+C 和 Ctrl+Shift+V 复制与粘贴。用 Ctrl 加加号、减号或 0 调整字号。默认空闲 30 分钟会断开会话，可在工具栏选择「自定义分钟数」设置 1–10080 分钟，也可选择「不自动断开」。
- 点「监控」查看当前 Linux 主机。在「监控范围」选择「仅当前终端」（默认）或「所有已连接终端」。选择后会自动保存。选择全部时，后台会话也会独立采样，最多同时采集 4 个，面板仍显示当前终端。
- 监控面板可见时，连接就绪后立即采样，约 0.5 秒后再采一次计算速率，之后每 4 秒按需采样。监控使用远端已有的系统命令，隐藏面板时暂停采集。点监控标题栏的独立窗口图标分离，关闭独立窗口后收回。文件面板也支持分离。
- 双击目录进入，双击普通文件预览或编辑。文件面板可新建、上传、下载、改名、修改权限和删除普通文件或空目录。文件夹中断后需重新传输。单文件任务可在「传输列表」继续或清理断点。
- 若保存途中 SSH 核心停止，编辑器会保留文本供复制。请先复制内容再关闭窗口，重新连接后核对远程文件的实际内容。
- Linux 首版没有 Windows 托盘、自启向导、音效、终端录制或完整外观设置。请勿把 Windows 的 data 目录复制到 Linux 配置目录。

## 本机数据

连接与断点保存在 `$XDG_CONFIG_HOME/hshell`（默认 `~/.config/hshell`）。密码与私钥口令默认不记住。配置使用 AES-GCM 加密，随机密钥保存在 `$XDG_DATA_HOME/hshell/profile.key`（默认 `~/.local/share/hshell/profile.key`）。目录只允许所属用户访问。能同时读取密钥与密文的进程可解密内容，请分别妥善备份。卸载软件不会移除这些个人文件。

「关于与诊断」可打开本地日志目录，默认为 `~/.local/state/hshell/crashes`，支持 `XDG_STATE_HOME`。正常退出会移除临时报告。异常退出可留下本机进程信息、Go 错误或 Python 堆栈。报告不会自动上传，分享前请检查敏感信息。

## 从源码构建

在 Linux x86_64 上安装仓库指定的 Go、上述运行依赖及 dpkg、desktop-file-utils、Xvfb、xauth、dbus-run-session。于源码根目录运行 `bash linux/build.sh` 和 `bash linux/test.sh`，产物位于 `build/linux`。图形测试只使用模拟的回环 SSH 服务器与测试目录。
