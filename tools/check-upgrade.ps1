# Exercise the trusted release updaters against a locally signed build.
# Only the test's starting version changes. The updater, built-in key, HTTP
# path checks, verification, temporary install and cleanup stay unmodified.
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$ReleaseDirectory
)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $ReleaseDirectory).Path
$exe = Get-Item -LiteralPath (Join-Path $dir 'HShell.exe')
$version = ([version]$exe.VersionInfo.ProductVersion).ToString(3)
$cases = [ordered]@{
    '1.1.0' = '3fc1b18dc396d4bfb6b276eac6572b5fb1001fbe'
    '1.1.1' = '2797a4ebfeaa9c259830f9b14534003229e012d7'
    '1.2.0' = '27350900c961ddbba4331b8060d88c1bce0916ea'
    '1.2.1' = '48b9ef187c51e45c132d3813e1f3912a2059d248'
    '1.3.0' = 'f926747ced8f4c1b3c9ddf559ff9d02d246160b1'
    '1.3.1' = '4186a80a81f94087ab9a5301d6a7a75519d3fe7c'
}
$oldDir, $oldVersion = $env:HSHELL_RELEASE_DIR, $env:HSHELL_RELEASE_VERSION
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:HSHELL_RELEASE_DIR = $dir
    $env:HSHELL_RELEASE_VERSION = $version
    $out = New-Item -ItemType Directory -Path (Join-Path 'build' ('compat-' + [guid]::NewGuid().ToString('N')))
    foreach ($source in $cases.Keys) {
        if ([version]$source -ge [version]$version) { continue }
        $zip = Join-Path $out.FullName "$source.zip"
        $copy = Join-Path $out.FullName $source
        git archive --format=zip "--output=$zip" $cases[$source] go.mod go.sum internal/update
        if ($LASTEXITCODE) { throw "Fetch release v$source before checking the upgrade" }
        Expand-Archive -LiteralPath $zip -DestinationPath $copy
        Push-Location $copy
        try {
            $testFile = (Resolve-Path 'internal/update/update_windows_test.go').Path
            $text = [IO.File]::ReadAllText($testFile)
            $fixture = '"0.0.0", path, releaseKey(), open, nil)'
            if ([regex]::Matches($text, [regex]::Escape($fixture)).Count -ne 1) {
                throw "Unexpected test fixture for $source"
            }
            [IO.File]::WriteAllText($testFile, $text.Replace($fixture, $fixture.Replace('0.0.0',$source)), [Text.UTF8Encoding]::new($false))
            Write-Output "v$source -> v$version"
            go test -mod=readonly -p 1 -count=1 -timeout 90s -v -run '^TestPublisherArtifacts$' ./internal/update
            if ($LASTEXITCODE) { throw "Upgrade from $source failed" }
        } finally { Pop-Location }
    }
} finally {
    $env:HSHELL_RELEASE_DIR = $oldDir
    $env:HSHELL_RELEASE_VERSION = $oldVersion
    Pop-Location
}
