# Windows x64 only. Executes local test binaries against an in-process
# loopback fixture. Never runs an installed HShell.exe or uses its profiles.
[CmdletBinding()]
param(
    [ValidatePattern('^[0-9a-fA-F]{7,40}$')][string]$Baseline = '48b9ef187c51e45c132d3813e1f3912a2059d248',
    [ValidateRange(1, 5)][int]$Repeat = 1,
    [switch]$Churn,
    [ValidateRange(0, 86400)][int]$SoakSeconds = 0
)
$ErrorActionPreference = 'Stop'
if ($SoakSeconds -ne 0 -and $SoakSeconds -lt 20) { throw 'SoakSeconds must be at least 20' }
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$folder = Join-Path $root ('build/bench-' + [guid]::NewGuid().ToString('N'))
$oldSource = Join-Path $folder 'reference'
$settings = @{
    GOARCH='amd64'; CGO_ENABLED='0'; GOMAXPROCS='4'; GOGC='65'; GOMEMLIMIT='1200MiB'
    HSHELL_UI_TEST='1'; HSHELL_TRAY_TEST='0'; HSHELL_SNAPSHOT_DIR=''; HSHELL_TEST_EXE=''
    HSHELL_MATRIX=''; HSHELL_TEST_APPEARANCE='0'; HSHELL_MEMTEST='1'; HSHELL_CYCLES='300'; HSHELL_BATCHES='100'
    HSHELL_SOAK_SECONDS="$SoakSeconds"
}
$original = @{}
function Build-MatrixBinary([string]$Location, [string]$Tag) {
    Push-Location $Location
    try {
        go tool go-winres make --arch amd64 --out native/rsrc
        if ($LASTEXITCODE) { throw "winres failed ($Tag)" }
        go test -mod=readonly -p 1 -c -o (Join-Path $folder "$Tag.test.exe") ./native
        if ($LASTEXITCODE) { throw "test build failed ($Tag)" }
    } finally { Pop-Location }
}
function Invoke-MatrixCase([string]$Tag, [string]$Log, [string]$Pattern, [int]$Seconds) {
    $file = Join-Path $folder "$Tag-$Log.log"
    & (Join-Path $folder "$Tag.test.exe") "-test.run=$Pattern" '-test.v' "-test.timeout=${Seconds}s" *>> $file
    if ($LASTEXITCODE) {
        Get-Content -LiteralPath $file -Tail 18
        throw "test failed ($Tag $Pattern)"
    }
}
Push-Location $root
try {
    foreach ($name in $settings.Keys) {
        $original[$name] = [Environment]::GetEnvironmentVariable($name)
        [Environment]::SetEnvironmentVariable($name, $settings[$name])
    }
    New-Item -ItemType Directory -Path $folder | Out-Null
    Write-Output "Results: $folder"
    $zip = Join-Path $folder 'baseline.zip'
    git archive --format=zip "--output=$zip" $Baseline
    if ($LASTEXITCODE) { throw 'Fetch the baseline revision before benchmarking' }
    Expand-Archive -LiteralPath $zip -DestinationPath $oldSource
    foreach ($fixture in @("matrix_windows_test.go", "handles_windows_test.go", "load_windows_test.go")) {
        # Historical test binaries do not contain the optional v1.3.1 font
        # setup. Run both default configurations with identical workloads.
        $text = [IO.File]::ReadAllText((Join-Path $root "native/$fixture"))
        $text = $text.Replace('z.loadTestAppearance()', '')
        [IO.File]::WriteAllText((Join-Path $oldSource "native/$fixture"), $text, [Text.UTF8Encoding]::new($false))
    }
    Build-MatrixBinary $oldSource 'before'
    Build-MatrixBinary $root 'after'
    foreach ($round in 1..$Repeat) {
        $tags = @('before', 'after')
        if ($round % 2 -eq 0) { [array]::Reverse($tags) }
        foreach ($tag in $tags) {
            $log = "matrix-$round"
            Invoke-MatrixCase $tag $log '^TestHistoryMemory$' 90
            foreach ($n in @(1,10,30,31,50)) {
                $env:HSHELL_MATRIX = "$n"
                Invoke-MatrixCase $tag $log '^TestWindowsMatrix$' 155
            }
            Write-Output "Finished $tag $log"
        }
    }
    if ($Churn) {
        foreach ($tag in @('before','after')) {
            Invoke-MatrixCase $tag 'churn' '^TestSessionChurn$|^TestContinuousOutput$' 600
            Write-Output "Finished $tag churn"
        }
    }
    if ($SoakSeconds) {
        foreach ($tag in @('before','after')) {
            Invoke-MatrixCase $tag 'soak' '^TestSoak$' ($SoakSeconds + 120)
            Write-Output "Finished $tag soak"
        }
    }
} finally {
    foreach ($name in $original.Keys) { [Environment]::SetEnvironmentVariable($name, $original[$name]) }
    Pop-Location
}
