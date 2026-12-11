param([string]$Output = 'bin/native/windows-amd64', [string]$Version = '', [string]$UpdateFeed = '', [switch]$SkipRust)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
if (-not $IsWindows) { throw 'Build the NSH Windows host on Windows x64.' }
$config = Get-Content mygo.json -Raw | ConvertFrom-Json
if (-not $Version) { $Version = $config.version }
if ($Version -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$') { throw 'Invalid application version' }
if (-not $UpdateFeed) { $UpdateFeed = "https://github.com/$($config.updates.github)/releases/latest/download/update-native-windows-amd64.json" }
$stage = [IO.Path]::GetFullPath($Output)
if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
New-Item $stage -ItemType Directory -Force | Out-Null
$env:GOPATH = "$root/.cache/go"
$env:GOMODCACHE = "$root/.cache/mod"
$env:GOCACHE = "$root/.cache/build"
$env:GOTOOLCHAIN = 'go1.27.5'
$env:GOFLAGS = '-tags=with_gvisor'
$env:CARGO_HOME = "$root/.cache/cargo"
$env:CARGO_TARGET_DIR = "$root/.cache/cargo-target"

$toolchains = @(& rustup toolchain list 2>$null) -join "`n"
if ($LASTEXITCODE -or ($toolchains -notmatch '(?m)^1\.99\.1\b')) {
    & rustup toolchain install 1.99.1 --profile minimal
    if ($LASTEXITCODE) { throw 'Install pinned Rust toolchain failed' }
}

$env:RUSTFLAGS = '-C target-feature=+crt-static'
$env:GOPURR_VERSION = $Version
$env:GOPURR_WINDOWS_ICON = "$stage/Gopurr.ico"
$env:LIBCLANG_PATH = 'C:/Program Files/LLVM/bin'
$env:PATH = "C:/Program Files/LLVM/bin;$env:PATH"

$nsh = (& "$PSScriptRoot/bootstrap-nsh-windows.ps1" | Select-Object -Last 1)
if (-not $nsh -or -not (Test-Path $nsh)) { throw 'NSH SDK executable missing' }

& python native/ui/sync-assets.py
if ($LASTEXITCODE) { throw 'Sync NSH assets failed' }

# Build windows-icon once and emit Gopurr.ico before Cargo build.rs starts.
$iconTool = "$root/.cache/windows-icon.exe"
$previousCgo = $env:CGO_ENABLED
$env:CGO_ENABLED = '0'
try {
    & go build -o $iconTool ./scripts/windows-icon
    if ($LASTEXITCODE) { throw 'Build Windows icon helper failed' }
} finally {
    if ($null -eq $previousCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $previousCgo }
}
& $iconTool -out "$stage/Gopurr.ico"
if ($LASTEXITCODE) { throw 'Build Windows icon failed' }
# The notification-area icons are explicit light/dark badges, not templates.
& $iconTool -source internal/brand/tray-windows-light.png -sizes '16,20,24,32' -out "$stage/tray-windows-light.ico"
if ($LASTEXITCODE) { throw 'Build light Windows tray icon failed' }
& $iconTool -source internal/brand/tray-windows-dark.png -sizes '16,20,24,32' -out "$stage/tray-windows-dark.ico"
if ($LASTEXITCODE) { throw 'Build dark Windows tray icon failed' }

function Format-WinArg([string]$Arg) {
    if ($Arg -ne '' -and $Arg -notmatch '[\s"]') { return $Arg }
    $escaped = $Arg -replace '(\\*)"', '$1$1\"' -replace '(\\+)$', '$1$1'
    return '"' + $escaped + '"'
}

$logDir = "$root/.cache/win-build-logs"
New-Item $logDir -ItemType Directory -Force | Out-Null
function Start-ParallelStep([string]$Name, [string]$Exe, [string[]]$ArgList) {
    $stdout = Join-Path $logDir "$Name.stdout.log"
    $stderr = Join-Path $logDir "$Name.stderr.log"
    Remove-Item $stdout, $stderr -Force -ErrorAction SilentlyContinue
    $argLine = ($ArgList | ForEach-Object { Format-WinArg $_ }) -join ' '
    $proc = Start-Process -FilePath $Exe -ArgumentList $argLine -RedirectStandardOutput $stdout -RedirectStandardError $stderr -NoNewWindow -PassThru
    return [pscustomobject]@{ Name = $Name; Proc = $proc; Stdout = $stdout; Stderr = $stderr }
}

$jobs = @()
$jobs += Start-ParallelStep 'nsh-ui' $nsh @('build', 'native/ui/Windows.tsx', '--release', '--out', "$stage/nsh")

$flags = "-s -w -H=windowsgui -X gopurr/internal/buildinfo.Version=$Version -X github.com/egoist/mygo.production=1 -X github.com/egoist/mygo.packageName=Gopurr -X github.com/egoist/mygo.packageIdentifier=io.github.gopurr.app -X github.com/egoist/mygo.packageURLSchemes=gopurr,clash -X github.com/egoist/mygo.packageVersion=$Version -X gopurr/internal/update.feed=$UpdateFeed -X gopurr/internal/update.publicKey=$($config.updates.publicKey)"
# Preserve Go linker provenance: -trimpath omits -ldflags from build info,
# which prevents the packager from verifying the embedded updater feed/key.
$env:CGO_ENABLED = '0'
try {
    $jobs += Start-ParallelStep 'go-backend' 'go' @('build', '-ldflags', $flags, '-o', "$stage/gopurr-desktop.exe", '.')
} finally {
    if ($null -eq $previousCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $previousCgo }
}

# The frontend's bridge starts gopurr-desktop.exe and speaks its private
# authenticated Unix-socket protocol directly. No Go runtime or C ABI DLL
# is loaded into the UI process.
if (-not $SkipRust) {
    $jobs += Start-ParallelStep 'cargo-host' 'cargo' @('+1.99.1', 'build', '--locked', '--release', '--manifest-path', 'native/windows/Cargo.toml')
}

$failed = @()
foreach ($job in $jobs) {
    $job.Proc.WaitForExit()
    if (Test-Path $job.Stdout) {
        $out = Get-Content $job.Stdout -Raw
        if ($out) { Write-Host $out.TrimEnd() }
    }
    if (Test-Path $job.Stderr) {
        $err = Get-Content $job.Stderr -Raw
        if ($err) { Write-Host $err.TrimEnd() }
    }
    if ($job.Proc.ExitCode -ne 0) {
        $failed += "$($job.Name) (exit $($job.Proc.ExitCode))"
    }
}
if ($failed.Count -gt 0) {
    throw "Parallel Windows build failed: $($failed -join ', ')"
}

& cargo +1.99.1 metadata --locked --format-version 1 --filter-platform x86_64-pc-windows-msvc --manifest-path native/windows/Cargo.toml | Set-Content "$root/.cache/windows-cargo-metadata.json" -Encoding utf8NoBOM
if ($LASTEXITCODE) { throw 'Read locked Rust dependency metadata failed' }
& python scripts/cargo-notices.py --metadata "$root/.cache/windows-cargo-metadata.json" --out "$stage/licenses/rust"
if ($LASTEXITCODE) { throw 'Collect bundled Rust license notices failed' }
Copy-Item "$env:CARGO_TARGET_DIR/release/Gopurr.exe" "$stage/Gopurr.exe"
Copy-Item LICENSE,THIRD_PARTY_NOTICES.md $stage
Copy-Item licenses/* "$stage/licenses" -Recurse -Force
@{schema=1;ui='nsh-desktop';backend='desktop-v2';platform='windows-amd64';version=$Version;updateFeed=$UpdateFeed;updatePublicKey=$config.updates.publicKey;updateEnabled=$true;dataDirectory='Gopurr'} | ConvertTo-Json | Set-Content "$stage/native-build.json" -Encoding utf8NoBOM
Write-Host "Built NSH Windows application: $stage"
