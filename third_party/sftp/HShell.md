HShell 使用 github.com/pkg/sftp v1.13.13 的生产源码（保留原 LICENSE）。
client.go 增加 VisitDirContext，与原 API 共享 READDIR 数据包解码和句柄关闭逻辑。OpenFileMode 可以在初次创建临时文件的请求中指定权限。
MkdirMode 在创建文件夹的同一个请求中指定权限，packet.go 为 MKDIR 写入权限属性。RemoveFileOnly 仅发送 REMOVE，清理文件夹传输的临时文件时不会回退到删除目录。
conn.go 在请求入队和收到应答时通知可选的本地管道接口，空闲时关闭超时计时，避免大文件校验时误断开。
request-server.go 将 Windows 保留的孤立双分隔符按 SFTP 根目录处理，覆盖上游 TestCleanPath 用例。此处仅本地集成测试服务器使用。
回调按条接收原始名称，调用方负责拒绝目录分隔符和不可显示的名称。升级时重新核对该补丁与上游测试。
