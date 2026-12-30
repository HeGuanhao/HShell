[CmdletBinding()]
param([switch]$SkipTests, [switch]$DesktopTests, [switch]$TrayTests, [switch]$SignUpdate,
    [ValidateNotNullOrEmpty()][string]$OutputDirectory = 'build/release',
    [ValidateNotNullOrEmpty()][string]$ReleaseKey)

$ErrorActionPreference = 'Stop'
$signArgs = @()
if ($PSBoundParameters.ContainsKey('ReleaseKey')) {
    if (!$SignUpdate) { throw '-ReleaseKey requires -SignUpdate' }
    $keyFile = Get-Item -LiteralPath $ReleaseKey
    if ($keyFile -isnot [IO.FileInfo]) { throw '-ReleaseKey requires a file' }
    $signArgs = @('-key', $keyFile.FullName)
}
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
        # Build output may contain standalone demos, even after cleaning build/go.mod.
        go test -p 1 -mod=readonly -count=1 ./internal/... ./native/... ./tools/...
        if ($LASTEXITCODE -ne 0) { throw 'HShell tests failed' }
    }

    $dir = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
    $payload = (New-Item -ItemType Directory -Path 'build/obj/app' -Force).FullName
    $exe = Join-Path $payload 'HShell.exe'
    go build -p 1 -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -H=windowsgui' -o $exe ./native
    if ($LASTEXITCODE -ne 0) { throw 'Failed to build HShell' }
    $version = ([version](Get-Item -LiteralPath $exe).VersionInfo.ProductVersion).ToString(3)
    & .\installer\build.ps1 -Exe $exe -Version $version -OutputDirectory $dir -SkipTests:$SkipTests
    if ($SignUpdate) {
        go run -mod=readonly ./tools/release -dir $dir -version $version @signArgs
        if ($LASTEXITCODE -ne 0) { throw 'HShell update signing failed' }
    }
    $artifact = Get-Item -LiteralPath (Join-Path $dir 'HShell-x64.msi')
    $hash = (Get-FileHash -LiteralPath $artifact.FullName -Algorithm SHA256).Hash
    Write-Output "HShell $version ($($artifact.Length) bytes)"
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
