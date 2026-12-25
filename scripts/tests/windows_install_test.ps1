# Offline test for scripts/windows_install.ps1.
# Runs the real installer in child processes with network, prompts, elevation and the
# user Path mocked, against a throwaway sandbox. Nothing outside the sandbox is written.
# Each run's installer copy pins the SHA-256 of the fixtures it serves; the real file is never edited.
# Run: powershell -NoProfile -ExecutionPolicy Bypass -File scripts/tests/windows_install_test.ps1
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne 'Win32NT') { throw 'This test needs Windows PowerShell.' }

$installer = Join-Path $PSScriptRoot '..\windows_install.ps1'
$source = Get-Content -LiteralPath $installer -Raw
if ($source -notmatch "\`$AivalonTag = '([^']+)'") { throw 'Cannot find $AivalonTag in windows_install.ps1' }
$tag = $Matches[1]
if ($source -notmatch "\`$LlamaTag\s*=\s*'([^']+)'") { throw 'Cannot find $LlamaTag in windows_install.ps1' }
$llamaTag = $Matches[1]
$llamaAsset = "llama-$llamaTag-bin-win-cpu-x64.zip"
$modelRevision = '0123456789abcdef0123456789abcdef01234567'  # fixture commit, any 40-hex value
$llamaBase = "https://github.com/ggml-org/llama.cpp/releases/download/$llamaTag"
$llamaUrl = "$llamaBase/$llamaAsset"
# GPU build fixtures: key -> (pin name, exact pinned URL).
$gpuAssets = [ordered]@{
    cuda   = @('LlamaCudaSha256', "$llamaBase/llama-$llamaTag-bin-win-cuda-12.4-x64.zip")
    cudart = @('CudartSha256', "$llamaBase/cudart-llama-bin-win-cuda-12.4-x64.zip")
    rocm   = @('LlamaRocmSha256', "$llamaBase/llama-$llamaTag-bin-win-rocm-10.0-x64.zip")
    sycl   = @('LlamaSyclSha256', "$llamaBase/llama-$llamaTag-bin-win-sycl-x64.zip")
}
$appUrl = "https://raw.githubusercontent.com/Lord-ZuzurNC/AIvalon/$tag/dist/aivalon-windows-x64.zip"
$modelUrl = "https://huggingface.co/mradermacher/qwen-4b-2507-rp-mahou-GGUF/resolve/$modelRevision/qwen-4b-2507-rp-mahou.Q4_K_M.gguf"
$legacyModelUrl = "https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF/resolve/$modelRevision/Qwen2.5-3B-Instruct-Q4_K_M.gguf"

# The test copy pins the fixtures' own SHA-256 values, so the installer's real Verify runs on every download.
function Set-Pin([string]$text, [string]$name, [string]$value) {
    $rx = "(?m)^(\`$$name\s*=\s*)'[^']*'"
    if ([regex]::Matches($text, $rx).Count -ne 1) { throw "windows_install.ps1 has no single `$$name pin" }
    [regex]::Replace($text, $rx, "`${1}'$value'")
}
function Sha([string]$path) { (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() }

# [Environment]::*EnvironmentVariable(..., 'User') writes the registry and cannot be shadowed
# by a function, so the test copy routes it to the sandbox. Fail loudly if the installer drifts.
$userPathRead = "[Environment]::GetEnvironmentVariable('Path', 'User')"
$userPathWrite = "[Environment]::SetEnvironmentVariable('Path', "
foreach ($needle in $userPathRead, $userPathWrite) {
    if (-not $source.Contains($needle)) { throw "windows_install.ps1 no longer contains: $needle" }
}
$patched = $source.Replace($userPathRead, '(Get-MockUserPath)').Replace($userPathWrite, "Set-MockUserPath ('Path', ")
if ($patched -match '\[Environment\]::SetEnvironmentVariable') { throw 'Unmocked SetEnvironmentVariable left in installer copy' }

$sandbox = Join-Path ([IO.Path]::GetTempPath()) ('aivalon-installer-test-' + [guid]::NewGuid().ToString('N'))
$failures = New-Object System.Collections.Generic.List[string]
function Check([bool]$ok, [string]$what) {
    if ($ok) { Write-Host "  ok   $what" } else { Write-Host "  FAIL $what" -ForegroundColor Red; $failures.Add($what) }
}
function Text([string]$path) { if (Test-Path -LiteralPath $path) { (Get-Content -LiteralPath $path -Raw).Trim() } }

# Mocks live in this harness; functions shadow cmdlets, so the installer's calls land here.
$harness = @'
param([string]$ConfigPath)
$ErrorActionPreference = 'Stop'
$cfg = Get-Content -LiteralPath $ConfigPath -Raw | ConvertFrom-Json
$env:TEMP = $cfg.temp; $env:TMP = $cfg.temp; $env:TMPDIR = $cfg.temp
function Log([string]$line) { Add-Content -LiteralPath $cfg.log -Value $line }
function Read-Host { param([Parameter(Position = 0)]$Prompt)
    if ("$Prompt" -like 'Install directory*') { return $cfg.installDir }
    return 'n' }
function Invoke-RestMethod { Log "API $args"; throw 'unexpected API call' }
function Invoke-WebRequest { param([string]$Uri, [string]$OutFile, [switch]$UseBasicParsing)
    Log "DOWNLOAD $Uri"
    # Exact pinned URLs only: a drifted tag, asset or revision fails the run.
    $hit = @($cfg.downloads.PSObject.Properties | Where-Object { $_.Name -ceq $Uri })
    if (-not $hit) { throw "unexpected download $Uri" }
    if ($hit[0].Value -ceq 'FAIL') { throw "simulated network failure for $Uri" }
    Copy-Item -LiteralPath $hit[0].Value -Destination $OutFile }
# The vc_redist fixture is unsigned; a runner without the VC++ DLLs would otherwise fail the signature check.
function Get-AuthenticodeSignature { param([string]$LiteralPath) Log 'SIGCHECK'
    [pscustomobject]@{ Status = 'Valid'; SignerCertificate = [pscustomobject]@{ Subject = 'CN=Microsoft Corporation, O=Microsoft Corporation, C=US' } } }
# The machine's GPUs and driver come from the run config, never from the test runner.
function Get-CimInstance { param([string]$ClassName) Log "CIM $ClassName"; @($cfg.gpus) | ForEach-Object { [pscustomobject]@{ Name = $_ } } }
function nvidia-smi { if ($cfg.smi) { $cfg.smi } }
# A fixture llama-server.exe holds its --list-devices output. A first line "needs <dll>" makes it
# exit 1 with no output unless that DLL sits next to it, like a missing runtime.
function Start-Process { param([string]$FilePath, $ArgumentList, [string]$RedirectStandardOutput, [string]$RedirectStandardError)
    if ($FilePath -notlike '*llama-server.exe') { Log 'START-PROCESS'; return [pscustomobject]@{ ExitCode = 0 } }
    Log "PROBE $ArgumentList"
    $lines = @(Get-Content -LiteralPath $FilePath)
    $code = 0
    if ($lines.Count -and $lines[0] -like 'needs *') {
        $dll = Join-Path (Split-Path $FilePath) $lines[0].Substring(6)
        if (Test-Path -LiteralPath $dll) { $lines = @($lines | Select-Object -Skip 1) } else { $code = 1; $lines = @() }
    }
    Set-Content -LiteralPath $RedirectStandardOutput -Value ($lines -join "`n")
    Set-Content -LiteralPath $RedirectStandardError -Value ''
    $p = [pscustomobject]@{ ExitCode = $code; Handle = 1 }
    $p | Add-Member -MemberType ScriptMethod -Name WaitForExit -Value { param($ms) $true }
    $p | Add-Member -MemberType ScriptMethod -Name Kill -Value { }
    $p }
function Get-MockUserPath { if (Test-Path -LiteralPath $cfg.userPath) { Get-Content -LiteralPath $cfg.userPath -Raw } else { '' } }
function Set-MockUserPath { param($a) Log 'SET-USER-PATH'; Set-Content -LiteralPath $cfg.userPath -Value $a[1] -NoNewline }
$global:LASTEXITCODE = 0
try { & $cfg.installer } catch { Write-Host "UNCAUGHT: $_"; exit 99 }
exit $LASTEXITCODE
'@

function New-Zip([string]$name, [hashtable]$files) {
    $dir = Join-Path $sandbox "src-$name"
    foreach ($rel in $files.Keys) {
        $p = Join-Path $dir $rel
        New-Item -ItemType Directory -Force -Path (Split-Path $p) | Out-Null
        Set-Content -LiteralPath $p -Value $files[$rel]
    }
    $zip = Join-Path $sandbox "fixtures\$name.zip"
    Compress-Archive -Path (Join-Path $dir '*') -DestinationPath $zip
    $zip
}

# $pins overrides the default pins (each served file's own SHA-256) to test rejection.
# $gpu serves GPU fixtures by $gpuAssets key (a zip path, or 'FAIL' for a network error);
# $gpus are the adapter names Win32_VideoController reports and $smi is nvidia-smi's output.
function Invoke-Installer([string]$name, [string]$llamaZip, [string]$appZip, [hashtable]$pins = @{},
                          [hashtable]$gpu = @{}, [string[]]$gpus = @(), [string]$smi = '') {
    $run = Join-Path $sandbox "run-$name"
    $temp = Join-Path $run 'temp'
    New-Item -ItemType Directory -Force -Path $temp | Out-Null
    $values = @{
        LlamaSha256 = (Sha $llamaZip); AivalonSha256 = (Sha $appZip)
        ModelSha256 = (Sha $script:modelFixture); ModelRevision = $modelRevision
        LegacyModelSha256 = (Sha $script:legacyModelFixture); LegacyModelRevision = $modelRevision
    }
    $downloads = @{
        $llamaUrl = $llamaZip; $appUrl = $appZip; $modelUrl = $script:modelFixture; $legacyModelUrl = $script:legacyModelFixture
        'https://aka.ms/vs/17/release/vc_redist.x64.exe' = $script:modelFixture
    }
    foreach ($k in $gpuAssets.Keys) {
        # Unserved GPU assets still need a well-formed pin, or the installer refuses to start.
        $served = $gpu.ContainsKey($k) -and $gpu[$k] -cne 'FAIL'
        $values[$gpuAssets[$k][0]] = if ($served) { Sha $gpu[$k] } else { Sha $script:modelFixture }
        if ($gpu.ContainsKey($k)) { $downloads[$gpuAssets[$k][1]] = $gpu[$k] }
    }
    foreach ($k in $pins.Keys) { $values[$k] = $pins[$k] }
    $copy = $patched
    foreach ($k in $values.Keys) { $copy = Set-Pin $copy $k $values[$k] }
    $installerCopy = Join-Path $run 'windows_install.ps1'
    Set-Content -LiteralPath $installerCopy -Value $copy -Encoding UTF8
    $cfg = [ordered]@{
        installer = $installerCopy; installDir = $script:installDir
        downloads = $downloads; gpus = @($gpus); smi = $smi
        temp = $temp; log = (Join-Path $run 'calls.log'); userPath = $script:userPathFile
    }
    $cfgPath = Join-Path $run 'config.json'
    $cfg | ConvertTo-Json | Set-Content -LiteralPath $cfgPath
    # Continue: under Stop, PowerShell 5.1 turns the child's stderr lines into terminating errors.
    $ErrorActionPreference = 'Continue'
    $out = & powershell -NoProfile -ExecutionPolicy Bypass -File $script:harnessPath -ConfigPath $cfgPath 2>&1 | Out-String
    $code = $LASTEXITCODE
    $ErrorActionPreference = 'Stop'
    Write-Host "`n--- $name (exit $code)"
    $calls = @(if (Test-Path -LiteralPath $cfg.log) { Get-Content -LiteralPath $cfg.log })
    [pscustomobject]@{ Code = $code; Output = $out; Calls = $calls; Temp = $temp }
}

function Check-NoStaging([string]$label) {
    $left = @(Get-ChildItem -LiteralPath $installDir -Force -Filter '.llama.cpp-*')
    Check ($left.Count -eq 0) "$label leaves no .llama.cpp-* staging or backup folders"
}

try {
    New-Item -ItemType Directory -Force -Path (Join-Path $sandbox 'fixtures') | Out-Null
    # Space and apostrophe exercise the launcher quoting.
    $installDir = Join-Path $sandbox "install dir 'x'"
    $userPathFile = Join-Path $sandbox 'user-path.txt'
    Set-Content -LiteralPath $userPathFile -Value 'C:\Existing\Tool' -NoNewline
    $harnessPath = Join-Path $sandbox 'harness.ps1'
    Set-Content -LiteralPath $harnessPath -Value $harness -Encoding UTF8
    $modelFixture = Join-Path $sandbox 'fixtures\model.gguf'
    Set-Content -LiteralPath $modelFixture -Value 'gguf'
    $legacyModelFixture = Join-Path $sandbox 'fixtures\legacy.gguf'
    Set-Content -LiteralPath $legacyModelFixture -Value 'qwen'

    $llamaV1 = New-Zip 'llama-v1' @{ 'build\bin\llama-server.exe' = 'llama-v1'; 'build\bin\ggml.dll' = 'dll' }
    $llamaV2 = New-Zip 'llama-v2' @{ 'build\bin\llama-server.exe' = 'llama-v2' }
    $llamaNoServer = New-Zip 'llama-noserver' @{ 'build\bin\llama-cli.exe' = 'cli' }
    $app = New-Zip 'app' @{
        'aivalon\aivalon.exe' = 'app-new'; 'aivalon\web\static\aivalon.css' = 'css-new'
        'aivalon\web\static\uploads\archive.png' = 'from-archive'
    }
    $garbage = Join-Path $sandbox 'fixtures\garbage.zip'
    Set-Content -LiteralPath $garbage -Value 'this is not a zip archive'
    # GPU archives are flat, like the real ones; llama-server.exe holds its --list-devices output.
    $llamaCuda = New-Zip 'llama-cuda' @{
        'llama-server.exe' = "needs cudart64_12.dll`nAvailable devices:`n  CUDA0: NVIDIA GeForce RTX 4070 (12282 MiB, 11520 MiB free)"
        'ggml-cuda.dll' = 'cuda'
    }
    $llamaCudaNoDevice = New-Zip 'llama-cuda-nodevice' @{ 'llama-server.exe' = 'Available devices:'; 'ggml-cuda.dll' = 'cuda' }
    $cudart = New-Zip 'cudart' @{ 'cudart64_12.dll' = 'rt'; 'cublas64_12.dll' = 'rt' }
    $cudartNoDll = New-Zip 'cudart-nodll' @{ 'readme.txt' = 'no runtime here' }
    $llamaRocm = New-Zip 'llama-rocm' @{ 'llama-server.exe' = "Available devices:`n  ROCm0: AMD Radeon RX 7900 XTX (24560 MiB, 24000 MiB free)" }
    $llamaSycl = New-Zip 'llama-sycl' @{ 'llama-server.exe' = "Available devices:`n  SYCL0: Intel(R) Arc(TM) A770 Graphics (16225 MiB, 15000 MiB free)" }

    $llamaServer = Join-Path $installDir 'llama.cpp\build\bin\llama-server.exe'
    $exe = Join-Path $installDir 'aivalon.exe'
    $css = Join-Path $installDir 'web\static\aivalon.css'
    $upload = Join-Path $installDir 'web\static\uploads\user.png'
    $db = Join-Path $installDir 'aivalon.db'
    $version = Join-Path $installDir 'VERSION'
    $model = Join-Path $installDir 'models\qwen-4b-2507-rp-mahou.Q4_K_M.gguf'
    $legacyModel = Join-Path $installDir 'models\Qwen2.5-3B-Instruct-Q4_K_M.gguf'
    $launcher = Join-Path $installDir 'run-aivalon.ps1'
    $binDir = Join-Path $installDir 'bin'

    # 1. Fresh install.
    $r = Invoke-Installer 'fresh' $llamaV1 $app
    Check ($r.Code -eq 0) "fresh install exits 0`n$($r.Output)"
    Check ((Text $llamaServer) -eq 'llama-v1') 'llama-server.exe installed from the win-cpu-x64 asset'
    Check ((Text $exe) -eq 'app-new') 'aivalon.exe installed'
    Check ((Text $css) -eq 'css-new') 'web\ assets installed'
    Check (-not (Test-Path -LiteralPath (Join-Path $installDir 'web\static\uploads\archive.png'))) 'archive uploads\ are not installed'
    Check ((Text $version) -eq $tag) "VERSION is $tag"
    Check ((Text $model) -eq 'gguf') 'model downloaded'
    Check (-not (Test-Path -LiteralPath "$model.part")) 'no model .part left'
    Check (Test-Path -LiteralPath (Join-Path $binDir 'aivalon.cmd')) 'bin\aivalon.cmd shim written'
    $parseErrors = $null
    [void][Management.Automation.PSParser]::Tokenize((Get-Content -LiteralPath $launcher -Raw), [ref]$parseErrors)
    Check (@($parseErrors).Count -eq 0) 'launcher parses despite the apostrophe in the path'
    Check ((Get-Content -LiteralPath $launcher -Raw).Contains("install dir ''x''")) 'launcher quotes the install path'
    $userPath = Get-Content -LiteralPath $userPathFile -Raw
    Check ($userPath.StartsWith('C:\Existing\Tool;') -and $userPath -like '*\bin') 'bin\ appended to the mocked user Path, existing entries kept'
    Check (@($r.Calls -eq 'SET-USER-PATH').Count -eq 1) 'user Path written once'
    Check (@(Get-ChildItem -LiteralPath $r.Temp -Force).Count -eq 0) 'installer temp folder cleaned up'
    Check (-not (Test-Path -LiteralPath (Join-Path $installDir '.write-test'))) 'write probe removed'
    Check-NoStaging 'fresh install'
    Check (-not ($r.Calls -like 'PROBE*')) 'no GPU: no device probe, CPU build used'

    # 2. Reinstall over user data with a newer llama.cpp and an outdated AIvalon.
    Set-Content -LiteralPath $db -Value 'user-db'
    # The installer ships no uploads\; the app creates the folder on first upload.
    New-Item -ItemType Directory -Force -Path (Split-Path $upload) | Out-Null
    Set-Content -LiteralPath $upload -Value 'user-upload'
    Set-Content -LiteralPath $version -Value 'v0.0.0'
    Set-Content -LiteralPath $exe -Value 'app-old'
    $r = Invoke-Installer 'reinstall' $llamaV2 $app
    Check ($r.Code -eq 0) "reinstall exits 0`n$($r.Output)"
    Check ((Text $llamaServer) -eq 'llama-v2') 'llama.cpp replaced by the new build'
    Check (-not (Test-Path -LiteralPath (Join-Path $installDir 'llama.cpp\build\bin\ggml.dll'))) 'old llama.cpp files removed'
    Check ((Text $exe) -eq 'app-new') 'outdated aivalon.exe updated'
    Check (-not (Test-Path -LiteralPath (Join-Path $installDir 'web\web'))) 'web\ copied over the existing one, not nested as web\web'
    Check ((Text $version) -eq $tag) 'VERSION updated'
    Check ((Text $db) -eq 'user-db') 'aivalon.db kept'
    Check ((Text $upload) -eq 'user-upload') 'user uploads kept'
    Check ((Text $model) -eq 'gguf') 'model kept'
    Check (-not ($r.Calls -like '*.gguf')) 'existing model not downloaded again'
    Check (@($r.Calls -eq 'SET-USER-PATH').Count -eq 0) 'user Path not duplicated'
    Check-NoStaging 'reinstall'

    # 3. Same version again: AIvalon download skipped.
    $r = Invoke-Installer 'same-version' $llamaV2 $app
    Check ($r.Code -eq 0) "same-version reinstall exits 0`n$($r.Output)"
    Check (-not ($r.Calls -like '*aivalon-windows-x64.zip')) 'AIvalon archive not downloaded when VERSION matches'

    # 4. Corrupt llama.cpp archive, then one without llama-server.exe: previous install survives.
    foreach ($case in @(@('llama-garbage', $garbage), @('llama-noserver', $llamaNoServer))) {
        $r = Invoke-Installer $case[0] $case[1] $app
        Check ($r.Code -eq 1) "$($case[0]) fails with exit 1`n$($r.Output)"
        Check ($r.Output -like "*Installing $llamaAsset failed*") "$($case[0]) reports the llama.cpp failure"
        Check ((Text $llamaServer) -eq 'llama-v2') "$($case[0]) keeps the previous llama.cpp"
        Check ((Text $exe) -eq 'app-new') "$($case[0]) keeps aivalon.exe"
        Check ((Text $db) -eq 'user-db') "$($case[0]) keeps aivalon.db"
        Check ((Text $upload) -eq 'user-upload') "$($case[0]) keeps uploads"
        Check-NoStaging $case[0]
    }

    # 5. Corrupt AIvalon archive: installed app, web\ and VERSION survive.
    Set-Content -LiteralPath $version -Value 'v0.0.0'
    Set-Content -LiteralPath $exe -Value 'app-old'
    $r = Invoke-Installer 'app-garbage' $llamaV2 $garbage
    Check ($r.Code -eq 1) "corrupt AIvalon archive fails with exit 1`n$($r.Output)"
    Check ($r.Output -like '*Extraction of aivalon-windows-x64.zip failed*') 'corrupt AIvalon archive reports the extraction failure'
    Check ((Text $exe) -eq 'app-old') 'aivalon.exe kept'
    Check ((Text $css) -eq 'css-new') 'web\ kept'
    Check ((Text $version) -eq 'v0.0.0') 'VERSION kept'
    Check ((Text $db) -eq 'user-db') 'aivalon.db kept'
    Check ((Text $upload) -eq 'user-upload') 'uploads kept'
    Check ((Text $llamaServer) -eq 'llama-v2') 'llama.cpp still usable'
    Check-NoStaging 'corrupt AIvalon archive'

    # 6. A missing pin stops the installer before any prompt or download.
    $r = Invoke-Installer 'unpinned' $llamaV1 $app @{ LlamaSha256 = '' }
    Check ($r.Code -eq 1) "missing pin fails with exit 1`n$($r.Output)"
    Check ($r.Output -like '*LlamaSha256 is not set in this installer*') 'missing pin is reported'
    Check (-not ($r.Calls -like 'DOWNLOAD *')) 'nothing downloaded without a pin'

    # 7. Archives that do not match their pin are rejected before extraction; the install survives.
    $r = Invoke-Installer 'llama-mismatch' $llamaV1 $app @{ LlamaSha256 = (Sha $llamaV2) }
    Check ($r.Code -eq 1) "mismatching llama.cpp archive fails with exit 1`n$($r.Output)"
    Check ($r.Output -like "*SHA-256 mismatch for $llamaAsset*") 'llama.cpp mismatch reported'
    Check ((Text $llamaServer) -eq 'llama-v2') 'llama.cpp mismatch keeps the previous llama.cpp'
    Check-NoStaging 'llama.cpp mismatch'

    $r = Invoke-Installer 'app-mismatch' $llamaV2 $app @{ AivalonSha256 = (Sha $garbage) }
    Check ($r.Code -eq 1) "mismatching AIvalon archive fails with exit 1`n$($r.Output)"
    Check ($r.Output -like '*SHA-256 mismatch for aivalon-windows-x64.zip*') 'AIvalon mismatch reported'
    Check ((Text $exe) -eq 'app-old') 'AIvalon mismatch keeps aivalon.exe'
    Check ((Text $version) -eq 'v0.0.0') 'AIvalon mismatch keeps VERSION'
    Check ((Text $db) -eq 'user-db') 'AIvalon mismatch keeps aivalon.db'

    Set-Content -LiteralPath $model -Value 'old-model'
    $r = Invoke-Installer 'model-mismatch' $llamaV2 $app @{ ModelSha256 = (Sha $garbage) }
    Check ($r.Code -eq 1) "mismatching model fails with exit 1`n$($r.Output)"
    Check ($r.Output -like '*SHA-256 mismatch for qwen-4b-2507-rp-mahou.Q4_K_M.gguf.part*') 'model mismatch reported'
    Check ((Text $model) -eq 'old-model') 'model mismatch keeps the existing model'
    Check (-not (Test-Path -LiteralPath "$model.part")) 'model mismatch deletes the .part'

    # 7b. An upgrade (aivalon.db present) that only has the legacy Qwen2.5 model keeps and verifies it.
    Remove-Item -LiteralPath $model -Force
    Set-Content -LiteralPath $legacyModel -Value 'qwen'
    $r = Invoke-Installer 'legacy-model' $llamaV2 $app
    Check ($r.Code -eq 0) "legacy model upgrade exits 0`n$($r.Output)"
    Check ((Text $legacyModel) -eq 'qwen') 'legacy model kept'
    Check (-not (Test-Path -LiteralPath $model)) 'legacy install does not download the new model'
    Check (-not ($r.Calls -like '*.gguf')) 'verified legacy model not downloaded again'

    Set-Content -LiteralPath $legacyModel -Value 'qwen-damaged'
    $r = Invoke-Installer 'legacy-model-damaged' $llamaV2 $app
    Check ($r.Code -eq 0) "damaged legacy model upgrade exits 0`n$($r.Output)"
    Check (@($r.Calls -ceq "DOWNLOAD $legacyModelUrl").Count -eq 1) 'damaged legacy model downloaded again from its pin'
    Check ((Text $legacyModel) -eq 'qwen') 'damaged legacy model replaced by the verified one'
    Check (-not (Test-Path -LiteralPath $model)) 'damaged legacy install does not download the new model'

    $r = Invoke-Installer 'legacy-model-mismatch' $llamaV2 $app @{ LegacyModelSha256 = (Sha $garbage) }
    Check ($r.Code -eq 1) "mismatching legacy model fails with exit 1`n$($r.Output)"
    Check ($r.Output -like '*SHA-256 mismatch for Qwen2.5-3B-Instruct-Q4_K_M.gguf.part*') 'legacy model mismatch reported'
    Check ((Text $legacyModel) -eq 'qwen') 'legacy model mismatch keeps the existing model'

    # A new install (no aivalon.db) gets the new model and leaves a stray legacy model alone.
    Remove-Item -LiteralPath $db -Force
    $r = Invoke-Installer 'fresh-with-legacy' $llamaV2 $app
    Check ($r.Code -eq 0) "fresh install beside a legacy model exits 0`n$($r.Output)"
    Check ((Text $model) -eq 'gguf') 'fresh install downloads the new model'
    Check ((Text $legacyModel) -eq 'qwen') 'fresh install keeps the user''s legacy model'
    Set-Content -LiteralPath $db -Value 'user-db'

    # Once the new model is there, an upgrade verifies it and keeps both.
    $r = Invoke-Installer 'both-models' $llamaV2 $app
    Check ($r.Code -eq 0) "upgrade with both models exits 0`n$($r.Output)"
    Check (-not ($r.Calls -like '*.gguf')) 'no model downloaded when the new one is verified'
    Check ((Text $model) -eq 'gguf') 'new model kept'
    Check ((Text $legacyModel) -eq 'qwen') 'legacy model not deleted'

    # 8. GPU builds: kept only when verified and when their own llama-server lists the device.
    $flatServer = Join-Path $installDir 'llama.cpp\llama-server.exe'
    $rtx = 'NVIDIA GeForce RTX 4070'
    $smi126 = '| NVIDIA-SMI 560.94       Driver Version: 560.94       CUDA Version: 12.6     |'
    $cudaUrl = $gpuAssets.cuda[1]
    function Cpu-Installed([string]$label, [string]$want) {
        Check ((Text $llamaServer) -eq $want) "$label installs the CPU build"
        Check (-not (Test-Path -LiteralPath $flatServer)) "$label removes the previous GPU build"
        Check-NoStaging $label
    }

    $r = Invoke-Installer 'cuda' $llamaV1 $app -gpu @{ cuda = $llamaCuda; cudart = $cudart } -gpus 'Microsoft Basic Display Adapter', $rtx -smi $smi126
    Check ($r.Code -eq 0) "CUDA install exits 0`n$($r.Output)"
    Check ((Text $flatServer) -like '*CUDA0:*') 'CUDA 12.4 build installed'
    Check (Test-Path -LiteralPath (Join-Path $installDir 'llama.cpp\cudart64_12.dll')) 'cudart DLLs installed next to llama-server.exe'
    Check (-not (Test-Path -LiteralPath (Join-Path $installDir 'llama.cpp\build'))) 'previous CPU build replaced'
    Check ($r.Calls -contains 'PROBE --list-devices') 'CUDA build probed with --list-devices'
    Check (-not ($r.Calls -contains "DOWNLOAD $llamaUrl")) 'CPU build not downloaded when CUDA works'
    Check ((Get-Content -LiteralPath $launcher -Raw).Contains($flatServer.Replace("'", "''"))) 'launcher points at the CUDA llama-server.exe'
    Check ((Text $db) -eq 'user-db') 'CUDA install keeps aivalon.db'
    Check-NoStaging 'CUDA install'

    $r = Invoke-Installer 'cudart-mismatch' $llamaV1 $app @{ CudartSha256 = (Sha $garbage) } -gpu @{ cuda = $llamaCuda; cudart = $cudart } -gpus $rtx -smi $smi126
    Check ($r.Code -eq 1) "mismatching CUDA runtime fails with exit 1`n$($r.Output)"
    Check ($r.Output -like '*SHA-256 mismatch for cudart-llama-bin-win-cuda-12.4-x64.zip*') 'CUDA runtime mismatch reported'
    Check (-not ($r.Calls -contains "DOWNLOAD $llamaUrl")) 'a mismatch is not a fallback to CPU'
    Check (-not ($r.Calls -like 'PROBE*')) 'mismatching build never runs'
    Check ((Text $flatServer) -like '*CUDA0:*') 'CUDA runtime mismatch keeps the previous build'
    Check-NoStaging 'CUDA runtime mismatch'

    $r = Invoke-Installer 'cuda-no-runtime' $llamaV1 $app -gpu @{ cuda = $llamaCuda; cudart = $cudartNoDll } -gpus $rtx -smi $smi126
    Check ($r.Code -eq 0) "CUDA without its runtime falls back and exits 0`n$($r.Output)"
    Check ($r.Output -like '*CUDA 12.4 build is not usable here*') 'unusable CUDA build reported'
    Cpu-Installed 'CUDA without runtime' 'llama-v1'

    $r = Invoke-Installer 'cuda-no-device' $llamaV2 $app -gpu @{ cuda = $llamaCudaNoDevice; cudart = $cudart } -gpus $rtx -smi $smi126
    Check ($r.Code -eq 0) "CUDA build without a device falls back and exits 0`n$($r.Output)"
    Cpu-Installed 'CUDA without device' 'llama-v2'

    foreach ($case in @(@('cuda-old-driver', '| Driver Version: 537.13   CUDA Version: 12.2 |'), @('nvidia-no-smi', ''))) {
        $r = Invoke-Installer $case[0] $llamaV1 $app -gpu @{ cuda = $llamaCuda; cudart = $cudart } -gpus $rtx -smi $case[1]
        Check ($r.Code -eq 0) "$($case[0]) exits 0`n$($r.Output)"
        Check (-not ($r.Calls -contains "DOWNLOAD $cudaUrl")) "$($case[0]) skips the CUDA download"
        Check ((Text $llamaServer) -eq 'llama-v1') "$($case[0]) installs the CPU build"
    }

    $r = Invoke-Installer 'amd-igpu' $llamaV2 $app -gpu @{ rocm = $llamaRocm } -gpus 'AMD Radeon(TM) Graphics'
    Check ($r.Code -eq 0) "generic Radeon iGPU exits 0`n$($r.Output)"
    Check (-not ($r.Calls -like "DOWNLOAD *rocm*")) 'generic Radeon iGPU skips the ROCm download'
    Check ((Text $llamaServer) -eq 'llama-v2') 'generic Radeon iGPU installs the CPU build'

    $r = Invoke-Installer 'rocm' $llamaV1 $app -gpu @{ rocm = $llamaRocm } -gpus 'AMD Radeon RX 7900 XTX'
    Check ($r.Code -eq 0) "ROCm install exits 0`n$($r.Output)"
    Check ((Text $flatServer) -like '*ROCm0:*') 'ROCm 10.0 build installed'
    Check-NoStaging 'ROCm install'

    $r = Invoke-Installer 'rocm-download-fails' $llamaV1 $app -gpu @{ rocm = 'FAIL' } -gpus 'AMD Radeon RX 7900 XTX'
    Check ($r.Code -eq 0) "failed ROCm download falls back and exits 0`n$($r.Output)"
    # Write-Warning wraps at the console width, possibly mid-word, so compare without whitespace.
    Check (($r.Output -replace '\s+', '') -like '*simulatednetworkfailure*') 'failed ROCm download reported'
    Cpu-Installed 'failed ROCm download' 'llama-v1'

    $r = Invoke-Installer 'sycl' $llamaV1 $app -gpu @{ sycl = $llamaSycl } -gpus 'Intel(R) Arc(TM) A770 Graphics'
    Check ($r.Code -eq 0) "SYCL install exits 0`n$($r.Output)"
    Check ((Text $flatServer) -like '*SYCL0:*') 'SYCL build installed'
    Check-NoStaging 'SYCL install'

    # 9. Every build fails: the installer stops and the previous llama.cpp stays.
    $r = Invoke-Installer 'all-builds-fail' $llamaNoServer $app -gpu @{ cuda = $llamaCudaNoDevice; cudart = $cudart } -gpus $rtx -smi $smi126
    Check ($r.Code -eq 1) "GPU and CPU failures exit 1`n$($r.Output)"
    Check ($r.Output -like "*Installing $llamaAsset failed*") 'final CPU failure reported'
    Check ((Text $flatServer) -like '*SYCL0:*') 'all builds failing keeps the previous llama.cpp'
    Check ((Text $db) -eq 'user-db') 'all builds failing keeps aivalon.db'
    Check-NoStaging 'all builds failing'
} finally {
    Remove-Item -LiteralPath $sandbox -Recurse -Force -ErrorAction SilentlyContinue
}

if ($failures.Count) { Write-Host "`n$($failures.Count) check(s) failed." -ForegroundColor Red; exit 1 }
Write-Host "`nAll installer checks passed."
