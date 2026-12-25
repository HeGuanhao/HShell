[CmdletBinding()]
param([switch]$SkipTests, [switch]$DesktopTests, [switch]$TrayTests, [switch]$SignUpdate,
    [ValidateNotNullOrEmpty()][string]$OutputDirectory = 'build/bin')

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

    $dir = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
    $exe = Join-Path $dir 'HShell.exe'
    go build -p 1 -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -H=windowsgui' -o $exe ./native
    if ($LASTEXITCODE -ne 0) { throw 'Failed to build HShell' }
    if ($SignUpdate) {
        $version = (Get-Item -LiteralPath $exe).VersionInfo.ProductVersion
        $version = ([version]$version).ToString(3)
        go run -mod=readonly ./tools/release -dir $dir -version $version
        if ($LASTEXITCODE -ne 0) { throw 'HShell update signing failed' }
    }
    $artifact = Get-Item -LiteralPath $exe
    $hash = (Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash
    Write-Output "HShell $($artifact.VersionInfo.ProductVersion) ($($artifact.Length) bytes)"
    Write-Output $artifact.FullName
    Write-Output "SHA256 $hash"
} finally {
    $env:GOMAXPROCS = $oldParallel
    $env:GOARCH = $oldArch
    $env:CGO_ENABLED = $oldCGO
    $env:HSHELL_UI_TEST = $oldUI
    $env:HSHELL_TRAY_TEST = $oldTray
    Pop-Location
}
