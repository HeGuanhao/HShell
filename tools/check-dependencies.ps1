# Validate the two small production forks without adding test dependencies
# to the application module. All build products stay under build/.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$qa = Join-Path $root ('build/upstream-' + [guid]::NewGuid().ToString('N'))
function Test-Upstream([string]$Name, [string]$Package, [string]$Version, [string[]]$Flags) {
    $m = go mod download -json "$Package@$Version" | ConvertFrom-Json
    if ($LASTEXITCODE -or !$m.Dir -or !$m.Sum -or (Get-Content 'go.sum') -cnotcontains "$Package $Version $($m.Sum)") {
        throw "Missing pinned module or checksum mismatch for $Package"
    }
    $dir = New-Item -ItemType Directory -Path (Join-Path $qa $Name)
    Get-ChildItem (Join-Path 'third_party' $Name) | Copy-Item -Destination $dir.FullName -Recurse
    Get-ChildItem -LiteralPath $m.Dir -Filter '*_test.go' -File | Copy-Item -Destination $dir.FullName
    foreach ($sub in @('testdata','examples')) {
        $fixtures = Join-Path $m.Dir $sub
        if (Test-Path -LiteralPath $fixtures) {
            Copy-Item -LiteralPath $fixtures -Destination $dir.FullName -Recurse
        }
    }
    Push-Location $dir.FullName
    try {
        go test -count=1 -mod=readonly -timeout 180s @Flags .
        if ($LASTEXITCODE) { throw "Upstream regression in $Name" }
    } finally { Pop-Location }
}
Push-Location $root
try {
    New-Item -ItemType Directory -Path $qa | Out-Null
    Test-Upstream 'cvt' 'charm.land/cvt' 'v1.1.0' @()
    Test-Upstream 'sftp' 'github.com/pkg/sftp' 'v1.13.13' @('-short')
    $dir = New-Item -ItemType Directory -Path (Join-Path $qa 'differential')
    Copy-Item -LiteralPath 'go.mod','go.sum','tools/testdata/compare_test.go' -Destination $dir.FullName
    Push-Location $dir.FullName
    try {
        go mod edit '-module=hshell.test/differential' '-dropreplace=charm.land/cvt' '-dropreplace=github.com/pkg/sftp' '-require=hshell.test/patched@v1.1.0' '-replace=hshell.test/patched=../../../third_party/cvt'
        if ($LASTEXITCODE) { throw "Cannot prepare the differential test" }
        go test -count=1 -mod=readonly -timeout 180s .
        if ($LASTEXITCODE) { throw "CVT rendering mismatch" }
    } finally { Pop-Location }
} finally { Pop-Location }
