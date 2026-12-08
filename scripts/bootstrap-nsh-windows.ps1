param([string]$Root = (Split-Path $PSScriptRoot -Parent))
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$version = '0.8.0'
$hash = 'fb6fcd2b3822572dfbfe55170c3b1013b41209948bc19a164e53e102bd5d5761'
$sdk = Join-Path $Root '.cache/nsh-windows'
$nsh = Join-Path $sdk 'nsh/bin/nsh.exe'
$stamp = Join-Path $sdk "verified-$version"
$archive = Join-Path $sdk 'nsh-windows-x86_64.zip'

$verified = $false
if ((Test-Path $nsh) -and (Test-Path $stamp)) {
    [string]$recorded = Get-Content $stamp -Raw
    if ($recorded -and $recorded.Trim().ToLowerInvariant() -eq $hash) {
        $verified = $true
    }
}

if (-not $verified) {
    New-Item $sdk -ItemType Directory -Force | Out-Null
    $archiveReady = (Test-Path $archive) -and ((Get-FileHash $archive -Algorithm SHA256).Hash.ToLowerInvariant() -eq $hash)
    if (-not $archiveReady) {
        $part = "$archive.part"
        if ((Get-Command gh -ErrorAction SilentlyContinue) -and ($env:GH_TOKEN -or $env:GITHUB_TOKEN)) {
            & gh release download "v$version" --repo longbridge/nsh --pattern 'nsh-windows-x86_64.zip' --output $part --clobber | Out-Null
            if ($LASTEXITCODE) { throw 'Download the official pinned NSH Windows SDK failed' }
        } else {
            & curl.exe --fail --location --retry 5 --retry-all-errors --connect-timeout 20 "https://github.com/longbridge/nsh/releases/download/v$version/nsh-windows-x86_64.zip" --output $part
            if ($LASTEXITCODE) { throw 'Download the official pinned NSH Windows SDK failed' }
        }
        if ((Get-FileHash $part -Algorithm SHA256).Hash.ToLowerInvariant() -ne $hash) {
            throw 'NSH Windows SDK checksum mismatch'
        }
        Move-Item $part $archive -Force
    }
    $nshDir = Join-Path $sdk 'nsh'
    if (Test-Path $nshDir) { Remove-Item $nshDir -Recurse -Force }
    Expand-Archive $archive -DestinationPath $sdk -Force
    if (-not (Test-Path $nsh)) { throw 'NSH SDK executable missing' }
    $sdkVersion = & $nsh --version
    if ($LASTEXITCODE -or $sdkVersion -notmatch '0\.8\.0.*9a8afff') { throw "Unexpected NSH SDK: $sdkVersion" }
    Set-Content $stamp $hash
}

if ($env:NSH_BOOTSTRAP_PRUNE_DOWNLOADS -eq '1' -and (Test-Path $archive)) {
    Remove-Item $archive -Force
}

Write-Output $nsh
