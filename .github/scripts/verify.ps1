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
$linux = @{}
if (Test-Path -LiteralPath 'build/linux' -PathType Container) {
    if ((Get-Content -Raw build/linux/version.txt).Trim() -cne $version) { throw 'Linux version differs from the MSI' }
    $hashes = @(Get-Content -LiteralPath build/linux/SHA256SUMS.txt)
    if ($hashes.Count -ne 2) { throw 'Expected exactly two Linux checksums' }
    foreach ($name in 'HShell-linux-amd64.deb','HShell-linux-amd64.tar.gz') {
        $file = Get-Item -LiteralPath "build/linux/$name"
        $hash = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($file.Length -le 0 -or $hashes -cnotcontains "$hash  $name") { throw "Linux digest mismatch for $name" }
        $linux[$name] = $hash
    }
}
$lines = @(
    "**[下载 HShell v$version · Windows x64 安装包](https://github.com/HeGuanhao/HShell/releases/download/v$version/HShell-x64.msi)**"
    if ($linux.Count) {
        ''
        "**Linux x86_64**　[Debian / Ubuntu 安装包](https://github.com/HeGuanhao/HShell/releases/download/v$version/HShell-linux-amd64.deb)　·　[通用压缩包](https://github.com/HeGuanhao/HShell/releases/download/v$version/HShell-linux-amd64.tar.gz)　·　[依赖与使用说明](https://github.com/HeGuanhao/HShell/blob/v$version/linux/README.md)"
        ''
        'Linux 版使用系统 GTK 3、VTE 和 Python 3。Debian / Ubuntu 可运行 `sudo apt install ./HShell-linux-amd64.deb`。请使用普通桌面账户启动。'
    }
    ''
    '**Windows v1.4.0 及以上安装版**可从「帮助 → 检查更新」升级。请先保存工作并等待传输完成。覆盖安装保留连接和设置，**请勿先卸载**。'
    ''
    '**v1.3.2 及更早的独立 EXE** 需要手动安装一次。请先退出旧版，安装后按提示导入连接，确认无误再整理旧文件。'
    ''
    "## v$version 更新内容"
    ''
    foreach ($item in $manifest.changes) { '- ' + $item.Replace('｜',' · ') }
    ''
    '监控按需采集，不保存历史。文件夹中断后需重新传输，单文件仍支持断点续传。SSH 指纹与本地凭据保护保持不变。'
    ''
    '## SHA-256'
    ''
    "- HShell-x64.msi    $($manifest.sha256)"
    foreach ($file in ($linux.Keys | Sort-Object)) { "- $file    $($linux[$file])" }
    ''
    '[中文使用说明](https://github.com/HeGuanhao/HShell#readme) · [版本日志](https://github.com/HeGuanhao/HShell/blob/main/internal/update/CHANGELOG.md)'
    ''
    $marker
)
[IO.File]::WriteAllLines((Join-Path $env:RUNNER_TEMP 'notes.md'), [string[]]$lines, [Text.UTF8Encoding]::new($false))
"HShell v$version · Windows x64 · $($manifest.size) bytes · SHA-256 $($manifest.sha256)" >> $env:GITHUB_STEP_SUMMARY
