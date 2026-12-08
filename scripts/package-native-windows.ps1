param([string]$App = 'bin/native/windows-amd64', [string]$Output = 'dist/native-windows-amd64', [switch]$Release)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
$appPath = [IO.Path]::GetFullPath($App)
$outPath = [IO.Path]::GetFullPath($Output)
$config = Get-Content mygo.json -Raw | ConvertFrom-Json
New-Item $outPath -ItemType Directory -Force | Out-Null
$cache = "$root/.cache/nsis"
$compiler = @('C:/Program Files (x86)/NSIS/makensis.exe','C:/Program Files/NSIS/makensis.exe',"$env:LOCALAPPDATA/mygo/nsis-3.13/Bin/makensis.exe","$env:LOCALAPPDATA/mygo/nsis-3.13/makensis.exe") | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $compiler -and (Test-Path $cache)) {
    $foundCompiler = Get-ChildItem $cache -Filter makensis.exe -Recurse -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($foundCompiler) { $compiler = $foundCompiler.FullName }
}
if (-not $compiler) {
    New-Item $cache -ItemType Directory -Force | Out-Null
    & gh release download nsis-3.13 --repo egoist/mygo --pattern nsis-3.13.zip --output "$cache/nsis-3.13.zip" --clobber
    if ($LASTEXITCODE) { throw 'Download pinned NSIS failed' }
    if ((Get-FileHash "$cache/nsis-3.13.zip" -Algorithm SHA256).Hash.ToLowerInvariant() -ne 'ba63dffc4410ee89193e1cb5a41989991bd77c61068da17e3156d136b7b0b3d8') { throw 'NSIS checksum mismatch' }
    Expand-Archive "$cache/nsis-3.13.zip" $cache -Force
    $foundCompiler = Get-ChildItem $cache -Filter makensis.exe -Recurse | Select-Object -First 1
    if (-not $foundCompiler) { throw 'makensis.exe missing from NSIS archive' }
    $compiler = $foundCompiler.FullName
}
$installer = Join-Path $outPath "gopurr-setup-$($config.version)-amd64.exe"
$checkScript = [IO.Path]::GetFullPath((Join-Path $root 'native/windows/check-installer-processes.ps1'))
$installerScript = [IO.Path]::GetFullPath((Join-Path $root 'native/windows/installer.nsi'))
if (Test-Path $installer) { throw "Refusing to overwrite installer: $installer" }
# An in-app update must replace the old mygo uninstaller too: that one can
# force-stop every process in the directory. Generate the graceful NSH
# uninstaller without installing anything on this builder.
$generator = Join-Path $outPath 'emit-native-uninstaller.exe'
$uninstaller = Join-Path $appPath 'Uninstall.exe'
& $compiler /V2 "/DPAYLOAD=$appPath" "/DOUTPUT=$generator" "/DVERSION=$($config.version)" "/DCHECK_SCRIPT=$checkScript" "/DEMIT_UNINSTALLER=$uninstaller" $installerScript
if ($LASTEXITCODE) { throw 'Build NSH uninstaller generator failed' }
try {
    $emitted = Start-Process $generator -ArgumentList '/S' -PassThru -Wait
    if ($emitted.ExitCode -ne 0 -or -not (Test-Path $uninstaller)) { throw 'Generate NSH update uninstaller failed' }
} finally { Remove-Item $generator -Force -ErrorAction SilentlyContinue }

if ($Release) {
    if (-not $env:MYGO_UPDATER_PRIVATE_KEY) { throw 'Signing requires MYGO_UPDATER_PRIVATE_KEY' }
    function Format-WinArg([string]$Arg) {
        if ($Arg -ne '' -and $Arg -notmatch '[\s"]') { return $Arg }
        $escaped = $Arg -replace '(\\*)"', '$1$1\"' -replace '(\\+)$', '$1$1'
        return '"' + $escaped + '"'
    }
    $logDir = "$root/.cache/win-package-logs"
    New-Item $logDir -ItemType Directory -Force | Out-Null
    $nsisOut = Join-Path $logDir 'nsis.stdout.log'
    $nsisErr = Join-Path $logDir 'nsis.stderr.log'
    $signOut = Join-Path $logDir 'sign.stdout.log'
    $signErr = Join-Path $logDir 'sign.stderr.log'
    Remove-Item $nsisOut, $nsisErr, $signOut, $signErr -Force -ErrorAction SilentlyContinue

    $nsisArgs = (@('/V2', "/DPAYLOAD=$appPath", "/DOUTPUT=$installer", "/DVERSION=$($config.version)", "/DCHECK_SCRIPT=$checkScript", $installerScript) | ForEach-Object { Format-WinArg $_ }) -join ' '
    $signArgs = (@('run', './scripts/package-native-windows', '-app', $appPath, '-out', $outPath, '-sign', '-key-env', 'MYGO_UPDATER_PRIVATE_KEY', '-notes', 'docs/release-notes.md') | ForEach-Object { Format-WinArg $_ }) -join ' '
    $nsisProc = Start-Process -FilePath $compiler -ArgumentList $nsisArgs -RedirectStandardOutput $nsisOut -RedirectStandardError $nsisErr -NoNewWindow -PassThru
    $signProc = Start-Process -FilePath 'go' -ArgumentList $signArgs -RedirectStandardOutput $signOut -RedirectStandardError $signErr -NoNewWindow -PassThru
    $nsisProc.WaitForExit()
    $signProc.WaitForExit()
    foreach ($log in @($nsisOut, $nsisErr, $signOut, $signErr)) {
        if (Test-Path $log) {
            $txt = Get-Content $log -Raw
            if ($txt) { Write-Host $txt.TrimEnd() }
        }
    }
    if ($nsisProc.ExitCode -ne 0) { throw 'Build NSH Windows installer failed' }
    if ($signProc.ExitCode -ne 0) { throw 'Sign NSH Windows update failed' }
} else {
    & go run ./scripts/package-native-windows -app $appPath
    if ($LASTEXITCODE) { throw 'NSH Windows payload validation failed' }
    & $compiler /V2 "/DPAYLOAD=$appPath" "/DOUTPUT=$installer" "/DVERSION=$($config.version)" "/DCHECK_SCRIPT=$checkScript" $installerScript
    if ($LASTEXITCODE) { throw 'Build NSH Windows installer failed' }
}
Write-Host "Packaged NSH Windows installer: $installer"
