# Run on a Windows test account with no HShell installation. All installations
# are registered normally, use fresh folders and are removed in finally.
[CmdletBinding()]
param(
    [string]$Package = 'build\release\HShell-x64.msi',
    [string]$UpgradePackage,
    [string[]]$PreviousPackage
)
$ErrorActionPreference = 'Stop'
$installer = New-Object -ComObject WindowsInstaller.Installer
$registry = 'HKCU:\Software\HeGuanhao\HShell\Installer'
$arp = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall'
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$products = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\UserData\$sid\Products"
$links = @('DesktopDirectory','Programs','Startup') | ForEach-Object {
    Join-Path ([Environment]::GetFolderPath($_)) 'HShell.lnk'
}
function Assert-SetupResult([bool]$Condition, [string]$Message) {
    if (!$Condition) { throw $Message }
}
function Read-SetupProperty([string]$Path, [string]$Field) {
    $db = $installer.OpenDatabase($Path,0)
    $v = $db.OpenView("SELECT Value FROM Property WHERE Property = '$Field'")
    [void]$v.Execute()
    $row = $v.Fetch()
    [void]$v.Close()
    return $row.StringData(1)
}
$Package=(Get-Item -LiteralPath $Package).FullName
function Assert-SetupMessages([string]$Path) {
    $db = $installer.OpenDatabase($Path,0)
    $view = $db.OpenView('SELECT FileName,Attributes,MessageFilter FROM MsiEmbeddedUI')
    [void]$view.Execute()
    $row = $view.Fetch()
    # Only FULL UI, and only ERROR, WARNING, ACTIONSTART and PROGRESS records.
    Assert-SetupResult ($row.StringData(1) -ceq 'HShellRollbackUI.dll' -and
        $row.IntegerData(2) -eq 1 -and $row.IntegerData(3) -eq 0x506 -and !$view.Fetch()) 'Unexpected embedded UI filter'
    [void]$view.Close()
}
Assert-SetupMessages $Package
$code=Read-SetupProperty $Package 'ProductCode'
$version=Read-SetupProperty $Package 'ProductVersion'
$codes=@($code)
$family=Read-SetupProperty $Package 'UpgradeCode'
foreach ($previous in $PreviousPackage) {
    $oldPath = (Get-Item -LiteralPath $previous).FullName
    Assert-SetupResult ((Read-SetupProperty $oldPath 'UpgradeCode') -eq $family) 'Unexpected previous family'
    $codes += Read-SetupProperty $oldPath 'ProductCode'
}
Assert-SetupResult ($family -eq '{3C606197-F351-456F-9A22-9C6212205591}') 'Unexpected product family'
foreach ($other in $installer.RelatedProducts($family)) { throw "An HShell version is already registered: $other" }
if ($UpgradePackage) {
    $UpgradePackage = (Get-Item -LiteralPath $UpgradePackage).FullName
    Assert-SetupResult ((Read-SetupProperty $UpgradePackage 'UpgradeCode') -eq $family) 'Mismatched upgrade family'
    $newCode = Read-SetupProperty $UpgradePackage 'ProductCode'
    $codes += $newCode
}
foreach ($c in $codes) {
    Assert-SetupResult ($installer.ProductState($c) -eq -1) "Already installed: $c"
}
Assert-SetupResult (!(Test-Path -LiteralPath $registry)) 'Existing HShell registration'
Assert-SetupResult (!(Get-Process -Name 'HShell*' -ErrorAction SilentlyContinue)) 'Close HShell on the test account first'
foreach ($link in $links) { Assert-SetupResult (!(Test-Path -LiteralPath $link)) "Existing shortcut: $link" }
$qa=(New-Item -ItemType Directory -Path (Join-Path 'build' ('qa-'+[guid]::NewGuid().ToString('N')))).FullName
$parent = Join-Path $qa '中文 Programs'
$dir = Join-Path $parent 'HShell'
$exe = Join-Path $dir 'HShell.exe'
$data = Join-Path $dir 'data'
$marker = Join-Path $data '.hshell-data'
$owned = @('.hshell-data','connections.json','settings.json','workspace.json','logs\terminal-00.json','logs\terminal-47.json',
    'crashes\crash-20261228-152600-0000000123.log','crashes\crash-20261228-152601-0000000124.tmp',
    '.hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp','logs\.hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp','transfers\.hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp',
    'transfers\ABCDEFGHIJKLMNOPQRSTUVWXYZ.json','updates\hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.msi','updates\hshell-ABCDEFGHIJKLMNOPQRSTUVWXYZ.msi.json')
$personal = @('keep-me.txt','logs\my-copy.json','transfers\demo.json','updates\manual.msi','personal.key','.hshell-personal.tmp','logs\terminal-48.json',
    'crashes\mine.log','crashes\crash-20261228-152600-000000012X.log')
Add-Type -Path (Join-Path $PSScriptRoot 'SetupShortcut.cs')
function Invoke-SetupTest([string]$Name,[string[]]$Options,[int]$Expected=0) {
    $log = Join-Path $qa "$Name.log"
    Write-Host "MSI $Name"
    $all = $Options + @('/qn','/norestart','/L*v', ('"'+$log+'"'))
    $process = Start-Process -FilePath "$env:SystemRoot\System32\msiexec.exe" -ArgumentList $all -Wait -PassThru -WindowStyle Hidden
    if ($process.ExitCode -ne $Expected) {
        Select-String -LiteralPath $log -Pattern 'Return value 3|CheckExecution|错误|Error [0-9]{4}' -Context 3,1 | Select-Object -Last 5 | ForEach-Object { Write-Host $_ }
        throw "MSI $Name exit $($process.ExitCode), expected $Expected. $log"
    }
}
function Assert-SetupCode([string]$Name,[string]$Code) {
    Assert-SetupResult ([bool](Select-String -LiteralPath (Join-Path $qa "$Name.log") -SimpleMatch $Code -Quiet)) "Missing error code $Code for $Name"
}
function Assert-Links([bool[]]$Flags) {
    for ($i=0;$i -lt 3;$i++) {
        $link = $links[$i]
        Assert-SetupResult ((Test-Path -LiteralPath $link) -eq $Flags[$i]) "Incorrect shortcut state: $link"
        if ($Flags[$i]) {
            $shortcut = [SetupShortcut]::new($link)
            Assert-SetupResult ($shortcut.TargetPath -eq $exe) "Incorrect shortcut target: $($shortcut.TargetPath)"
            Assert-SetupResult (!$shortcut.Arguments) "Stale shortcut arguments: $link"
            Assert-SetupResult ($shortcut.WorkingDirectory.TrimEnd('\') -eq $dir) "Incorrect working directory: $link"
        }
    }
}
function Set-StaleLink([string]$Path) {
    $shortcut = [SetupShortcut]::new($Path)
    $shortcut.TargetPath = Join-Path $qa 'previous\HShell.exe'
    $shortcut.WorkingDirectory = $qa
    $shortcut.Arguments = '--stale-test'
    $shortcut.Save()
}
function Assert-Registration([string]$Id,[string]$Ver) {
    Assert-SetupResult ($installer.ProductState($Id) -eq 5) "MSI product not registered: $Id"
    $entry = Get-ItemProperty -LiteralPath (Join-Path $arp $Id) -ErrorAction SilentlyContinue
    if (!$entry) {
        # Per-user MSI products normally have InstallProperties in the current
        # SID's installer store. Windows need not duplicate them under HKCU.
        $entry = Get-ItemProperty -Path "$products\*\InstallProperties" -ErrorAction SilentlyContinue |
            Where-Object { $_.DisplayName -eq 'HShell' -and $_.UninstallString -like "*$Id*" }
    }
    Assert-SetupResult ([bool]$entry) 'Missing Windows Installer uninstall registration'
    Assert-SetupResult ($installer.ProductInfo($Id,'InstalledProductName') -eq 'HShell') 'Wrong installed product'
    Write-Host "Windows apps: $($entry.DisplayName) $($entry.DisplayVersion), $($entry.InstallLocation), $($entry.UninstallString)"
    Assert-SetupResult ($entry.DisplayName -eq 'HShell' -and $entry.DisplayVersion -eq $Ver -and $entry.Publisher -eq 'HeGuanhao') 'Incorrect app identity'
    Assert-SetupResult ($entry.UninstallString.Contains($Id) -and !$entry.NoRemove -and !$entry.SystemComponent) 'Uninstall registration missing'
    Assert-SetupResult ($entry.InstallLocation.TrimEnd('\') -eq $dir) "Wrong InstallLocation: $($entry.InstallLocation)"
    Assert-SetupResult (Test-Path -LiteralPath $exe) 'Missing payload'
    Assert-SetupResult (!(Test-Path -LiteralPath (Join-Path $parent 'HShell.exe'))) 'Scattered files'
    Assert-SetupResult (!(Test-Path -LiteralPath (Join-Path $dir 'HShell'))) 'Duplicated HShell folder'
}
function New-SampleData([switch]$OnlyManaged) {
    $sample=if ($OnlyManaged) { $owned } else { $owned + $personal }
    foreach ($file in $sample) {
        $dest = Join-Path $data $file
        New-Item -ItemType Directory -Path (Split-Path -Parent $dest) -Force | Out-Null
        $line = if ($file -eq '.hshell-data') { "HShell:data:v1`n" } else { 'preserve' }
        [IO.File]::WriteAllText($dest,$line,[Text.Encoding]::ASCII)
    }
}
function Assert-Data([bool]$Managed) {
    foreach ($file in $personal) {
        Assert-SetupResult ((Get-Content -LiteralPath (Join-Path $data $file) -Raw).Trim() -eq 'preserve') "Unrelated file changed: $file"
    }
    foreach ($file in $owned) {
        $dest=Join-Path $data $file
        Assert-SetupResult ((Test-Path -LiteralPath $dest) -eq $Managed) "Unexpected application file state: $dest"
        if ($Managed -and $file -ne '.hshell-data') { Assert-SetupResult ([IO.File]::ReadAllText($dest) -eq 'preserve') "File changed: $file" }
    }
}
Write-Host "Test directory: $qa"
try {
    Invoke-SetupTest 'no-previous-install' @('/i',('"'+$Package+'"'),'HSAPPUPDATE=exit') 1603
    Assert-SetupCode 'no-previous-install' 'HS6005'
    # Do not overwrite a portable build, even in an unattended install.
    $portable=Join-Path $qa 'old\HShell'
    New-Item -ItemType Directory -Path $portable | Out-Null
    $oldExe=Join-Path $portable 'HShell.exe'
    [IO.File]::WriteAllText($oldExe,'old fixture')
    Invoke-SetupTest 'collision' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$portable+'"')) 1603
    Assert-SetupCode 'collision' 'HS1006'
    Assert-SetupResult ([IO.File]::ReadAllText($oldExe) -eq 'old fixture') 'Portable copy changed'
    $busy=[Threading.Mutex]::new($false,'Local\HShell.3d9045c6-8ba2-4517-9bf3-098439fa80d3')
    try {
        Invoke-SetupTest 'running' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$parent+'"')) 1603
        Assert-SetupCode 'running' 'HS1004'
    } finally { $busy.Dispose() }

    # Never treat an unrelated file with a .lnk suffix as a Windows shortcut.
    [IO.File]::WriteAllText($links[0],'not a shortcut')
    try {
        Invoke-SetupTest 'invalid-shortcut' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$parent+'"')) 1603
        Assert-SetupCode 'invalid-shortcut' 'HS1008'
        Assert-SetupResult ([IO.File]::ReadAllText($links[0]) -ceq 'not a shortcut') 'Replaced unrelated data'
    } finally {
        if ([IO.File]::ReadAllText($links[0]) -ceq 'not a shortcut') { Remove-Item -LiteralPath $links[0] }
    }

    # A normal clean uninstall must leave no app directory behind.
    Invoke-SetupTest 'double-suffix' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$dir+'\hshell"'),'HSDESKTOP=0')
    Assert-Registration $code $version
    Assert-Links @($false,$false,$false)
    New-SampleData -OnlyManaged
    Invoke-SetupTest 'purge' @('/x',$code)
    Assert-SetupResult (!(Test-Path -LiteralPath $dir)) "Uninstall left an app directory: $dir"

    foreach ($previous in $PreviousPackage) {
        $oldPath = (Get-Item -LiteralPath $previous).FullName
        $oldCode = Read-SetupProperty $oldPath 'ProductCode'
        $oldVersion = Read-SetupProperty $oldPath 'ProductVersion'
        Invoke-SetupTest "official-old-$oldVersion" @('/i',('"'+$oldPath+'"'),('INSTALLFOLDER="'+$parent+'"'),'HSDESKTOP=0','HSMENU=1')
        Assert-Registration $oldCode $oldVersion
        Assert-Links @($false,$true,$false)
        New-SampleData
        Set-StaleLink $links[0]
        Invoke-SetupTest "official-$oldVersion-to-candidate" @('/i',('"'+$Package+'"'))
        Assert-Registration $code $version
        Assert-SetupResult ($installer.ProductState($oldCode) -eq -1) 'Previous product remains registered'
        Assert-Links @($true,$true,$false)
        Assert-Data $true
        Invoke-SetupTest "remove-candidate-after-$oldVersion" @('/x',$code)
        Assert-Links @($false,$false,$false)
        Assert-Data $false
    }

    # A file with the same name but no ownership marker isn't app data.
    New-Item -ItemType Directory -Path $data -Force | Out-Null
    $existing = Join-Path $data 'connections.json'
    [IO.File]::WriteAllText($existing,'unrelated')
    Invoke-SetupTest 'unmarked' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$parent+'"'),'HSDESKTOP=0')
    Invoke-SetupTest 'preserve' @('/x',$code)
    Assert-SetupResult ([IO.File]::ReadAllText($existing) -eq 'unrelated') 'Unmarked data was removed'

    Set-StaleLink $links[0]
    Invoke-SetupTest 'default' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$parent+'"'))
    Assert-Registration $code $version
    Assert-Links @($true,$false,$false)
    New-SampleData
    Set-StaleLink $links[0]
    Invoke-SetupTest 'repair' @('/fomus',$code)
    Assert-Links @($true,$false,$false)
    Assert-Data $true
    if ($UpgradePackage) {
        # A regular desktop choice survives an upgrade. Do not enable login.
        Set-StaleLink $links[0]
        Invoke-SetupTest 'keep-desktop' @('/i',('"'+$UpgradePackage+'"'))
        Assert-Links @($true,$false,$false)
        Assert-Data $true
        Invoke-SetupTest 'remove-upgrade' @('/x',$newCode)
        Assert-Data $false
        Invoke-SetupTest 'reset-fixture' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$parent+'"'))
        New-SampleData
    }
    $busy=[Threading.Mutex]::new($false,'Local\HShell.3d9045c6-8ba2-4517-9bf3-098439fa80d3')
    try {
        Invoke-SetupTest 'busy-uninstall' @('/x',$code) 1603
        Assert-SetupCode 'busy-uninstall' 'HS1004'
    } finally { $busy.Dispose() }
    Assert-Data $true
    try {
        [IO.File]::WriteAllText($marker,'invalid')
        Invoke-SetupTest 'invalid-marker' @('/x',$code) 1603
        Assert-SetupCode 'invalid-marker' 'HS1013'
    } finally { [IO.File]::WriteAllText($marker,"HShell:data:v1`n",[Text.Encoding]::ASCII) }
    Assert-Data $true
    Invoke-SetupTest 'uninstall' @('/x',$code)
    Assert-Data $false
    Assert-Links @($false,$false,$false)
    Assert-SetupResult ($installer.ProductState($code) -eq -1 -and !(Test-Path -LiteralPath $exe) -and !(Test-Path -LiteralPath $registry) -and !(Test-Path -LiteralPath (Join-Path $arp $code))) 'Uninstall left registered files'
    Set-StaleLink $links[1]
    Set-StaleLink $links[2]
    Invoke-SetupTest 'reinstall' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$dir+'"'),'HSDESKTOP=0','HSMENU=1','HSSTARTUP=1')
    Assert-Registration $code $version
    Assert-Data $false
    New-SampleData
    Assert-Links @($false,$true,$true)
    if ($UpgradePackage) {
        # Model the updater's read-only sharing lock on a package staged
        # within the existing installation. An upgrade must not purge it.
        $staged = Join-Path $data 'updates\hshell-ZYXWVUTSRQPONMLKJIHGFEDCBA.msi'
        [IO.File]::Copy($UpgradePackage,$staged)
        $pin = [IO.File]::Open($staged,'Open','Read','Read')
        try {
            Invoke-SetupTest 'upgrade' @('/i',('"'+$staged+'"'),'HSAPPUPDATE=exit')
        } finally {
            $pin.Dispose()
        }
        Assert-SetupResult ((Get-FileHash -LiteralPath $staged).Hash -eq (Get-FileHash -LiteralPath $UpgradePackage).Hash) 'Staged MSI changed on upgrade'
        Assert-Registration $newCode (Read-SetupProperty $UpgradePackage 'ProductVersion')
        Assert-SetupResult ($installer.ProductState($code) -eq -1) 'Duplicate registration after upgrade'
        Assert-Data $true
        Assert-Links @($false,$true,$true)
        Invoke-SetupTest 'downgrade' @('/i',('"'+$Package+'"')) 1603
        Assert-SetupCode 'downgrade' 'HS1011'
        Assert-Data $true
        Invoke-SetupTest 'remove-upgrade-no-desktop' @('/x',$newCode)
        Invoke-SetupTest 'no-desktop' @('/i',('"'+$Package+'"'),('INSTALLFOLDER="'+$parent+'"'),'HSDESKTOP=0')
        Set-StaleLink $links[0]
        Invoke-SetupTest 'adopt-manual-desktop' @('/i',('"'+$UpgradePackage+'"'))
        Assert-Links @($true,$false,$false)
        Assert-Data $false
    }
} finally {
    foreach ($c in $codes) {
        if ($installer.ProductState($c) -eq 5) {
            $registered=$installer.ProductInfo($c,'InstallLocation').TrimEnd('\')
            Assert-SetupResult ($registered.StartsWith($qa+'\',[StringComparison]::OrdinalIgnoreCase)) 'Refusing cleanup outside the test directory'
            Invoke-SetupTest 'cleanup' @('/x',$c)
        }
    }
}
Assert-Links @($false,$false,$false)
Assert-Data $false
if ($UpgradePackage) {
    Assert-SetupResult (!(Test-Path -LiteralPath $staged)) 'Uninstall kept a staged update'
}
Assert-SetupResult (!(Test-Path -LiteralPath $exe) -and !(Test-Path -LiteralPath $registry)) 'Cleanup failed'
Write-Host 'PASS: app registration, shortcuts, upgrade retention, uninstall purge and unrelated file protection.'
