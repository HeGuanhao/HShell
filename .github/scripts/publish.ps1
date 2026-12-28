# These commands run on GitHub's disposable runners. Only the publication
# job has contents:write. It never has access to the signing environment.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
function Get-GitHub([string]$Path) {
    $response = & gh api "repos/$env:GITHUB_REPOSITORY/$Path"
    if ($LASTEXITCODE) { throw "Cannot read GitHub $Path" }
    return ($response | ConvertFrom-Json -Depth 50)
}
function Assert-ReleaseHead {
    $main = Get-GitHub 'branches/main'
    if (!$main.protected -or $main.commit.sha -cne $env:GITHUB_SHA -or $env:GITHUB_REF -cne 'refs/heads/main') {
        throw 'Run from the current, protected main branch.'
    }
}
function Confirm-Preview {
    Assert-ReleaseHead
    $number = $env:PREVIEW_RUN
    if ($number -cnotmatch '^[1-9][0-9]{0,18}$') { throw 'Enter the successful preview run ID, not a URL or a commit.' }
    $run = Get-GitHub "actions/runs/$number"
    if ($run.event -cne 'workflow_dispatch' -or $run.path -cne '.github/workflows/release.yml' -or
        $run.repository.full_name -cne $env:GITHUB_REPOSITORY -or $run.head_repository.full_name -cne $env:GITHUB_REPOSITORY -or
        $run.head_branch -cne 'main' -or $run.head_sha -cne $env:GITHUB_SHA -or $run.conclusion -cne 'success' -or
        $run.actor.id -ne 119019103 -or $run.triggering_actor.id -ne 119019103) {
        throw 'Expected a successful preview of exactly this commit by the repository owner.'
    }
    $name = "verified-$($run.id)-$($run.run_attempt)"
    $artifacts = Get-GitHub "actions/runs/$number/artifacts"
    $matchesFound = @($artifacts.artifacts | Where-Object { !$_.expired -and $_.name -ceq $name })
    if ($matchesFound.Count -ne 1) { throw 'No unique verified artifact. Run a new preview.' }
    "name=$name" >> $env:GITHUB_OUTPUT
    $linuxName = "verified-linux-$($run.id)-$($run.run_attempt)"
    $linuxMatches = @($artifacts.artifacts | Where-Object { !$_.expired -and $_.name -ceq $linuxName })
    if ($linuxMatches.Count -ne 1) { throw 'No unique verified Linux artifact. Run a new preview.' }
    "linux_name=$linuxName" >> $env:GITHUB_OUTPUT
}
function Publish-VerifiedRelease([string]$Title, [string]$Version, [string]$Notes, [string[]]$Files) {
    Assert-ReleaseHead
    if ($Version -cnotmatch '^\d+\.\d+\.\d+$' -or [version]$Version -le [version]((Get-GitHub 'releases/latest').tag_name.TrimStart('v'))) {
        throw 'Version must be higher than the latest published release.'
    }
    $tag = "v$Version"
    $notesText = [IO.File]::ReadAllText((Resolve-Path -LiteralPath $Notes)).Replace("`r`n","`n").Trim()
    if (!$notesText) { throw 'Empty notes' }
    $expected = @{}
    foreach ($file in $Files) {
        $item = Get-Item -LiteralPath $file
        if ($item.Length -le 0 -or $expected.ContainsKey($item.Name)) { throw 'Invalid or duplicate asset' }
        $expected.Add($item.Name, @{Size=$item.Length; Digest='sha256:'+(Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash.ToLowerInvariant()})
    }
    function Assert-ReleaseFiles($Release) {
        if ($Release.tag_name -cne $tag -or $Release.target_commitish -cne $env:GITHUB_SHA -or $Release.prerelease -or
            $Release.name -cne $Title -or $Release.body.Replace("`r`n","`n").Trim() -cne $notesText -or
            $Release.assets.Count -ne $expected.Count) { throw 'Release metadata mismatch' }
        foreach ($name in $expected.Keys) {
            $rows = @($Release.assets | Where-Object { $_.name -ceq $name -and $_.state -ceq 'uploaded' })
            if ($rows.Count -ne 1 -or $rows[0].size -ne $expected[$name].Size -or $rows[0].digest -cne $expected[$name].Digest) {
                throw "GitHub digest or size mismatch for $name"
            }
        }
    }
    # A failed upload may leave a draft. Never overwrite a different draft
    # or reuse a tag that another publisher has already created.
    $tags = @(Get-GitHub "git/matching-refs/tags/$tag" | Where-Object { $_.ref -ceq "refs/tags/$tag" })
    if ($tags.Count) { throw 'Tag already exists' }
    function Get-Existing {
        Get-GitHub 'releases?per_page=100' | Where-Object { $_.tag_name -ceq $tag }
    }
    $existing = @(Get-Existing)
    if (!$existing.Count) {
        & gh release create $tag --repo $env:GITHUB_REPOSITORY --target $env:GITHUB_SHA --draft --title $Title --notes-file $Notes @Files
        if ($LASTEXITCODE) { throw 'Draft upload failed' }
        $existing = @(Get-Existing)
    }
    if ($existing.Count -ne 1 -or !$existing[0].draft) { throw 'Expected exactly one draft' }
    $draftId = $existing[0].id
    $draft = Get-GitHub "releases/$draftId"
    Assert-ReleaseFiles $draft
    Assert-ReleaseHead
    if (!$draft.draft) { throw 'Release is no longer a draft.' }
    & gh api --method PATCH "repos/$env:GITHUB_REPOSITORY/releases/$draftId" -F draft=false -f make_latest=true --silent
    if ($LASTEXITCODE) { throw 'Publish request failed. Check the draft before retrying.' }
    $public = Get-GitHub "releases/$draftId"
    Assert-ReleaseFiles $public
    $publishedTag = Get-GitHub "git/ref/tags/$tag"
    if ($public.draft -or $publishedTag.object.sha -cne $env:GITHUB_SHA) { throw 'Published tag mismatch' }
    for ($attempt=0; $attempt -lt 6; $attempt++) {
        if ((Get-GitHub 'releases/latest').id -eq $draftId) {
            $public.html_url
            $public.html_url >> $env:GITHUB_STEP_SUMMARY
            return
        }
        Start-Sleep -Seconds 5
    }
    throw 'Release published but not yet visible as latest. Verify before retrying.'
}
