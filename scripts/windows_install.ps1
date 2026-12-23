# AIvalon local AIO installer (Windows x64): llama.cpp CPU build + Qwen2.5-3B model + launcher.
# Run: powershell -NoProfile -ExecutionPolicy Bypass -File windows_install.ps1
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

# Not /releases/latest: that is the stable vX.Y.Z tag, which ships no binaries. The b<N> builds
# are prereleases; the list is newest-first, so the first matching asset is the newest build.
$ReleaseApi = 'https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=30'
$ModelUrl   = 'https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF/resolve/main/Qwen2.5-3B-Instruct-Q4_K_M.gguf'
$ModelFile  = 'Qwen2.5-3B-Instruct-Q4_K_M.gguf'
$AssetRe    = '^llama-b\d+-bin-win-cpu-x64\.zip$'
# The AIvalon archive itself isn't a GitHub Release asset -- it's committed
# straight into the repo's /dist/ and served via raw.githubusercontent.com,
# pinned to this tag so it matches whatever windows_install.ps1 version is running.
$AivalonTag = 'v0.5.1b'
$AivalonUrl = "https://raw.githubusercontent.com/Lord-ZuzurNC/AIvalon/$AivalonTag/dist/aivalon-windows-x64.zip"

function Step([string]$msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Fail([string]$msg) {
    Write-Host "`nERROR: $msg`nInstall NOT complete." -ForegroundColor Red
    exit 1
}
# Single-quoted PowerShell literal, for writing paths into the launcher.
function Quote([string]$s) { "'" + ($s -replace "'", "''") + "'" }

# 1. Install directory
$defaultDir = Join-Path $env:LOCALAPPDATA 'AIvalon'
$InstallDir = Read-Host "Install directory [$defaultDir]"
if ([string]::IsNullOrWhiteSpace($InstallDir)) { $InstallDir = $defaultDir }
try {
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    $InstallDir = (Resolve-Path $InstallDir).Path
    $probe = Join-Path $InstallDir '.write-test'
    Set-Content -Path $probe -Value 'ok'
    Remove-Item $probe
} catch { Fail "Cannot create or write to '$InstallDir': $($_.Exception.Message)" }
Write-Host "Installing into: $InstallDir"
# Windows locks running executables: replacing them would fail halfway and leave a broken install.
$running = Get-Process -Name aivalon, llama-server -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith($InstallDir.TrimEnd('\') + '\', [StringComparison]::OrdinalIgnoreCase) }
if ($running) { Fail "AIvalon is running from $InstallDir. Stop it (aivalon -s), then re-run this installer." }

$TmpDir = Join-Path ([IO.Path]::GetTempPath()) ("aivalon-install-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $TmpDir | Out-Null

try {
    # 2. Resolve latest llama.cpp asset
    Step 'Querying recent llama.cpp releases'
    try { $releases = Invoke-RestMethod -Uri $ReleaseApi -Headers @{ Accept = 'application/vnd.github+json' } }
    catch { Fail "Could not reach the GitHub releases API ($ReleaseApi): $($_.Exception.Message)" }
    $asset = @(foreach ($r in $releases) { $r.assets }) | Where-Object { $_.name -match $AssetRe } | Select-Object -First 1
    if (-not $asset) { Fail "No asset matching $AssetRe in the 30 most recent llama.cpp releases." }
    Write-Host "Found: $($asset.name)"

    # 3. Download + extract (to temp first, so a failure leaves any old install intact)
    Step "Downloading $($asset.name)"
    $zip = Join-Path $TmpDir $asset.name
    try { Invoke-WebRequest -Uri $asset.browser_download_url -OutFile $zip -UseBasicParsing }
    catch { Fail "Download of $($asset.browser_download_url) failed: $($_.Exception.Message)" }

    $llamaDir = Join-Path $InstallDir 'llama.cpp'
    Step "Extracting into $llamaDir"
    # Stage next to the target: Move-Item cannot move a folder across volumes (%TEMP% on C:, install on D:).
    # GUID names are this run's own, so cleanup never touches a folder the user or another run made.
    $runId = [guid]::NewGuid().ToString('N')
    $stage = Join-Path $InstallDir ".llama.cpp-$runId.new"
    $backup = Join-Path $InstallDir ".llama.cpp-$runId.old"
    $err = $null
    try {
        New-Item -ItemType Directory -Path $stage | Out-Null
        Expand-Archive -LiteralPath $zip -DestinationPath $stage
        $newBin = Get-ChildItem -LiteralPath $stage -Recurse -File -Filter 'llama-server.exe' | Select-Object -First 1
        if (-not $newBin) { throw "llama-server.exe not found inside $($asset.name) (archive layout changed?)" }
        $binRel = $newBin.FullName.Substring($stage.Length).TrimStart('\')
        if (Test-Path -LiteralPath $llamaDir) { Move-Item -LiteralPath $llamaDir -Destination $backup }
        try { Move-Item -LiteralPath $stage -Destination $llamaDir }
        catch {
            $moveErr = $_.Exception.Message
            if (Test-Path -LiteralPath $backup) {
                try { Move-Item -LiteralPath $backup -Destination $llamaDir }
                catch { throw "$moveErr; restoring the previous llama.cpp also failed, it is kept in $backup" }
            }
            throw
        }
    } catch { $err = $_.Exception.Message }
    if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
    if ($err) { Fail "Extraction of $($asset.name) failed: $err" }
    if (Test-Path -LiteralPath $backup) {
        try { Remove-Item -LiteralPath $backup -Recurse -Force }
        catch { Write-Warning "Could not remove the previous llama.cpp at ${backup}: $($_.Exception.Message)" }
    }

    $LlamaBinPath = Join-Path $llamaDir $binRel
    Write-Host "llama-server: $LlamaBinPath"

    # 3a. llama.cpp needs the Visual C++ 2015-2022 runtime, which a fresh Windows lacks.
    $sys32 = Join-Path $env:SystemRoot 'System32'
    if ((Test-Path (Join-Path $sys32 'vcruntime140_1.dll')) -and (Test-Path (Join-Path $sys32 'msvcp140.dll'))) {
        Write-Host 'Visual C++ runtime: present.'
    } else {
        Step 'Installing the Microsoft Visual C++ runtime (Windows will ask for permission)'
        $vcRedist = Join-Path $TmpDir 'vc_redist.x64.exe'
        try { Invoke-WebRequest -Uri 'https://aka.ms/vs/17/release/vc_redist.x64.exe' -OutFile $vcRedist -UseBasicParsing }
        catch { Fail "Download of the Visual C++ runtime failed: $($_.Exception.Message)" }
        try { $proc = Start-Process -FilePath $vcRedist -ArgumentList '/install', '/passive', '/norestart' -Verb RunAs -Wait -PassThru }
        catch { Fail "The Visual C++ runtime was not installed ($($_.Exception.Message)). Install it from https://aka.ms/vs/17/release/vc_redist.x64.exe and re-run this installer." }
        # 1638: a newer version is already installed; 3010: installed, restart pending.
        if ($proc.ExitCode -notin 0, 1638, 3010) {
            Fail "The Visual C++ runtime installer exited with code $($proc.ExitCode). Install it from https://aka.ms/vs/17/release/vc_redist.x64.exe and re-run this installer."
        }
        Write-Host 'Visual C++ runtime: installed.'
    }

    # 3b. AIvalon release (aivalon.exe + web\)
    $aivalonExe = Join-Path $InstallDir 'aivalon.exe'
    $webDir = Join-Path $InstallDir 'web'
    $versionFile = Join-Path $InstallDir 'VERSION'
    $installedTag = ''
    if (Test-Path -LiteralPath $versionFile -PathType Leaf) {
        $installedTag = [string](Get-Content -LiteralPath $versionFile -Raw)
    }
    Step "Installing AIvalon $AivalonTag"
    if ((Test-Path -LiteralPath $aivalonExe -PathType Leaf) -and
        (Test-Path -LiteralPath $webDir -PathType Container) -and
        ($installedTag.TrimEnd([char[]]"`r`n") -ceq $AivalonTag)) {
        Write-Host "Already at $AivalonTag, skipping."
    } else {
        $appZip = Join-Path $TmpDir 'aivalon-windows-x64.zip'
        try { Invoke-WebRequest -Uri $AivalonUrl -OutFile $appZip -UseBasicParsing }
        catch { Fail "Download of $AivalonUrl failed: $($_.Exception.Message)" }

        try {
            $appExtract = Join-Path $TmpDir 'aivalon'
            Expand-Archive -Path $appZip -DestinationPath $appExtract -Force
            # Accept both a flat archive and one wrapped in a single top-level folder.
            $appSrc = Get-ChildItem -Path $appExtract -Recurse -Depth 1 -File -Filter 'aivalon.exe' | Select-Object -First 1
        } catch { Fail "Extraction of aivalon-windows-x64.zip failed: $($_.Exception.Message)" }
        if (-not $appSrc -or -not (Test-Path (Join-Path $appSrc.DirectoryName 'web'))) {
            Fail 'aivalon.exe or web\ not found inside aivalon-windows-x64.zip (archive layout changed?).'
        }
        try {
            # Update bundled assets in place and leave the installed uploads tree alone.
            $appWeb = Join-Path $appSrc.DirectoryName 'web'
            $archiveUploads = Join-Path $appWeb 'static\uploads'
            if (Test-Path -LiteralPath $archiveUploads) {
                Remove-Item -LiteralPath $archiveUploads -Recurse -Force
            }
            if (Test-Path -LiteralPath $versionFile) {
                Remove-Item -LiteralPath $versionFile -Force
            }
            Copy-Item -LiteralPath $appWeb -Destination $InstallDir -Recurse -Force
            Copy-Item -LiteralPath $appSrc.FullName -Destination $aivalonExe -Force
            Set-Content -LiteralPath $versionFile -Value $AivalonTag -Encoding ASCII
        } catch { Fail "Could not install AIvalon into ${InstallDir}: $($_.Exception.Message)" }
    }

    # 4. Model (kept as .part until complete; no resume in Invoke-WebRequest, re-run restarts it)
    $modelsDir = Join-Path $InstallDir 'models'
    $modelPath = Join-Path $modelsDir $ModelFile
    Step "Downloading model $ModelFile (~2 GB)"
    New-Item -ItemType Directory -Force -Path $modelsDir | Out-Null
    if (Test-Path $modelPath) {
        Write-Host 'Already present, skipping.'
    } else {
        try {
            Invoke-WebRequest -Uri $ModelUrl -OutFile "$modelPath.part" -UseBasicParsing
            Move-Item -Force -Path "$modelPath.part" -Destination $modelPath
        } catch { Fail "Model download failed: $($_.Exception.Message). Re-run the installer to retry." }
    }

    # 5. Launcher
    $launcher = Join-Path $InstallDir 'run-aivalon.ps1'
    Step "Writing launcher $launcher"
    $launcherBody = @"
`$ErrorActionPreference = 'Stop'
`$InstallDir = $(Quote $InstallDir)
`$env:AIVALON_LLAMA_BIN = $(Quote $LlamaBinPath)
`$env:AIVALON_LLAMA_MODELS_DIR = $(Quote $modelsDir)
`$env:AIVALON_ADDR = '127.0.0.1:4140'
`$env:AIVALON_DB = $(Quote (Join-Path $InstallDir 'aivalon.db'))
if (`$null -eq `$env:AIVALON_OPEN_BROWSER) { `$env:AIVALON_OPEN_BROWSER = '1' }
`$exe = Join-Path `$InstallDir 'aivalon.exe'
if (-not (Test-Path `$exe)) {
    Write-Host "ERROR: AIvalon binary missing at `${exe}: the install is incomplete or damaged. Re-run the AIvalon installer." -ForegroundColor Red
    Read-Host 'Press Enter to close'
    exit 1
}
Set-Location `$InstallDir  # aivalon resolves web\static relative to the working directory
& `$exe @args
exit `$LASTEXITCODE
"@
    try { Set-Content -Path $launcher -Value $launcherBody -Encoding UTF8 }
    catch { Fail "Could not write ${launcher}: $($_.Exception.Message)" }

    # Put the configured launcher on the user's Path via a shim.
    $binDir = Join-Path $InstallDir 'bin'
    New-Item -ItemType Directory -Force -Path $binDir | Out-Null
    $shim = @'
@echo off
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0..\run-aivalon.ps1" %*
'@
    Set-Content -LiteralPath (Join-Path $binDir 'aivalon.cmd') -Value $shim -Encoding ASCII
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $pathEntries = @($userPath -split ';' | Where-Object { $_ })
    $binOnPath = $pathEntries | Where-Object {
        [Environment]::ExpandEnvironmentVariables($_.Trim().Trim('"')).TrimEnd('\') -eq $binDir
    }
    if (-not $binOnPath) {
        [Environment]::SetEnvironmentVariable('Path', (($pathEntries + $binDir) -join ';'), 'User')
    }

    # 6. Optional desktop shortcut
    $ans = Read-Host 'Create a desktop shortcut? [y/N]'
    if ($ans -match '^[Yy]$') {
        try {
            $desktop = [Environment]::GetFolderPath('Desktop')
            $lnkPath = Join-Path $desktop 'AIvalon.lnk'
            $shell = New-Object -ComObject WScript.Shell
            $lnk = $shell.CreateShortcut($lnkPath)
            $lnk.TargetPath = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
            $lnk.Arguments = "-NoProfile -ExecutionPolicy Bypass -File `"$launcher`""
            $lnk.WorkingDirectory = $InstallDir
            $lnk.Save()
            Write-Host "Shortcut: $lnkPath"
        } catch { Fail "Could not create desktop shortcut: $($_.Exception.Message) (everything else is installed)." }
    }

    Step 'Done'
    Write-Host 'Open a new terminal and run aivalon. Your browser will open automatically.'
} finally {
    Remove-Item -Recurse -Force $TmpDir -ErrorAction SilentlyContinue
}
