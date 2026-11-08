[CmdletBinding()]
param(
    [string]$Output = 'W:\QoderCN\model-center-build',
    [string]$Version = 'dev-local',
    # Optional offline, fully locked input tree. No mutable sidecar/venv is used.
    [string]$Inputs = '',
    [string]$InputLock = '',
    [switch]$FreezeDemucs,
    [switch]$FreezeSeedVC,
    [switch]$BuildWhisperBatch,
    # Local backend EXEs only; no UI packaging, signing, publishing or version changes.
    [switch]$BuildEngines
)
$ErrorActionPreference = 'Stop'
# Native Go output is UTF-8; keep retained diagnostics readable in Windows PS 5.
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$module = Join-Path $repo 'src\model_center'
$Output = [IO.Path]::GetFullPath($Output)
function RelativePath([string]$Base, [string]$Target) {
    $baseUri = [Uri]::new($Base.TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar)
    $targetUri = [Uri]::new($Target)
    return [Uri]::UnescapeDataString($baseUri.MakeRelativeUri($targetUri).ToString()).Replace('/', [IO.Path]::DirectorySeparatorChar)
}
$relative = RelativePath $repo $Output
if (-not ($relative -eq '..' -or $relative.StartsWith('..' + [IO.Path]::DirectorySeparatorChar))) {
    throw 'Build output must be outside the repository.'
}
if ($Version -notmatch '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$') { throw 'Invalid component version.' }
if ([bool]$Inputs -ne [bool]$InputLock) { throw 'Inputs and InputLock must be supplied together.' }
if (Test-Path $Output) { throw 'Use a fresh output directory; old evidence must not survive a rebuild.' }
function Run([string]$Program, [string[]]$Arguments) {
    # Preserve actual gate diagnostics outside the repository, including stderr.
    $ErrorActionPreference = 'Continue'
    & $Program @Arguments 2>&1 | ForEach-Object {
        [IO.File]::AppendAllText((Join-Path $Output 'build-transcript.log'), ([string]$_ + [Environment]::NewLine), [Text.UTF8Encoding]::new($false))
        Write-Output ([string]$_)
    }
    if ($LASTEXITCODE -ne 0) { throw "$Program $($Arguments -join ' ') failed with exit code $LASTEXITCODE; see build-transcript.log" }
}
function JsonFile([string]$Path, $Value) {
    $json = ConvertTo-Json -InputObject $Value -Depth 30
    [IO.File]::WriteAllText($Path, $json, [Text.UTF8Encoding]::new($false))
}
New-Item -ItemType Directory -Path $Output | Out-Null
trap {
    if (Test-Path $Output) {
        JsonFile (Join-Path $Output 'build-failure.json') @{schema=1; build='failed'; reason=$_.Exception.Message; startup_test='not_verified'; clean_environment='not_verified'; inference='not_tested'}
        # Do not mutate evidence already bound by delivery.json. Pipeline failure
        # and partial engine results are separate from completed component smoke.
        if (-not (Test-Path (Join-Path $Output 'build-results.json'))) {
            $failedResults = @('model-center','whisper-batch','whisper-stream','demucs-runner','seedvc-runner','haar-consumer') | ForEach-Object { @{component_id=$_; build='not_verified'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason='Build pipeline stopped before component delivery.'} }
            JsonFile (Join-Path $Output 'build-results.json') @($failedResults)
        }
    }
    throw $_
}
$go = (Get-Command go -CommandType Application | Select-Object -First 1).Source
# Prevent Go from auto-fetching another toolchain or missing modules.
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOWORK = 'off'
$env:CGO_ENABLED = '0'
$goVersion = (& $go version | Out-String).Trim()
if ($LASTEXITCODE -ne 0) { throw 'Go toolchain unavailable.' }
$env:GOFLAGS = '-mod=readonly'
$env:PATH = (Split-Path $go) + [IO.Path]::PathSeparator + $env:PATH
# Resolve Go's complete dependency/embed/test graph, local replaces and compiler
# inputs; also pin this script and the frozen entry. No mutable venv is trusted.
$snapshotArgs = @('-C', $module, 'run', './build', '-mode', 'snapshot', '-root', $repo, '-output', $Output)
if ($BuildEngines) { $snapshotArgs += '-engines' }
Run $go $snapshotArgs
$inputLockSHA = if ($InputLock) { (Get-FileHash -LiteralPath $InputLock -Algorithm SHA256).Hash } else { '' }
function Assert-Inputs {
    # Resolve the input set again as well as checking each identity/hash: newly
    # added Go/embed/module inputs must not silently escape the original lock.
    $verifyArgs = @('-C', $module, 'run', './build', '-mode', 'verify-snapshot', '-root', $repo, '-output', $Output)
    if ($BuildEngines) { $verifyArgs += '-engines' }
    Run $go $verifyArgs
    if ($Inputs -and $InputLock) {
        if ((Get-FileHash -LiteralPath $InputLock -Algorithm SHA256).Hash -cne $inputLockSHA) { throw 'External input lock changed.' }
        Run $go @('-C', $module, 'run', './build', '-mode', 'verify-lock', '-root', $Inputs, '-template', $InputLock)
        # verify-lock hashes every listed file; also reject any unlisted file on EVERY check.
        $currentLock = Get-Content -LiteralPath $InputLock -Raw | ConvertFrom-Json
        $lockedPaths = @($currentLock.inputs | ForEach-Object { $_.path.ToLowerInvariant() })
        foreach ($file in @(Get-ChildItem -LiteralPath $Inputs -Recurse -Force -File)) {
            $rel = (RelativePath ([IO.Path]::GetFullPath($Inputs)) $file.FullName).Replace('\','/').ToLowerInvariant()
            if ($rel -notin $lockedPaths) { throw "Unpinned offline input: $rel" }
        }
    }
}
JsonFile (Join-Path $Output 'toolchain.json') @{go_version=$goVersion; go_executable_sha256=(Get-FileHash $go -Algorithm SHA256).Hash.ToLower(); inference='not_tested'}
Assert-Inputs
Run $go @('-C', $module, 'test', './...')
Run $go @('-C', $module, 'vet', './...')
Assert-Inputs
$results = @()
function Manifest([string]$Id, [string]$Directory, [string]$Entry, [string]$Packaging, $BuildInputs, [string[]]$ModelRefs = @(), [string]$StartupReportRef = 'startup-report.json') {
    $template = Join-Path $Output ($Id + '.template.json')
    JsonFile $template @{schema=1; component_id=$Id; version=$Version; os='windows'; arch='amd64'; entry_type='executable'; entry=$Entry; packaging=$Packaging; protocols=@(); files=@(); runtime_dependencies=@(); model_refs=$ModelRefs; driver_requirements=@(); build_inputs=$BuildInputs; startup_report_ref=$StartupReportRef}
    Run $go @('-C', $module, 'run', './build', '-mode', 'manifest', '-root', $Directory, '-template', $template)
}
$goTarget = (& $go env GOOS GOARCH)
if (($goTarget -join '/') -ne 'windows/amd64') { throw 'This script currently verifies only windows/amd64 builds.' }
function Metadata-Smoke([string]$Id, [string]$Directory, [string]$Entry, [string]$Packaging) {
    # Explicit metadata-only execution in the build host, NOT an isolated VM test.
    $start = [Diagnostics.ProcessStartInfo]::new((Join-Path $Directory $Entry), '--component-info')
    $start.UseShellExecute=$false; $start.RedirectStandardOutput=$true; $start.RedirectStandardError=$true; $start.WorkingDirectory=$Directory
    $p = [Diagnostics.Process]::Start($start)
    $stdoutTask=$p.StandardOutput.ReadToEndAsync(); $stderrTask=$p.StandardError.ReadToEndAsync()
    if (-not $p.WaitForExit(15000)) { $p.Kill(); $p.Dispose(); throw 'component-info timed out' }
    $text=$stdoutTask.GetAwaiter().GetResult(); $stderr=$stderrTask.GetAwaiter().GetResult(); $exitCode=$p.ExitCode; $p.Dispose()
    if ($exitCode -ne 0) { throw "component-info failed: $stderr" }
    $info=$text | ConvertFrom-Json
    if ($info.schema -ne 1 -or $info.component_id -cne $Id -or $info.inference -cne 'not_tested' -or $info.packaging -cne $Packaging) { throw 'component-info identity mismatch' }
    if ($Id -eq 'model-center' -and ($info.version -cne $Version -or $info.os -cne 'windows' -or $info.arch -cne 'amd64')) { throw 'Center component-info version/platform mismatch' }
    JsonFile (Join-Path $Directory 'component-info.json') $info
    JsonFile (Join-Path $Directory 'startup-report.json') @{schema=1; component_id=$Id; version=$Version; manifest_sha256=(Get-FileHash (Join-Path $Directory 'manifest.json') -Algorithm SHA256).Hash.ToLower(); startup_test='passed'; metadata_only=@{arguments=@('--component-info'); exit_code=$exitCode; checked_at=[DateTime]::UtcNow.ToString('o'); no_model_load=$true; no_network=$true; no_compilation=$true}; clean_environment='not_verified'; protocol_evidence='not_declared'; inference='not_tested'}
}
$centerDir = Join-Path $Output ('model-center\components\model-center\' + $Version)
New-Item -ItemType Directory -Path $centerDir -Force | Out-Null
Assert-Inputs
Run $go @('-C', $module, 'build', '-trimpath', '-buildvcs=false', '-ldflags', "-X main.buildVersion=$Version", '-o', (Join-Path $centerDir 'fengshen-model-center.exe'), '.')
Manifest 'model-center' $centerDir 'fengshen-model-center.exe' 'go' @(@{name='Go'; version=$goVersion; sha256=(Get-FileHash $go -Algorithm SHA256).Hash.ToLower(); license='BSD-3-Clause'})
Metadata-Smoke 'model-center' $centerDir 'fengshen-model-center.exe' 'go'
Copy-Item (Join-Path $centerDir 'fengshen-model-center.exe') (Join-Path $Output 'model-center\fengshen-model-center.exe')
$results += @{component_id='model-center'; build='built'; startup_test='passed'; clean_environment='not_verified'; inference='not_tested'; reason='Version/platform-checked --component-info only; host isolation and inference were not tested.'}
$lockData = $null
if ($Inputs -and $InputLock) {
    $Inputs = [IO.Path]::GetFullPath($Inputs)
    Run $go @('-C', $module, 'run', './build', '-mode', 'verify-lock', '-root', $Inputs, '-template', $InputLock)
    $lockData = Get-Content -LiteralPath $InputLock -Raw | ConvertFrom-Json
    # Ensure no unpinned input is supplied to a freezer, including Python DLLs.
    $actual = @(Get-ChildItem $Inputs -Recurse -File)
    $locked = @($lockData.inputs | ForEach-Object {$_.path.ToLower()})
    foreach ($file in $actual) {
        $rel = (RelativePath $Inputs $file.FullName).Replace('\','/').ToLower()
        if ($rel -notin $locked) { throw "Unpinned offline input: $rel" }
    }
    Copy-Item $InputLock (Join-Path $Output 'external-inputs.lock.json')
}
foreach ($id in @('demucs-runner','seedvc-runner')) {
    $requested = ($id -eq 'demucs-runner' -and $FreezeDemucs) -or ($id -eq 'seedvc-runner' -and $FreezeSeedVC)
    if (-not $requested -or -not $lockData) {
        $results += @{component_id=$id; build='pending_build'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason='No explicitly requested, complete offline tool/dependency/license lock.'}
        continue
    }
    try {
        $python = Join-Path $Inputs 'python\python.exe'
        if (-not (Test-Path $python)) { throw 'Missing locked private build Python.' }
        $stage = Join-Path $Output ($id + '-stage')
        New-Item -ItemType Directory -Path $stage | Out-Null
        Copy-Item (Join-Path $repo 'sidecar\model_center_frozen_runner.py') (Join-Path $stage 'model_center_frozen_runner.py')
        $args = @('-I','-m','PyInstaller','--noconfirm','--clean','--onedir','--name',$id,'--distpath',(Join-Path $Output 'freeze-dist'),'--workpath',(Join-Path $stage 'work'),'--specpath',$stage)
        if ($id -eq 'demucs-runner') {
            $args += @('--collect-all','demucs','--collect-all','torch','--collect-all','torchaudio')
        } else {
            # Prepared inference module/config tree must itself be fully pinned.
            $seed = Join-Path $Inputs 'seedvc'
            if (-not (Test-Path (Join-Path $seed 'seedvc_inference.py'))) { throw 'Missing locked Seed-VC module alias and resource closure.' }
            $args += @('--paths',$seed,'--hidden-import','seedvc_inference','--collect-all','torch','--collect-all','torchaudio','--add-data',($seed + ';seedvc'))
        }
        $args += (Join-Path $stage 'model_center_frozen_runner.py')
        Run $python $args
        $dir = Join-Path $Output ('model-center\components\' + $id + '\' + $Version)
        New-Item -ItemType Directory -Path (Split-Path $dir) -Force | Out-Null
        Move-Item (Join-Path $Output ('freeze-dist\' + $id)) $dir
        $pins = @($lockData.inputs | ForEach-Object {@{name=$_.path; version=$_.version; sha256=$_.sha256; license=$_.license}})
        Manifest $id $dir ($id + '.exe') 'pyinstaller-onedir' $pins
        Metadata-Smoke $id $dir ($id + '.exe') 'pyinstaller-onedir'
        $results += @{component_id=$id; build='built'; startup_test='passed'; clean_environment='not_verified'; inference='not_tested'}
    } catch {
        $results += @{component_id=$id; build='failed'; startup_test='not_verified'; inference='not_tested'; reason=$_.Exception.Message}
    }
}
# Deliberately accept only literal, private Windows toolchain declarations, not
# executable recipes, includes, environment expansion or compiler auto-discovery.
function Locked-WhisperFile([string]$Path) {
    if (-not [IO.Path]::IsPathRooted($Path)) { throw "Private input must be absolute: $Path" }
    $full = [IO.Path]::GetFullPath($Path)
    $rel = (RelativePath $Inputs $full).Replace('\','/')
    if ($rel.StartsWith('../') -or $rel -eq '..' -or [IO.Path]::IsPathRooted($rel) -or
        $rel -notin @($lockData.inputs.path) -or -not (Test-Path -LiteralPath $full -PathType Leaf)) {
        throw "Not a locked private file: $Path"
    }
    return $full
}
function Locked-WhisperDirectory([string]$Path) {
    if (-not [IO.Path]::IsPathRooted($Path)) { throw "Private SDK directory must be absolute: $Path" }
    $full = [IO.Path]::GetFullPath($Path)
    $rel = (RelativePath $Inputs $full).Replace('\','/').TrimEnd('/')
    if ($rel.StartsWith('../') -or $rel -eq '..' -or [IO.Path]::IsPathRooted($rel) -or
        -not (Test-Path -LiteralPath $full -PathType Container) -or
        -not @($lockData.inputs | Where-Object { $_.path.StartsWith($rel + '/', [StringComparison]::OrdinalIgnoreCase) }).Count) {
        throw "Missing locked private SDK closure: $Path"
    }
    return $full
}
function Read-WhisperToolchain([string]$Path) {
    $declarations = @{}
    $fileKeys = @('CMAKE_C_COMPILER','CMAKE_CXX_COMPILER','CMAKE_RC_COMPILER','CMAKE_LINKER','CMAKE_AR','CMAKE_MT')
    $directoryKeys = @('CMAKE_SYSROOT','CMAKE_FIND_ROOT_PATH','CMAKE_C_STANDARD_INCLUDE_DIRECTORIES','CMAKE_CXX_STANDARD_INCLUDE_DIRECTORIES','CMAKE_LIBRARY_PATH')
    foreach ($line in [IO.File]::ReadAllLines($Path)) {
        if ($line -match '^\s*(#.*)?$') { continue }
        if ($line -cnotmatch '^\s*set\((CMAKE_[A-Z_]+) "([^";$`\r\n]+)"\)\s*$') { throw 'Unsupported toolchain statement; only literal set(NAME "value") declarations are accepted.' }
        $key = $Matches[1]; $value = $Matches[2]
        if ($declarations.ContainsKey($key)) { throw "Duplicate toolchain declaration: $key" }
        if ($value.Contains('\')) { throw 'Use literal forward-slash paths in CMake toolchain declarations; backslash escapes are forbidden.' }
        if ($key -in $fileKeys) {
            $value = Locked-WhisperFile $value
            if ([IO.Path]::GetExtension($value) -ine '.exe') { throw "Private native tool must be an EXE, not a shell recipe: $key" }
        }
        elseif ($key -in $directoryKeys) {
            # Lists of SDK include/library directories are explicit, never host defaults.
            $value = Locked-WhisperDirectory $value
        } elseif (($key -eq 'CMAKE_SYSTEM_NAME' -and $value -ceq 'Windows') -or
                  ($key -eq 'CMAKE_SYSTEM_PROCESSOR' -and $value -ceq 'AMD64')) { }
        else { throw "Unsupported toolchain declaration: $key" }
        $declarations[$key] = $value
    }
    foreach ($key in @($fileKeys + $directoryKeys + @('CMAKE_SYSTEM_NAME','CMAKE_SYSTEM_PROCESSOR'))) {
        if (-not $declarations.ContainsKey($key)) { throw "Missing explicit private toolchain/SDK declaration: $key" }
    }
    return $declarations
}
function Assert-WhisperCache([string]$Path, $Declarations) {
    $cache = @{}
    foreach ($line in [IO.File]::ReadAllLines($Path)) {
        if ($line -match '^([^#/:][^:]*):[^=]+=(.*)$') {
            if ($cache.ContainsKey($Matches[1])) { throw 'Duplicate CMake cache entry.' }
            $cache[$Matches[1]] = $Matches[2]
        }
    }
    foreach ($key in @('CMAKE_C_COMPILER','CMAKE_CXX_COMPILER','CMAKE_RC_COMPILER','CMAKE_LINKER','CMAKE_AR','CMAKE_MT','CMAKE_MAKE_PROGRAM','CMAKE_TOOLCHAIN_FILE')) {
        if (-not $cache.ContainsKey($key)) { throw "Unconfirmed private tool in CMakeCache: $key" }
        $confirmed = Locked-WhisperFile $cache[$key]
        if ($confirmed -ine $Declarations[$key]) { throw "CMakeCache changed private tool: $key" }
    }
    foreach ($key in @('CMAKE_C_COMPILER_LAUNCHER','CMAKE_CXX_COMPILER_LAUNCHER','CMAKE_RULE_LAUNCH_COMPILE','CMAKE_RULE_LAUNCH_LINK')) {
        if ($cache[$key]) { throw "Unexpected CMake launcher: $key" }
    }
    if ($cache['CMAKE_BUILD_TYPE'] -cne 'Release' -or $cache['CMAKE_GENERATOR'] -cne 'Ninja') { throw 'Unexpected CMake configuration.' }
}
if (-not $BuildWhisperBatch -or -not ($Inputs -and $InputLock)) {
    $reason = if (-not $BuildWhisperBatch) { 'Whisper batch requires explicit -BuildWhisperBatch; no native build attempted.' } else { 'Whisper batch requires both Inputs and InputLock with a complete offline source/toolchain/SDK/license closure.' }
    $results += @{component_id='whisper-batch'; build='pending_build'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason=$reason}
} else {
    $whisperFailure = $null
    $savedEnvironment = @{}
    try {
        Assert-Inputs
        $cmake = Locked-WhisperFile (Join-Path $Inputs 'cmake\bin\cmake.exe')
        $ninja = Locked-WhisperFile (Join-Path $Inputs 'ninja\ninja.exe')
        $toolchain = Locked-WhisperFile (Join-Path $Inputs 'cmake\toolchain.cmake')
        $null = Locked-WhisperFile (Join-Path $Inputs 'whisper.cpp\CMakeLists.txt')
        $declarations = Read-WhisperToolchain $toolchain
        $declarations['CMAKE_MAKE_PROGRAM'] = $ninja
        $declarations['CMAKE_TOOLCHAIN_FILE'] = $toolchain
        # Require actual declared license files; never collect arbitrary input trees or weights.
        $licenses = @($lockData.inputs | Where-Object { $_.path -match '(^|/)(LICENSE|COPYING|NOTICE)([.][A-Za-z0-9_-]+)?$' })
        if (-not @($licenses | Where-Object { $_.path -eq 'whisper.cpp/LICENSE' }).Count) { throw 'Missing locked whisper.cpp/LICENSE.' }
        $stage = Join-Path $Output 'whisper-batch-stage'
        New-Item -ItemType Directory -Path $stage | Out-Null
        # No host PATH, Visual Studio, SDK, compiler flags, package registry or venv.
        foreach ($name in @('PATH','CC','CXX','RC','CFLAGS','CXXFLAGS','CPPFLAGS','LDFLAGS','CL','_CL_','LINK','INCLUDE','LIB','LIBPATH','WindowsSdkDir','WindowsSDKVersion','VCToolsInstallDir','VSINSTALLDIR','CMAKE_PREFIX_PATH','CMAKE_TOOLCHAIN_FILE','CMAKE_GENERATOR','CMAKE_PROJECT_INCLUDE','CMAKE_PROJECT_INCLUDE_BEFORE')) {
            $savedEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
            [Environment]::SetEnvironmentVariable($name, $null, 'Process')
        }
        $env:PATH = ((@((Split-Path $cmake), (Split-Path $ninja), (Split-Path $declarations['CMAKE_C_COMPILER']), (Split-Path $declarations['CMAKE_CXX_COMPILER'])) | Select-Object -Unique) -join [IO.Path]::PathSeparator)
        # whisper-cli lives under examples: enable that directory but build ONLY
        # its target, never server/stream/other examples or the default all target.
        $configure = @('-S',(Join-Path $Inputs 'whisper.cpp'),'-B',$stage,'-G','Ninja',
            '-DCMAKE_BUILD_TYPE=Release',('-DCMAKE_MAKE_PROGRAM:FILEPATH=' + $ninja),('-DCMAKE_TOOLCHAIN_FILE:FILEPATH=' + $toolchain),
            '-DCMAKE_FIND_USE_SYSTEM_ENVIRONMENT_PATH=OFF','-DCMAKE_FIND_USE_CMAKE_ENVIRONMENT_PATH=OFF',
            '-DCMAKE_FIND_USE_CMAKE_SYSTEM_PATH=OFF','-DCMAKE_FIND_USE_PACKAGE_REGISTRY=OFF','-DCMAKE_FIND_USE_SYSTEM_PACKAGE_REGISTRY=OFF',
            '-DCMAKE_FIND_ROOT_PATH_MODE_PROGRAM=ONLY','-DCMAKE_FIND_ROOT_PATH_MODE_LIBRARY=ONLY','-DCMAKE_FIND_ROOT_PATH_MODE_INCLUDE=ONLY','-DCMAKE_FIND_ROOT_PATH_MODE_PACKAGE=ONLY',
            '-DCMAKE_C_COMPILER_LAUNCHER=','-DCMAKE_CXX_COMPILER_LAUNCHER=','-DCMAKE_SUPPRESS_REGENERATION=ON',
            '-DFETCHCONTENT_FULLY_DISCONNECTED=ON','-DFETCHCONTENT_UPDATES_DISCONNECTED=ON',
            '-DBUILD_SHARED_LIBS=OFF','-DBUILD_TESTING=OFF','-DWHISPER_BUILD_TESTS=OFF','-DWHISPER_BUILD_SERVER=OFF',
            '-DWHISPER_BUILD_EXAMPLES=ON','-DWHISPER_SDL2=OFF','-DWHISPER_CURL=OFF','-DWHISPER_FFMPEG=OFF',
            '-DWHISPER_COREML=OFF','-DWHISPER_OPENVINO=OFF','-DWHISPER_CCACHE=OFF','-DGGML_CCACHE=OFF','-DGGML_BACKEND_DL=OFF','-DGGML_NATIVE=OFF',
            '-DGGML_CUDA=OFF','-DGGML_HIP=OFF','-DGGML_HIPBLAS=OFF','-DGGML_VULKAN=OFF','-DGGML_METAL=OFF','-DGGML_SYCL=OFF',
            '-DGGML_OPENCL=OFF','-DGGML_BLAS=OFF','-DGGML_RPC=OFF','-DGGML_CANN=OFF','-DGGML_MUSA=OFF','-DGGML_OPENMP=OFF',
            ('-DCMAKE_RUNTIME_OUTPUT_DIRECTORY:PATH=' + (Join-Path $stage 'bin')))
        # Pin the prevalidated compiler/SDK declarations before configure can probe a compiler.
        foreach ($key in $declarations.Keys) {
            if ($key -in @('CMAKE_MAKE_PROGRAM','CMAKE_TOOLCHAIN_FILE')) { continue }
            $configure += ('-D' + $key + ':STRING=' + $declarations[$key].Replace('\','/'))
        }
        Run $cmake $configure
        Assert-WhisperCache (Join-Path $stage 'CMakeCache.txt') $declarations
        # Restore Go's environment for input verification, then use the private build environment again.
        $privatePath = $env:PATH
        $env:PATH = $savedEnvironment['PATH']
        Assert-Inputs
        $env:PATH = $privatePath
        Run $cmake @('--build',$stage,'--config','Release','--target','whisper-cli')
        Assert-WhisperCache (Join-Path $stage 'CMakeCache.txt') $declarations
        $env:PATH = $savedEnvironment['PATH']
        Assert-Inputs
        $bin = Join-Path $stage 'bin'
        $entry = Join-Path $bin 'whisper-cli.exe'
        if (-not (Test-Path -LiteralPath $entry -PathType Leaf)) { throw 'Missing fixed Release bin/whisper-cli.exe output.' }
        $dir = Join-Path $Output ('model-center\components\whisper-batch\' + $Version)
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        foreach ($file in @((Get-Item -LiteralPath $entry)) + @(Get-ChildItem -LiteralPath $bin -Filter '*.dll' -File)) {
            if ($file.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Linked native output forbidden.' }
            Copy-Item -LiteralPath $file.FullName -Destination $dir
        }
        foreach ($license in $licenses) {
            $from = Locked-WhisperFile (Join-Path $Inputs $license.path)
            $target = Join-Path $dir ('licenses/' + $license.path)
            New-Item -ItemType Directory -Path (Split-Path $target) -Force | Out-Null
            Copy-Item -LiteralPath $from -Destination $target
        }
        $pins = @($lockData.inputs | ForEach-Object {@{name=$_.path; version=$_.version; sha256=$_.sha256; license=$_.license}})
        Manifest 'whisper-batch' $dir 'whisper-cli.exe' 'native' $pins @('whisper-asr','whisper-vad') ''
        # Stock whisper-cli has no guaranteed --component-info metadata entry.
        # Never execute --help, a model, or fabricate a startup-report to claim success.
    } catch {
        $whisperFailure = $_.Exception.Message
    } finally {
        foreach ($name in $savedEnvironment.Keys) { [Environment]::SetEnvironmentVariable($name, $savedEnvironment[$name], 'Process') }
        try { Assert-Inputs } catch { $whisperFailure = 'Whisper input post-verification failed: ' + $_.Exception.Message }
    }
    if ($whisperFailure) {
        $results += @{component_id='whisper-batch'; build='failed'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason=$whisperFailure}
    } else {
        $results += @{component_id='whisper-batch'; build='built'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason='Native Release whisper-cli built; --component-info is not confirmed implemented, so no startup execution or startup-report was produced. No streaming protocol claimed.'}
    }
}
$results += @{component_id='whisper-stream'; build='pending_build'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason='Missing native --fengshen-stream-v1 implementation; ordinary whisper-cli is not a streaming implementation.'}
$results += @{component_id='haar-consumer'; build='pending_build'; startup_test='not_tested'; clean_environment='not_verified'; inference='not_tested'; reason='Existing Go consumer build evidence not supplied; XML is data only.'}
# Revalidate sources after compilation; refuse evidence for a moving source tree.
Assert-Inputs
JsonFile (Join-Path $Output 'build-results.json') $results
JsonFile (Join-Path $Output 'resource-layout.json') @{schema=1; center='model-center/fengshen-model-center.exe'; components='model-center/components'; root_kind='installed'; model_roots=@(); haar_files=@()}
Run $go @('-C', $module, 'run', './build', '-mode', 'delivery', '-root', $Output)
$exe = Join-Path $Output 'model-center\fengshen-model-center.exe'
$manifest = Join-Path $centerDir 'manifest.json'
$centerSHA = (Get-FileHash $exe -Algorithm SHA256).Hash.ToLower()
$deliverySHA = (Get-FileHash (Join-Path $Output 'model-center\delivery.json') -Algorithm SHA256).Hash.ToLower()
$injection = "-X fengshen-slicer/model_center/integration.CenterSHA256=$centerSHA -X fengshen-slicer/model_center/integration.DeliverySHA256=$deliverySHA"
JsonFile (Join-Path $Output 'engine-build-inputs.json') @{schema=1; executable_relative='model-center/fengshen-model-center.exe'; executable_sha256=$centerSHA; manifest_sha256=(Get-FileHash $manifest -Algorithm SHA256).Hash.ToLower(); delivery_sha256=$deliverySHA; ldflags=$injection; dev_ldflags=($injection + ' -X fengshen-slicer/internal/build.Flavor=internal'); inference='not_tested'}
if ($BuildEngines) {
    $engineResults = @()
    foreach ($edition in @('admin','dev','user')) {
        Assert-Inputs
        $backend = Join-Path $repo ('src\' + $edition + '_client\backend')
        $engineRoot = Join-Path $Output ('engines\' + $edition)
        New-Item -ItemType Directory -Path $engineRoot -Force | Out-Null
        # Mirror exactly the files bound by delivery, plus its digest-pinned file.
        # Component binaries are also required by the read-only component manager.
        Copy-Item (Join-Path $Output 'model-center') (Join-Path $engineRoot 'model-center') -Recurse
        $delivery = Get-Content (Join-Path $Output 'model-center\delivery.json') -Raw | ConvertFrom-Json
        foreach ($file in $delivery.files) {
            if ($file.path.StartsWith('model-center/')) { continue }
            $target = Join-Path $engineRoot $file.path
            New-Item -ItemType Directory -Path (Split-Path $target) -Force | Out-Null
            Copy-Item (Join-Path $Output $file.path) $target
        }
        $flags = $injection
        if ($edition -eq 'dev') { $flags += ' -X fengshen-slicer/internal/build.Flavor=internal' }
        Run $go @('-C', $backend, 'test', '-count=1', './cmd/fengshen-engine')
        Run $go @('-C', $backend, 'vet', './cmd/fengshen-engine')
        Run $go @('-C', $backend, 'build', '-trimpath', '-buildvcs=false', '-ldflags', $flags, '-o', (Join-Path $engineRoot 'fengshen-engine.exe'), './cmd/fengshen-engine')
        Assert-Inputs
        Run $go @('-C', $module, 'run', './build', '-mode', 'delivery', '-root', $engineRoot)
        $copiedSHA = (Get-FileHash (Join-Path $engineRoot 'model-center\delivery.json') -Algorithm SHA256).Hash.ToLower()
        if ($copiedSHA -cne $deliverySHA) { throw 'Copied engine resource delivery digest mismatch.' }
        $engineResults += @{edition=$edition; build='built'; test='passed'; vet='passed'; executable_sha256=(Get-FileHash (Join-Path $engineRoot 'fengshen-engine.exe') -Algorithm SHA256).Hash.ToLower(); center_sha256=$centerSHA; delivery_sha256=$deliverySHA; ldflags=$flags; startup_test='not_tested'; inference='not_tested'}
        JsonFile (Join-Path $Output 'engine-build-results.json') $engineResults
    }
}
Assert-Inputs
Write-Output "Local artifacts: $Output. No clean-environment or inference verification claimed."
