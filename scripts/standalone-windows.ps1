param(
    [ValidateSet('lab', 'production', 'release')]
    [string]$Mode = 'lab',
    [string]$NshPath = '',
    [switch]$SkipInstaller
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$root = Split-Path $PSScriptRoot -Parent
Set-Location $root

if (-not $IsWindows) {
    throw 'Build the pure-TSX standalone Windows package on Windows x64.'
}

$env:GOPATH = "$root\.cache\go"
$env:GOMODCACHE = "$root\.cache\mod"
$env:GOCACHE = "$root\.cache\build"
$env:GOTOOLCHAIN = 'go1.27.5'
$env:GOFLAGS = '-tags=with_gvisor'

$baseConfig = Get-Content native/ui/nsh.json -Raw | ConvertFrom-Json
$version = [string]$baseConfig.version
if ($version -notmatch '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$') {
    throw "Invalid application version in native/ui/nsh.json: $version"
}

switch ($Mode) {
    'lab' {
        $profile = 'lab'
        $outDir = Join-Path $root '.cache\lab-out-windows'
        $pkgId = 'io.github.gopurr.stdio.lab'
        $pkgName = 'GopurrLab'
        $packageOptions = @()
    }
    'production' {
        $profile = 'production'
        $outDir = Join-Path $root '.cache\production-out-windows'
        $pkgId = 'io.github.gopurr.app'
        $pkgName = 'Gopurr'
        $packageOptions = @()
    }
    'release' {
        $profile = 'production'
        $outDir = Join-Path $root '.cache\release-windows'
        $pkgId = 'io.github.gopurr.app'
        $pkgName = 'Gopurr'
        # Keep native/ui/nsh.json's id as the shared updater manifestId;
        # --id sets the Windows installation app.json id.
        $packageOptions = @('--id', $pkgId, '--name', $pkgName)
        if (-not $baseConfig.updater -or -not $baseConfig.updater.publicKey -or -not $baseConfig.updater.github) {
            throw 'native/ui/nsh.json must declare updater.github and updater.publicKey for release mode'
        }
    }
}

$nsh = $NshPath
if (-not $nsh) {
    $nsh = (& "$PSScriptRoot\bootstrap-nsh-windows.ps1" | Select-Object -Last 1)
}
if (-not $nsh -or -not (Test-Path $nsh)) {
    throw "NSH SDK executable missing: $nsh"
}

& python native/ui/sync-assets.py
if ($LASTEXITCODE) { throw 'Sync NSH assets failed' }

$stage = Join-Path $root ".cache\standalone-windows-$Mode"
if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
New-Item $stage -ItemType Directory -Force | Out-Null
New-Item $outDir -ItemType Directory -Force | Out-Null

# Build the Go backend over stdio without -trimpath so debug/buildinfo keeps
# -ldflags for packager version verification.
#
# Console subsystem note: NSH 0.12 spawns child processes with
# CREATE_NO_WINDOW | CREATE_SUSPENDED (nsh-core/src/runtime/process.rs), so
# the default console subsystem does not flash a window and reliably inherits
# anonymous stdin/stdout/stderr pipe handles (and keeps --version/--mcp usable
# from terminals). Verify handle inheritance on Windows before ever adding
# -H=windowsgui to standalone builds.
$backendExe = Join-Path $stage 'gopurr-desktop.exe'
$ldflags = "-s -w -X main.standaloneProfile=$profile -X gopurr/internal/buildinfo.Version=$version"
$previousCgo = $env:CGO_ENABLED
$env:CGO_ENABLED = '0'
try {
    & go build -tags with_gvisor -ldflags $ldflags -o $backendExe .
    if ($LASTEXITCODE) { throw 'Build Go stdio backend failed' }
} finally {
    if ($null -eq $previousCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $previousCgo }
}

foreach ($entry in @('src', 'assets', 'theme.json', 'Standalone.tsx')) {
    Copy-Item (Join-Path $root "native/ui/$entry") -Destination $stage -Recurse -Force
}
Copy-Item (Join-Path $root 'LICENSE') -Destination $stage -Force
Copy-Item (Join-Path $root 'THIRD_PARTY_NOTICES.md') -Destination $stage -Force

if ($Mode -eq 'release') {
    $buildFlag = Join-Path $stage 'src/desktop/standalone-build.ts'
    Set-Content -Path $buildFlag -Value "export const signedUpdates = true;`n" -Encoding utf8NoBOM
}

# Overlay nsh.json in staging only.
$config = Get-Content native/ui/nsh.json -Raw | ConvertFrom-Json
if (-not ($config.PSObject.Properties.Name -contains 'windows')) {
    $config | Add-Member -NotePropertyName 'windows' -NotePropertyValue ([pscustomobject]@{})
}
$config.windows | Add-Member -NotePropertyName 'assets' -NotePropertyValue @('gopurr-desktop.exe', 'LICENSE', 'THIRD_PARTY_NOTICES.md') -Force
$config | Add-Member -NotePropertyName 'singleInstance' -NotePropertyValue $true -Force
$config | Add-Member -NotePropertyName 'schemes' -NotePropertyValue @('gopurr', 'clash') -Force
$config.capabilities | Add-Member -NotePropertyName 'picker' -NotePropertyValue $true -Force
$config.capabilities | Add-Member -NotePropertyName 'clipboard' -NotePropertyValue $true -Force
# NSH omits ProgramData from its default child environment; applications.Discover
# needs it for all-users Start Menu entries.
$config.capabilities | Add-Member -NotePropertyName 'process' -NotePropertyValue ([pscustomobject]@{
    env = @('ProgramData', 'GOPURR_HOME', 'GOPURR_NATIVE_HOME', 'GOPURR_AUTOSTART', 'GOPURR_BACKEND_MEM_LIMIT_MB')
}) -Force
$config | Add-Member -NotePropertyName 'application' -NotePropertyValue ([pscustomobject]@{ quitMode = 'explicit' }) -Force
$config.window | Add-Member -NotePropertyName 'closeOnPress' -NotePropertyValue $false -Force
$config.window | Add-Member -NotePropertyName 'defaultSize' -NotePropertyValue ([pscustomobject]@{ width = 1060; height = 720 }) -Force
$config.window | Add-Member -NotePropertyName 'minSize' -NotePropertyValue ([pscustomobject]@{ width = 840; height = 560 }) -Force

if ($Mode -ne 'release') {
    $config | Add-Member -NotePropertyName 'name' -NotePropertyValue $pkgName -Force
    $config | Add-Member -NotePropertyName 'id' -NotePropertyValue $pkgId -Force
    if ($config.PSObject.Properties.Name -contains 'updater') {
        $config.PSObject.Properties.Remove('updater')
    }
}

$stagedConfig = Join-Path $stage 'nsh.json'
$config | ConvertTo-Json -Depth 16 | Set-Content -Path $stagedConfig -Encoding utf8NoBOM

# Package the pure-TSX standalone bundle with NSH's Link Kit runner.
# Do NOT invoke Inno Setup (Gopurr.iss): it force-closes proxy owners and
# changes the uninstall registry key away from io.github.gopurr.app.
$entry = Join-Path $stage 'Standalone.tsx'
& $nsh package --target windows @packageOptions $entry -o $outDir
if ($LASTEXITCODE) { throw 'nsh package --target windows failed' }

$appDir = Join-Path $outDir $pkgName
if (-not (Test-Path $appDir)) {
    throw "Expected packaged output directory missing: $appDir"
}
# Do NOT create symlinks on Windows: nsh-updater fails non-admin symlink
# creation (ERROR_PRIVILEGE_NOT_HELD). Keep gopurr-desktop.exe under nsh\assets\.
foreach ($rel in @("$pkgName.exe", 'nsh\bundle.nshc', 'nsh\app.json', 'nsh\capabilities.json', 'nsh\assets\gopurr-desktop.exe')) {
    if (-not (Test-Path (Join-Path $appDir $rel))) {
        throw "Missing standalone Windows artifact: $rel"
    }
}

if (Test-Path (Join-Path $root 'licenses')) {
    Copy-Item (Join-Path $root 'licenses') -Destination (Join-Path $appDir 'licenses') -Recurse -Force
}

if ($Mode -eq 'lab') {
    Write-Host "Built standalone Windows lab bundle (skipping NSIS installer so HKCU io.github.gopurr.app is untouched): $appDir"
    return
}

# Validate nsh-updater metadata before wrapping release artifacts.
if ($Mode -eq 'release') {
    $packagedApp = Get-Content (Join-Path $appDir 'nsh\app.json') -Raw | ConvertFrom-Json
    $packagedFeed = Get-Content (Join-Path $appDir 'nsh\assets\nsh-updater.json') -Raw | ConvertFrom-Json
    if (
        $packagedApp.id -ne $pkgId -or
        $packagedFeed.id -ne $pkgId -or
        $packagedFeed.manifestId -ne $baseConfig.id -or
        $packagedFeed.version -ne $version -or
        $packagedFeed.github -ne $baseConfig.updater.github -or
        $packagedFeed.publicKey -ne $baseConfig.updater.publicKey
    ) {
        throw 'Packaged Windows nsh-updater.json does not match native/ui/nsh.json release metadata'
    }
}

if ($SkipInstaller) {
    Write-Host "Built standalone Windows directory (installer/archive skipped): $appDir"
    return
}

# Ensure Gopurr.ico exists at the payload root for native/windows/installer.nsi.
$rootIcon = Join-Path $appDir 'Gopurr.ico'
$nshIcon = Join-Path $appDir 'nsh\icon.ico'
if (-not (Test-Path $rootIcon)) {
    if (Test-Path $nshIcon) {
        Copy-Item $nshIcon -Destination $rootIcon -Force
    } else {
        throw "Missing application icon ($nshIcon)"
    }
}

# Locate or download pinned NSIS 3.13 (same contract as package-native-windows.ps1).
$nsisCache = "$root\.cache\nsis"
$compiler = @('C:/Program Files (x86)/NSIS/makensis.exe', 'C:/Program Files/NSIS/makensis.exe') | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $compiler -and (Test-Path $nsisCache)) {
    $found = Get-ChildItem $nsisCache -Filter makensis.exe -Recurse -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($found) { $compiler = $found.FullName }
}
if (-not $compiler) {
    New-Item $nsisCache -ItemType Directory -Force | Out-Null
    & curl.exe -fsSL --retry 3 -o "$nsisCache/nsis-3.13.zip" 'https://downloads.sourceforge.net/project/nsis/NSIS%203/3.13/nsis-3.13.zip'
    if ($LASTEXITCODE) { throw 'Download pinned NSIS failed' }
    if ((Get-FileHash "$nsisCache/nsis-3.13.zip" -Algorithm SHA256).Hash.ToLowerInvariant() -ne 'ba63dffc4410ee89193e1cb5a41989991bd77c61068da17e3156d136b7b0b3d8') {
        throw 'NSIS checksum mismatch'
    }
    Expand-Archive "$nsisCache/nsis-3.13.zip" $nsisCache -Force
    $found = Get-ChildItem $nsisCache -Filter makensis.exe -Recurse | Select-Object -First 1
    if (-not $found) { throw 'makensis.exe missing from NSIS archive' }
    $compiler = $found.FullName
}

$checkScript = [IO.Path]::GetFullPath((Join-Path $root 'native/windows/check-installer-processes.ps1'))
$installerScript = [IO.Path]::GetFullPath((Join-Path $root 'native/windows/installer.nsi'))
$installer = Join-Path $outDir "gopurr-setup-$version-amd64.exe"
$generator = Join-Path $outDir 'emit-native-uninstaller.exe'
$uninstaller = Join-Path $appDir 'Uninstall.exe'

# Emit the graceful NSIS uninstaller into the payload before archiving.
& $compiler /V2 "/DPAYLOAD=$appDir" "/DOUTPUT=$generator" "/DVERSION=$version" "/DCHECK_SCRIPT=$checkScript" "/DEMIT_UNINSTALLER=$uninstaller" $installerScript
if ($LASTEXITCODE) { throw 'Build standalone Windows uninstaller generator failed' }
try {
    $emitted = Start-Process $generator -ArgumentList '/S' -PassThru -Wait
    if ($emitted.ExitCode -ne 0 -or -not (Test-Path $uninstaller)) {
        throw 'Generate standalone Windows uninstaller failed'
    }
} finally {
    Remove-Item $generator -Force -ErrorAction SilentlyContinue
}

if (Test-Path $installer) { throw "Refusing to overwrite installer: $installer" }
& $compiler /V2 "/DPAYLOAD=$appDir" "/DOUTPUT=$installer" "/DVERSION=$version" "/DCHECK_SCRIPT=$checkScript" $installerScript
if ($LASTEXITCODE) { throw 'Build standalone Windows NSIS installer failed' }

if ($Mode -eq 'release') {
    & go run ./scripts/package-native-windows -app $appDir -out $outDir -config native/ui/nsh.json -release
    if ($LASTEXITCODE) { throw 'Package standalone Windows update archive failed' }
} else {
    & go run ./scripts/package-native-windows -app $appDir -config native/ui/nsh.json
    if ($LASTEXITCODE) { throw 'Validate standalone Windows payload failed' }
}

Write-Host "Packaged standalone Windows ($Mode): $installer"
