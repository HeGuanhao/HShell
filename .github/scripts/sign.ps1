# Sign in a fresh job, using the existing offline release command. The
# ciphertext is short-lived. No secret is passed on a command line.
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:GITHUB_REF -cne 'refs/heads/main' -or
    $env:GITHUB_REPOSITORY_ID -cne '1511032368' -or $env:GITHUB_REF_PROTECTED -ne 'true' -or
    $env:GITHUB_ACTOR_ID -cne '119019103' -or $env:GITHUB_TRIGGERING_ACTOR -cne 'HeGuanhao' -or
    $env:GITHUB_EVENT_NAME -cne 'workflow_dispatch' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted') {
    throw 'Protected release runner required.'
}
if (!$env:HSHELL_MSI_BACKUP_B64 -or !$env:HSHELL_MSI_PASSPHRASE) { throw 'Missing environment secrets.' }
if ($env:RELEASE_VERSION -cnotmatch '^\d+\.\d+\.\d+$') { throw 'Missing version.' }
$backup = Join-Path $env:RUNNER_TEMP "$([guid]::NewGuid()).hshellkey"
try {
    $cipher = [Convert]::FromBase64String($env:HSHELL_MSI_BACKUP_B64)
    $env:HSHELL_MSI_BACKUP_B64 = $null
    [IO.File]::WriteAllBytes($backup, $cipher)
    $phrase = $env:HSHELL_MSI_PASSPHRASE
    $env:HSHELL_MSI_PASSPHRASE = $null
    $phrase | & "$env:RUNNER_TEMP\publisher.exe" -dir build/release -version $env:RELEASE_VERSION -key $backup -passphrase-stdin
    if ($LASTEXITCODE) { throw 'Cannot sign and verify the MSI.' }
} finally {
    $phrase = $null
    if (Test-Path -LiteralPath $backup) { Remove-Item -LiteralPath $backup }
}
