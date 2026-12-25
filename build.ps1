[CmdletBinding()]
param([switch]$SkipTests, [switch]$DesktopTests, [switch]$TrayTests, [switch]$SignUpdate)

$ErrorActionPreference = 'Stop'
$oldParallel = $env:GOMAXPROCS
$oldArch = $env:GOARCH
$oldCGO = $env:CGO_ENABLED
$oldUI = $env:HSHELL_UI_TEST
$oldTray = $env:HSHELL_TRAY_TEST
Push-Location $PSScriptRoot
try {
    $env:GOMAXPROCS = '2'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    go tool go-winres make --arch amd64 --out native/rsrc
    if ($LASTEXITCODE -ne 0) { throw 'Failed to build the Windows icon or manifest' }

    if (-not $SkipTests) {
        if ($DesktopTests) {
            $env:HSHELL_UI_TEST = '1'
        }
        if ($TrayTests) {
            $env:HSHELL_TRAY_TEST = '1'
        }
        go test -p 1 -mod=readonly -count=1 ./...
        if ($LASTEXITCODE -ne 0) { throw 'HShell tests failed' }
    }

    New-Item -ItemType Directory -Path build/bin -Force | Out-Null
    go build -p 1 -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -H=windowsgui' -o build/bin/HShell.exe ./native
    if ($LASTEXITCODE -ne 0) { throw 'Failed to build HShell' }
    if ($SignUpdate) {
        $version = (Get-Item -LiteralPath build/bin/HShell.exe).VersionInfo.ProductVersion
        $version = ([version]$version).ToString(3)
        go run -mod=readonly ./tools/release -version $version
        if ($LASTEXITCODE -ne 0) { throw 'HShell update signing failed' }
    }
    Get-Item -LiteralPath build/bin/HShell.exe | Select-Object FullName, Length
    Get-FileHash -LiteralPath build/bin/HShell.exe -Algorithm SHA256
} finally {
    $env:GOMAXPROCS = $oldParallel
    $env:GOARCH = $oldArch
    $env:CGO_ENABLED = $oldCGO
    $env:HSHELL_UI_TEST = $oldUI
    $env:HSHELL_TRAY_TEST = $oldTray
    Pop-Location
}
