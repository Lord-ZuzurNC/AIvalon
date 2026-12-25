# AIvalon local AIO installer (Windows x64): llama.cpp (CUDA, ROCm, SYCL or CPU build) + roleplay model + launcher.
# Run: powershell -NoProfile -ExecutionPolicy Bypass -File windows_install.ps1
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

# Every download is pinned and checked against its SHA-256 before use, except the Visual C++
# runtime (a moving Microsoft URL), which must carry a valid Microsoft Authenticode signature.
# A malformed pin stops the installer before it downloads anything.
# Keep $LlamaTag and the model pins equal in linux_install.sh.
$LlamaTag      = 'b13710'
# SHA-256 of the llama.cpp $LlamaTag Windows x64 assets (GitHub release asset digests).
$LlamaSha256     = 'bcb60afc6f5d6ef4bb534fc150429d91862a2d1596aa6a7994a03464664593b8' # llama-$LlamaTag-bin-win-cpu-x64.zip
$LlamaCudaSha256 = '97bdaa66c17187efb644b7b517676edbca0a5f364fa2e70edc69fe622f33b727' # llama-$LlamaTag-bin-win-cuda-12.4-x64.zip
$CudartSha256    = '8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6' # cudart-llama-bin-win-cuda-12.4-x64.zip
$LlamaRocmSha256 = '9206d52c60cf63dbc6e5edc996709f0a4b10add5982ecb189c622276fff7fe7e' # llama-$LlamaTag-bin-win-rocm-10.0-x64.zip
$LlamaSyclSha256 = 'ee6d4a09174d683f7cd433e0c7322886e3f9babd287e449bdc9c14a78c76dbc7' # llama-$LlamaTag-bin-win-sycl-x64.zip
# Hugging Face commit of mradermacher/qwen-4b-2507-rp-mahou-GGUF, the model of new installs.
$ModelRevision = 'bf248fe3d0fff5bf834544edb874517664fc7a65'
# SHA-256 (LFS oid) of $ModelFile at $ModelRevision; the file is 2497280128 bytes.
$ModelSha256   = 'f7e4c4619e5db55fe738fe8f9f511adb50540141225cd88afb5c58e7e1c9fe99'
$ModelFile     = 'qwen-4b-2507-rp-mahou.Q4_K_M.gguf'
$ModelSize     = '~2.5 GB'
# Hugging Face commit of bartowski/Qwen2.5-3B-Instruct-GGUF, kept by installs that already have it.
$LegacyModelRevision = 'f302c64a2269a69fb27b2f9473b362f5bb8e78d8'
# SHA-256 (LFS oid) of $LegacyModelFile at $LegacyModelRevision; the file is 1929903264 bytes.
$LegacyModelSha256   = '9c9f56a391a3abbd5b89d0245bf6106081bcc3173119d4229235dd9d23253f94'
$LegacyModelFile     = 'Qwen2.5-3B-Instruct-Q4_K_M.gguf'
$LlamaBaseUrl  = "https://github.com/ggml-org/llama.cpp/releases/download/$LlamaTag"
$ModelUrl      = "https://huggingface.co/mradermacher/qwen-4b-2507-rp-mahou-GGUF/resolve/$ModelRevision/$ModelFile"
$LegacyModelUrl = "https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF/resolve/$LegacyModelRevision/$LegacyModelFile"
# The AIvalon archive itself isn't a GitHub Release asset -- it's committed
# straight into the repo's /dist/ and served via raw.githubusercontent.com,
# pinned to this tag so it matches whatever windows_install.ps1 version is running.
$AivalonTag = 'v0.5.2-beta.2'
# SHA-256 of dist/aivalon-windows-x64.zip at $AivalonTag; TestInstallerPins checks it against dist/.
$AivalonSha256 = '81f452df8d778da77fc7a7d4cd5bec67f6b3492b00c1503f38a4dd140eba7810'
$AivalonUrl = "https://raw.githubusercontent.com/Lord-ZuzurNC/AIvalon/$AivalonTag/dist/aivalon-windows-x64.zip"

function Step([string]$msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Fail([string]$msg) {
    Write-Host "`nERROR: $msg`nInstall NOT complete." -ForegroundColor Red
    exit 1
}
function FileSha256([string]$path) { (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() }
# Deletes the file on mismatch, so a re-run downloads it again.
function Verify([string]$path, [string]$want) {
    $got = FileSha256 $path
    if ($got -cne $want) {
        Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
        Fail "SHA-256 mismatch for $(Split-Path -Leaf $path): got $got, expected $want. The file was deleted."
    }
}
foreach ($pin in 'LlamaSha256', 'LlamaCudaSha256', 'CudartSha256', 'LlamaRocmSha256', 'LlamaSyclSha256', 'ModelSha256', 'LegacyModelSha256', 'AivalonSha256') {
    if ((Get-Variable -Name $pin -ValueOnly) -cnotmatch '^[0-9a-f]{64}$') { Fail "$pin is not set in this installer, so it cannot verify its downloads." }
}
foreach ($pin in 'ModelRevision', 'LegacyModelRevision') {
    if ((Get-Variable -Name $pin -ValueOnly) -cnotmatch '^[0-9a-f]{40}$') { Fail "$pin is not set in this installer." }
}
# Single-quoted PowerShell literal, for writing paths into the launcher.
function Quote([string]$s) { "'" + ($s -replace "'", "''") + "'" }

# GPU builds to try, most specific first. Files: the llama.cpp archive first, then its runtime archives.
# Detection only picks candidates: a build is kept only if its own llama-server --list-devices sees the GPU.
function GpuBuilds {
    $names = @()
    try { $names = @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction Stop | ForEach-Object { [string]$_.Name }) }
    catch { Write-Host "GPU detection unavailable ($($_.Exception.Message)); using the CPU build." }
    $builds = @()
    if ($names -match 'NVIDIA') {
        # The CUDA 12.4 build needs a driver that supports CUDA 12.4 or newer.
        $smi = ''
        try { if (Get-Command nvidia-smi -ErrorAction SilentlyContinue) { $smi = (& nvidia-smi 2>$null | Out-String) } } catch { }
        if ($smi -match 'CUDA Version:\s*(\d+)\.(\d+)' -and [version]"$($Matches[1]).$($Matches[2])" -ge [version]'12.4') {
            $builds += @{ Name = 'CUDA 12.4'; Device = 'CUDA'; Files = [ordered]@{
                "llama-$LlamaTag-bin-win-cuda-12.4-x64.zip" = $LlamaCudaSha256
                'cudart-llama-bin-win-cuda-12.4-x64.zip' = $CudartSha256 } }
        } else { Write-Host 'NVIDIA GPU found, but nvidia-smi reports no driver for CUDA 12.4 or newer; skipping the CUDA build.' }
    }
    # shortcut: generic "Radeon Graphics" iGPUs are skipped; named iGPUs (780M...) rely on the --list-devices probe.
    if ($names | Where-Object { $_ -match 'Radeon' -and $_ -notmatch '^AMD Radeon(\(TM\))? Graphics$' }) {
        $builds += @{ Name = 'ROCm 10.0'; Device = 'ROCm'; Files = [ordered]@{ "llama-$LlamaTag-bin-win-rocm-10.0-x64.zip" = $LlamaRocmSha256 } }
    }
    if ($names -match '^Intel.*(Arc|Iris\(R\) Xe)') {
        $builds += @{ Name = 'SYCL'; Device = 'SYCL'; Files = [ordered]@{ "llama-$LlamaTag-bin-win-sycl-x64.zip" = $LlamaSyclSha256 } }
    }
    $builds
}

# True when llama-server exits 0 within a minute and lists a $device device (CUDA0:, ROCm0:, SYCL0:).
function DevicesFound([string]$bin, [string]$device) {
    $out = Join-Path $TmpDir 'list-devices.out'
    try {
        $p = Start-Process -FilePath $bin -ArgumentList '--list-devices' -WorkingDirectory (Split-Path $bin) -NoNewWindow -PassThru `
            -RedirectStandardOutput $out -RedirectStandardError "$out.err"
        $null = $p.Handle  # keeps ExitCode readable after WaitForExit
        if (-not $p.WaitForExit(60000)) { $p.Kill(); return $false }
        $text = [string](Get-Content -LiteralPath $out -Raw) + [string](Get-Content -LiteralPath "$out.err" -Raw)
        return ($p.ExitCode -eq 0 -and $text -match "(?m)^\s*$device\d+:")
    } catch { return $false }
}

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
    # 2. llama.cpp needs the Visual C++ 2015-2022 runtime, which a fresh Windows lacks.
    #    Installed first: the GPU device probe below runs llama-server.
    $sys32 = Join-Path $env:SystemRoot 'System32'
    if ((Test-Path (Join-Path $sys32 'vcruntime140_1.dll')) -and (Test-Path (Join-Path $sys32 'msvcp140.dll'))) {
        Write-Host 'Visual C++ runtime: present.'
    } else {
        Step 'Installing the Microsoft Visual C++ runtime (Windows will ask for permission)'
        $vcRedist = Join-Path $TmpDir 'vc_redist.x64.exe'
        try { Invoke-WebRequest -Uri 'https://aka.ms/vs/17/release/vc_redist.x64.exe' -OutFile $vcRedist -UseBasicParsing }
        catch { Fail "Download of the Visual C++ runtime failed: $($_.Exception.Message)" }
        # Run it only if Windows validates its Authenticode signature and Microsoft signed it.
        $sig = Get-AuthenticodeSignature -LiteralPath $vcRedist
        if ($sig.Status -ne 'Valid' -or -not $sig.SignerCertificate -or
            $sig.SignerCertificate.Subject -notmatch '(^|,\s*)O=Microsoft Corporation(,|$)') {
            Remove-Item -LiteralPath $vcRedist -Force -ErrorAction SilentlyContinue
            Fail "The Visual C++ runtime download is not validly signed by Microsoft (status: $($sig.Status), signer: $($sig.SignerCertificate.Subject)). It was deleted and not run."
        }
        try { $proc = Start-Process -FilePath $vcRedist -ArgumentList '/install', '/passive', '/norestart' -Verb RunAs -Wait -PassThru }
        catch { Fail "The Visual C++ runtime was not installed ($($_.Exception.Message)). Install it from https://aka.ms/vs/17/release/vc_redist.x64.exe and re-run this installer." }
        # 1638: a newer version is already installed; 3010: installed, restart pending.
        if ($proc.ExitCode -notin 0, 1638, 3010) {
            Fail "The Visual C++ runtime installer exited with code $($proc.ExitCode). Install it from https://aka.ms/vs/17/release/vc_redist.x64.exe and re-run this installer."
        }
        Write-Host 'Visual C++ runtime: installed.'
    }

    # 3. llama.cpp: try each detected GPU build, then the CPU build. Each is downloaded, verified and
    #    extracted to a stage; the old install is replaced only once a build is accepted.
    #    A SHA-256 mismatch always stops the installer; any other GPU problem falls back to the next build.
    $llamaDir = Join-Path $InstallDir 'llama.cpp'
    # Stage next to the target: Move-Item cannot move a folder across volumes (%TEMP% on C:, install on D:).
    # GUID names are this run's own, so cleanup never touches a folder the user or another run made.
    $runId = [guid]::NewGuid().ToString('N')
    $stage = Join-Path $InstallDir ".llama.cpp-$runId.new"
    $backup = Join-Path $InstallDir ".llama.cpp-$runId.old"
    $cpuBuild = @{ Name = 'CPU'; Files = [ordered]@{ "llama-$LlamaTag-bin-win-cpu-x64.zip" = $LlamaSha256 } }
    $chosen = $null
    foreach ($build in @(GpuBuilds) + $cpuBuild) {
        $asset = @($build.Files.Keys)[0]
        Step "Downloading llama.cpp $LlamaTag ($($build.Name) build)"
        $err = $null
        try {
            foreach ($file in $build.Files.Keys) {
                $zip = Join-Path $TmpDir $file
                try { Invoke-WebRequest -Uri "$LlamaBaseUrl/$file" -OutFile $zip -UseBasicParsing }
                catch { throw "download of $LlamaBaseUrl/$file failed: $($_.Exception.Message)" }
                Verify $zip $build.Files[$file]
            }
            New-Item -ItemType Directory -Path $stage | Out-Null
            Expand-Archive -LiteralPath (Join-Path $TmpDir $asset) -DestinationPath $stage
            $newBin = Get-ChildItem -LiteralPath $stage -Recurse -File -Filter 'llama-server.exe' | Select-Object -First 1
            if (-not $newBin) { throw "llama-server.exe not found inside $asset (archive layout changed?)" }
            # Runtime DLLs (cudart) go next to llama-server.exe, where Windows looks for them.
            foreach ($file in (@($build.Files.Keys) | Select-Object -Skip 1)) {
                Expand-Archive -LiteralPath (Join-Path $TmpDir $file) -DestinationPath $newBin.DirectoryName -Force
            }
            if ($build.Device) {
                Write-Host "Checking that llama-server sees a $($build.Device) device..."
                if (-not (DevicesFound $newBin.FullName $build.Device)) { throw "llama-server --list-devices found no usable $($build.Device) device or runtime" }
            }
            $binRel = $newBin.FullName.Substring($stage.Length).TrimStart('\')
            $chosen = $build
        } catch { $err = $_.Exception.Message }
        if ($chosen) { break }
        if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
        if (-not $build.Device) { Fail "Installing $asset failed: $err" }
        Write-Warning "The $($build.Name) build is not usable here ($err). Trying the next build."
    }

    Step "Installing the llama.cpp $($chosen.Name) build into $llamaDir"
    $err = $null
    try {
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
    if ($err) { Fail "Moving llama.cpp into $llamaDir failed: $err" }
    if (Test-Path -LiteralPath $backup) {
        try { Remove-Item -LiteralPath $backup -Recurse -Force }
        catch { Write-Warning "Could not remove the previous llama.cpp at ${backup}: $($_.Exception.Message)" }
    }

    $LlamaBinPath = Join-Path $llamaDir $binRel
    Write-Host "llama-server ($($chosen.Name) build): $LlamaBinPath"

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
        Verify $appZip $AivalonSha256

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
    # An existing install (it has aivalon.db) with the legacy model and without the new one keeps it.
    if ((Test-Path -LiteralPath (Join-Path $InstallDir 'aivalon.db')) -and
        -not (Test-Path -LiteralPath (Join-Path $modelsDir $ModelFile)) -and
        (Test-Path -LiteralPath (Join-Path $modelsDir $LegacyModelFile) -PathType Leaf)) {
        $ModelFile = $LegacyModelFile; $ModelSha256 = $LegacyModelSha256; $ModelUrl = $LegacyModelUrl; $ModelSize = '~2 GB'
    }
    $modelPath = Join-Path $modelsDir $ModelFile
    Step "Downloading model $ModelFile ($ModelSize)"
    New-Item -ItemType Directory -Force -Path $modelsDir | Out-Null
    if ((Test-Path -LiteralPath $modelPath -PathType Leaf) -and ((FileSha256 $modelPath) -ceq $ModelSha256)) {
        Write-Host 'Already present and verified, skipping.'
    } else {
        # A mismatching existing model stays in place until the new download is verified.
        if (Test-Path -LiteralPath $modelPath) { Write-Host 'The existing model does not match the pinned SHA-256; downloading it again.' }
        try { Invoke-WebRequest -Uri $ModelUrl -OutFile "$modelPath.part" -UseBasicParsing }
        catch { Fail "Model download failed: $($_.Exception.Message). Re-run the installer to retry." }
        Verify "$modelPath.part" $ModelSha256
        try { Move-Item -Force -LiteralPath "$modelPath.part" -Destination $modelPath }
        catch { Fail "Could not move the verified model into place: $($_.Exception.Message)" }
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
