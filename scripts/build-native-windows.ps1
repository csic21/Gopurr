param([string]$Output = 'bin/native/windows-amd64', [string]$Version = '', [switch]$Updates)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
if (-not $IsWindows) { throw 'Build the NSH Windows host on Windows x64.' }
$config = Get-Content native/ui/nsh.json -Raw | ConvertFrom-Json
if (-not $Version) { $Version = $config.version }
if ($Version -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$') { throw 'Invalid application version' }
if ($Updates -and (-not $config.updater.github -or -not $config.updater.publicKey)) {
    throw 'native/ui/nsh.json must declare updater.github and updater.publicKey'
}
$stage = [IO.Path]::GetFullPath($Output)
if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
New-Item $stage -ItemType Directory -Force | Out-Null
$env:GOPATH = "$root/.cache/go"
$env:GOMODCACHE = "$root/.cache/mod"
$env:GOCACHE = "$root/.cache/build"
$env:GOTOOLCHAIN = 'go1.27.5'
$env:GOFLAGS = '-tags=with_gvisor'
$iconTool = "$root/.cache/windows-icon.exe"
$previousCgo = $env:CGO_ENABLED
$env:CGO_ENABLED = '0'
$iconBuild = Start-Process -FilePath 'go' -ArgumentList @('build', '-o', $iconTool, './scripts/windows-icon') -NoNewWindow -PassThru
if ($null -eq $previousCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $previousCgo }

$nsh = (& "$PSScriptRoot/bootstrap-nsh-windows.ps1" | Select-Object -Last 1)
if (-not $nsh -or -not (Test-Path $nsh)) { throw 'NSH SDK executable missing' }

& python native/ui/sync-assets.py
if ($LASTEXITCODE) { throw 'Sync NSH assets failed' }

$iconBuild.WaitForExit()
if ($iconBuild.ExitCode -ne 0) { throw 'Build Windows icon helper failed' }
& $iconTool -out "$stage/Gopurr.ico"
if ($LASTEXITCODE) { throw 'Build Windows icon failed' }
# The notification-area icons are explicit light/dark badges, not templates.
& $iconTool -source internal/brand/tray-windows-light.png -sizes '16,20,24,32' -out "$stage/tray-windows-light.ico"
if ($LASTEXITCODE) { throw 'Build light Windows tray icon failed' }
& $iconTool -source internal/brand/tray-windows-dark.png -sizes '16,20,24,32' -out "$stage/tray-windows-dark.ico"
if ($LASTEXITCODE) { throw 'Build dark Windows tray icon failed' }

$options = @('--production', '--output', $stage, '--version', $Version)
if ($Updates) { $options += '--updates' }
& python scripts/standalone-desktop.py @options
if ($LASTEXITCODE) { throw 'Package NSH desktop failed' }
New-Item "$stage/licenses" -ItemType Directory -Force | Out-Null
Copy-Item LICENSE,THIRD_PARTY_NOTICES.md $stage
Copy-Item licenses/* "$stage/licenses" -Recurse -Force
if ($Updates) {
    $app = Get-Content "$stage/nsh/app.json" -Raw | ConvertFrom-Json
    New-Item "$stage/nsh/assets" -ItemType Directory -Force | Out-Null
    @{id=$app.id;version=$Version;name='Gopurr';github=$config.updater.github;publicKey=$config.updater.publicKey} | ConvertTo-Json | Set-Content "$stage/nsh/assets/nsh-updater.json" -Encoding utf8NoBOM
}
@{schema=1;ui='nsh-desktop';backend='desktop-v2';platform='windows-amd64';version=$Version;dataDirectory='Gopurr'} | ConvertTo-Json | Set-Content "$stage/native-build.json" -Encoding utf8NoBOM
Write-Host "Built NSH Windows application: $stage"
