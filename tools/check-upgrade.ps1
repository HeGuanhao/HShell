# Build synthetic fixtures with the original profile writers from each release.
# SourceRoot may point at an offline export with <version>/internal/profiles.
[CmdletBinding()]
param([string]$SourceRoot)
$ErrorActionPreference = 'Stop'
$cases = [ordered]@{
    '1.0.0' = '78e1d9667e23a5477e3681761bfa0ccd531a637b'
    '1.1.0' = '3fc1b18dc396d4bfb6b276eac6572b5fb1001fbe'
    '1.1.1' = '2797a4ebfeaa9c259830f9b14534003229e012d7'
    '1.2.0' = '27350900c961ddbba4331b8060d88c1bce0916ea'
    '1.2.1' = '48b9ef187c51e45c132d3813e1f3912a2059d248'
    '1.3.0' = 'f926747ced8f4c1b3c9ddf559ff9d02d246160b1'
    '1.3.1' = '4186a80a81f94087ab9a5301d6a7a75519d3fe7c'
    '1.3.2' = 'd43d3f7df50085377266d9cd9d8bb17769d7f4ec'
    '1.4.0' = 'b870a30dbaa84667e9f71cdcf4aff9f3b06d468b'
    '1.4.1' = '95e4328b90ffff666169bd3b32457e3e4202cfeb'
    '1.4.2' = '67e0e71b81a3016d23c405d27278323a2b4f37a9'
}
$oldCases,$oldOutput,$oldWorkspace = $env:HSHELL_LEGACY_CASES,$env:HSHELL_LEGACY_OUTPUT,$env:HSHELL_LEGACY_WORKSPACE
if ($SourceRoot) { $SourceRoot=(Resolve-Path -LiteralPath $SourceRoot).Path }
Push-Location (Join-Path $PSScriptRoot '..')
try {
    # Ignore the historical packages in ordinary "go test ./..." runs.
    $out = (New-Item -ItemType Directory -Path (Join-Path 'build' ('_compat-' + [guid]::NewGuid().ToString('N')))).FullName
    $env:HSHELL_LEGACY_CASES = (New-Item -ItemType Directory -Path (Join-Path $out 'cases')).FullName
    foreach ($source in $cases.Keys) {
        $env:HSHELL_LEGACY_OUTPUT=(New-Item -ItemType Directory -Path (Join-Path $env:HSHELL_LEGACY_CASES $source)).FullName
        $env:HSHELL_LEGACY_WORKSPACE=if ([version]$source -ge [version]'1.3.0') { '1' } else { '0' }
        $dst=(New-Item -ItemType Directory -Path (Join-Path $out "writer-$source")).FullName
        if ($SourceRoot) {
            $copy=Join-Path $SourceRoot $source
        } else {
            $zip=Join-Path $out "$source.zip"
            $copy=Join-Path $out $source
            git archive --format=zip "--output=$zip" $cases[$source] internal/profiles
            if ($LASTEXITCODE) { throw "Fetch release v$source before running this test" }
            Expand-Archive -LiteralPath $zip -DestinationPath $copy
        }
        Get-ChildItem -LiteralPath (Join-Path $copy 'internal/profiles') -File -Filter '*.go' |
            Where-Object { $_.Name -notlike '*_test.go' } | Copy-Item -Destination $dst
        Copy-Item -LiteralPath 'tools/testdata/legacy_writer_test.go' -Destination $dst
        # Settings were plaintext in 1.0. Later builds use their own DPAPI format.
        $adapter=if ($source -eq '1.0.0') {
            "package profiles\nimport (""os""; ""encoding/json"")\nfunc fixtureConfig(path string, value any) error { b,err:=json.Marshal(value);if err!=nil{return err};return os.WriteFile(path,b,0600) }"
        } else {
            "package profiles\nvar fixtureConfig = WriteConfig"
        }
        [IO.File]::WriteAllText((Join-Path $dst 'fixture_test.go'), $adapter.Replace('\n',[Environment]::NewLine), [Text.UTF8Encoding]::new($false))
        Push-Location $dst
        try {
            go test -mod=readonly -p 1 -count=1 -run '^TestWriteLegacyBook$' .
            if ($LASTEXITCODE) { throw "Legacy writer failed for v$source" }
        } finally { Pop-Location }
    }
    go test -mod=readonly -p 1 -count=1 -timeout 90s -v -run '^TestLegacyReleases$' ./native
    if ($LASTEXITCODE) { throw 'Legacy migration failed' }
} finally {
    $env:HSHELL_LEGACY_CASES,$env:HSHELL_LEGACY_OUTPUT,$env:HSHELL_LEGACY_WORKSPACE=$oldCases,$oldOutput,$oldWorkspace
    Pop-Location
}
