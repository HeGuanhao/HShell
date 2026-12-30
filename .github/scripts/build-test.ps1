# Installer tests register real products. Never run this driver on a user's PC.
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or
    $env:RUNNER_OS -ne 'Windows') { throw 'Use a disposable GitHub-hosted Windows runner.' }
$tools = Join-Path $env:RUNNER_TEMP 'wix-4.0.6'
function Get-WixPackage([string]$Name, [string]$Hash) {
    $zip = Join-Path $env:RUNNER_TEMP "$Name.zip"
    $url = "https://api.nuget.org/v3-flatcontainer/$Name/4.0.6/$Name.4.0.6.nupkg"
    Invoke-WebRequest -Uri $url -OutFile $zip -MaximumRetryCount 3
    if ((Get-FileHash -LiteralPath $zip).Hash -cne $Hash) { throw "Failed to verify $Name" }
    Expand-Archive -LiteralPath $zip -DestinationPath (Join-Path $tools $Name)
}
Get-WixPackage 'wix' 'A94DD42AE1FB56B32DA180E2173CEDA4F0D10B4C8871C5EE59ECB502131A1EB6'
Get-WixPackage 'wixtoolset.ui.wixext' 'E92C4DDAC5D17F5360291AB856C676E19FD92AF14DAFFB5D5D4B8E1E9C716B47'
$env:PATH = (Join-Path $tools 'wix\tools\net6.0\any') + ';' + $env:PATH
$env:HSHELL_WIX_UI = Join-Path $tools 'wixtoolset.ui.wixext\wixext4\WixToolset.UI.wixext.dll'
$env:HSHELL_SILENT_AUDIO_TEST = '1'
$env:HSHELL_TEST_SH = 'C:\Program Files\Git\bin\bash.exe'
go mod verify
if ($LASTEXITCODE) { throw 'Go module verification failed' }
go vet -mod=readonly ./...
if ($LASTEXITCODE) { throw 'go vet failed' }
& .\build.ps1
$env:HSHELL_PAYLOAD_DIR = (Resolve-Path build/obj/app).Path
go test -mod=readonly -count=1 -v -run '^TestReleaseProcessIcons$' ./native
if ($LASTEXITCODE) { throw 'Resource test failed' }
$exe = Get-Item -LiteralPath 'build\obj\app\HShell.exe'
$version = ([version]$exe.VersionInfo.ProductVersion).ToString(3)
$next = [version]$version
$simulated = '{0}.{1}.{2}' -f $next.Major, $next.Minor, ($next.Build+1)
& .\installer\build.ps1 -Exe $exe.FullName -Version $simulated -OutputDirectory 'build\upgrade-qa'
# Exercise the actual published packages, including the last release.
$historical = [ordered]@{
    '1.4.2' = '042158114c6988732d9e15dd8b9ef3d11274a3ae05e15aab9e2dc2c09acc38ed'
    '1.5.0' = '497dd6f23d5eaa2f9992ab7ae8117c33aa2bc61041641aeeade28385cbefbfc5'
    '1.6.0' = 'd709d085465c3771d45fe6660a68f36cb3e8cd20650f12e9744d46f203526a5d'
    '1.6.1' = '800799a2de7d5e084758665e00286e0a431c9d6b56e3e5e33315afa8a9c702ef'
    '1.6.2' = 'b318283ed5e92e3e360b1e9f44f019308d322e61aa7bf80a5ea5520e9ed86d53'
}
$previous = foreach ($old in $historical.Keys) {
    $file = Join-Path $env:RUNNER_TEMP "HShell-$old.msi"
    Invoke-WebRequest -Uri "https://github.com/HeGuanhao/HShell/releases/download/v$old/HShell-x64.msi" -OutFile $file -MaximumRetryCount 3
    if ((Get-FileHash -LiteralPath $file).Hash -ne $historical[$old]) { throw "Unexpected historical MSI $old" }
    $file
}
& .\installer\test-msi.ps1 -PreviousPackage $previous -UpgradePackage 'build\upgrade-qa\HShell-x64.msi'
"version=$version" >> $env:GITHUB_OUTPUT
