[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$Exe,
    [Parameter(Mandatory=$true)][version]$Version,
    [Parameter(Mandatory=$true)][string]$OutputDirectory,
    [switch]$SkipTests
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$exeFile = (Get-Item -LiteralPath $Exe).FullName
$dest = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
$versionText = $Version.ToString(3)
if ($Version.Major -gt 255 -or $Version.Minor -gt 255 -or $Version.Build -gt 65535) { throw 'Invalid MSI version' }
# A version always maps to a single ProductCode, including rebuilt packages.
# UpgradeCode and component GUIDs are stable across updates.
$productCode = 'A8BAAA12-86BE-46F6-BFF9-0000{0:X2}{1:X2}{2:X4}' -f $Version.Major,$Version.Minor,$Version.Build
$wix = (Get-Command wix.exe -ErrorAction Stop).Source
$ui = if ($env:HSHELL_WIX_UI) { $env:HSHELL_WIX_UI } else { 'WixToolset.UI.wixext' }
$vswhere = Join-Path ([Environment]::GetFolderPath('ProgramFilesX86')) 'Microsoft Visual Studio\Installer\vswhere.exe'
$vs = & $vswhere -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
if (!$vs) { throw 'Visual Studio C++ Build Tools with the x64 toolchain are required' }
$vc = Join-Path $vs 'VC\Tools\MSVC'
$vc = (Get-ChildItem -LiteralPath $vc -Directory | Sort-Object { [version]$_.Name } -Descending | Select-Object -First 1).FullName
$sdk = (Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows Kits\Installed Roots').KitsRoot10
$kit = (Get-ChildItem -Directory (Join-Path $sdk 'Include') | Where-Object {
    (Test-Path -LiteralPath (Join-Path $_.FullName 'um\msiquery.h')) -and
    (Test-Path -LiteralPath (Join-Path $sdk "Lib\$($_.Name)\um\x64\msi.lib"))
} | Sort-Object { [version]$_.Name } -Descending | Select-Object -First 1).Name
if (!$kit) { throw 'Windows SDK with msi.lib is required' }
$include = Join-Path $sdk "Include\$kit"
$lib = Join-Path $sdk "Lib\$kit"
$compiler = Join-Path $vc 'bin\Hostx64\x64\cl.exe'
Push-Location $root
try {
    $obj = (New-Item -ItemType Directory -Path 'build\obj\installer' -Force).FullName
    $dll = Join-Path $obj 'HShellSetup.dll'
    $rollbackUI = Join-Path $obj 'HShellRollbackUI.dll'
    $compile = @('/nologo','/utf-8','/W4','/WX','/O1','/MT','/GS','/guard:cf','/EHsc','/DUNICODE','/D_UNICODE',
        "/I$vc\include","/I$include\shared","/I$include\ucrt","/I$include\um")
    $link = @('/link','/DYNAMICBASE','/NXCOMPAT','/GUARD:CF','/OPT:REF','/OPT:ICF',
        "/LIBPATH:$vc\lib\x64","/LIBPATH:$lib\ucrt\x64","/LIBPATH:$lib\um\x64",'msi.lib')
    & $compiler @compile /LD "/Fo$obj\actions.obj" 'installer\actions.cpp' @link `
        "/OUT:$dll" "/IMPLIB:$obj\setup.lib" user32.lib uuid.lib shell32.lib ole32.lib shlwapi.lib
    if ($LASTEXITCODE) { throw 'Failed to build setup checks' }
    & $compiler @compile /LD "/Fo$obj\rollback_ui.obj" 'installer\rollback_ui.cpp' @link `
        "/OUT:$rollbackUI" "/IMPLIB:$obj\rollback_ui.lib" user32.lib
    if ($LASTEXITCODE) { throw 'Failed to build the MSI message handler' }
    if (!$SkipTests) {
        $test = Join-Path $obj 'test-rollback-ui.exe'
        & $compiler @compile "/Fo$obj\test-rollback-ui.obj" 'installer\test-rollback-ui.cpp' @link `
            "/OUT:$test" "$obj\rollback_ui.lib" user32.lib comctl32.lib
        if ($LASTEXITCODE) { throw 'Failed to build the MSI message tests' }
        & $test
        if ($LASTEXITCODE) { throw 'MSI message tests failed' }
    }
    & $wix build -arch x64 -culture zh-CN -ext $ui -pdbtype none `
        -d "ProductCode=$productCode" -d "Version=$versionText" -d "Exe=$exeFile" -d "Actions=$dll" `
        -d "RollbackUI=$rollbackUI" `
        'installer\HShell.wxs' 'installer\Dialogs.wxs' -o (Join-Path $dest 'HShell-x64.msi')
    if ($LASTEXITCODE) { throw 'Failed to build the MSI' }
} finally { Pop-Location }
