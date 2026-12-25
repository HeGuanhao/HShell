# Refresh when changing the bundled icons or Go dependencies.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $items = [Collections.Generic.List[string]]::new()
    $items.Add('HShell - Third-party notices')
    function Add-LicenseText([string]$Label, [string]$Directory) {
        $file = Get-ChildItem -LiteralPath $Directory -File | Where-Object {
            $_.Name -match '^LICENSE(\.txt|\.md)?$'
        } | Select-Object -First 1
        if (-not $file) { throw "Missing license for $Label" }
        $license = [IO.File]::ReadAllText($file.FullName).Trim()
        $items.Add($Label + [char]10 + ('-' * $Label.Length) + [char]10 + $license)
        foreach ($entry in (Get-ChildItem -LiteralPath $Directory -File | Where-Object { $_.Name -match '^NOTICE(\.txt|\.md)?$' })) {
            $items.Add([IO.File]::ReadAllText($entry.FullName).Trim())
        }
    }
    $lock = Get-Content -LiteralPath tools/art/package-lock.json -Raw | ConvertFrom-Json -AsHashtable
    $icons = $lock.packages.'node_modules/lucide-preact'.version
    Add-LicenseText "Lucide / lucide-preact $icons" (Resolve-Path tools/art).Path
    Add-LicenseText 'Go standard library' (go env GOROOT)
    $modules = go list -deps -mod=readonly -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' ./native
    if ($LASTEXITCODE -ne 0) { throw 'Could not list build dependencies' }
    foreach ($module in ($modules | Where-Object { $_ } | Sort-Object -Unique)) {
        $name, $version, $dir = $module -split '\|'
        $label = "$name $version"
        if ($name -eq 'charm.land/cvt' -or $name -eq 'github.com/pkg/sftp') {
            $label += ' (modified for HShell, see third_party in the source tree)'
        }
        Add-LicenseText $label $dir
    }
    $text = ($items -join "`n`n`n") -replace "`r`n", "`n" -replace '(?m)[ \t]+$', ''
    $target = Join-Path (Get-Location) 'native/assets/THIRD_PARTY_NOTICES.txt'
    [IO.File]::WriteAllText($target, $text + [char]10, [Text.UTF8Encoding]::new($false))
} finally { Pop-Location }
