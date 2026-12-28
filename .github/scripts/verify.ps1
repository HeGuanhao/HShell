$ErrorActionPreference = 'Stop'
$env:HSHELL_RELEASE_DIR = (Resolve-Path 'build/release').Path
go test -mod=readonly -count=1 -v -run '^TestPublisherArtifacts$' ./internal/update
if ($LASTEXITCODE) { throw 'Client signature or download verification failed' }
$manifest = Get-Content -Raw -Encoding utf8 build/release/msi-update.json | ConvertFrom-Json
$version = $manifest.version
$msi = (Resolve-Path 'build/release/HShell-x64.msi').Path
$installer = New-Object -ComObject WindowsInstaller.Installer
$db = $installer.OpenDatabase($msi,0)
$view = $db.OpenView("SELECT Value FROM Property WHERE Property = 'ProductVersion'")
[void]$view.Execute()
$actual = $view.Fetch().StringData(1)
[void]$view.Close()
if ($actual -cne $version) { throw 'The MSI and signed version differ' }
$marker = (Get-Content -Raw -Encoding utf8 build/release/msi-marker.txt).Trim()
$lines = @(
    "**[下载 HShell v$version · Windows x64 安装包](https://github.com/HeGuanhao/HShell/releases/download/v$version/HShell-x64.msi)**"
    ''
    '**v1.4.0 及以上安装版**可从「帮助 → 关于 HShell」检查更新。确认下载后再决定何时安装。请先保存工作并从托盘退出。覆盖安装保留连接和设置，**请勿先卸载**。'
    ''
    '**v1.3.2 及更早的独立 EXE** 需要手动安装一次。请先退出旧版，安装后按提示导入连接，确认无误再整理旧文件。'
    ''
    "## v$version 更新内容"
    ''
    foreach ($item in $manifest.changes) { '- ' + $item.Replace('｜',' · ') }
    ''
    '监控按需采集，不保存历史。文件夹中断后需重新传输，单文件仍支持断点续传。SSH 指纹与本地凭据保护保持不变。'
    ''
    "SHA-256    $($manifest.sha256)"
    ''
    '[中文使用说明](https://github.com/HeGuanhao/HShell#readme) · [版本日志](https://github.com/HeGuanhao/HShell/blob/main/internal/update/CHANGELOG.md)'
    ''
    $marker
)
[IO.File]::WriteAllLines((Join-Path $env:RUNNER_TEMP 'notes.md'), [string[]]$lines, [Text.UTF8Encoding]::new($false))
"HShell v$version · Windows x64 · $($manifest.size) bytes · SHA-256 $($manifest.sha256)" >> $env:GITHUB_STEP_SUMMARY
