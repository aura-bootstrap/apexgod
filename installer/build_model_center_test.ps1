# Offline contract checks; does not invoke make_all or create build products.
$ErrorActionPreference = 'Stop'
$scriptPath = Join-Path $PSScriptRoot 'build_model_center.ps1'
$tokens=$null; $errors=$null
$ast = [Management.Automation.Language.Parser]::ParseFile($scriptPath,[ref]$tokens,[ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
$source = [IO.File]::ReadAllText($scriptPath)
foreach ($required in @(
    '[switch]$BuildEngines',
    '-X main.buildVersion=$Version',
    "[string]`$StartupReportRef = 'startup-report.json'",
    'startup_report_ref=$StartupReportRef',
    "components='model-center/components'",
    'model-center\components\model-center\',
    '-X fengshen-slicer/model_center/integration.CenterSHA256=$centerSHA',
    '-X fengshen-slicer/model_center/integration.DeliverySHA256=$deliverySHA',
    "' -X fengshen-slicer/internal/build.Flavor=internal'",
    "startup_test='passed'; metadata_only=",
    "clean_environment='not_verified'",
    "protocol_evidence='not_declared'",
    '$info.version -cne $Version',
    "'snapshot', '-root', $" + 'repo',
    "'verify-snapshot', '-root', $" + 'repo',
    "'test', './...'",
    "'vet', './...'"
)) {
    if (-not $source.Contains($required)) { throw "Missing build contract: $required" }
}
foreach ($forbidden in @('pending_integration_build','component_info_passed','DevelopmentKey','make_all.ps1','git commit','git push')) {
    if ($source.Contains($forbidden)) { throw "Forbidden pipeline contract: $forbidden" }
}
# No engine is built unless the explicit switch gates that block.
$gates = @($ast.FindAll({param($n) $n -is [Management.Automation.Language.IfStatementAst] -and $n.Clauses[0].Item1.Extent.Text -eq '$BuildEngines'},$true))
if ($gates.Count -ne 3) { throw 'Expected explicit engine input and engine build gates.' }
# Parse/source contracts only: never dot-source the build or execute third-party tools.
if (-not @($ast.ParamBlock.Parameters | Where-Object { $_.Name.VariablePath.UserPath -eq 'BuildWhisperBatch' -and $_.StaticType -eq [switch] }).Count) { throw 'Missing explicit Whisper switch.' }
$whisperGates = @($ast.FindAll({param($n) $n -is [Management.Automation.Language.IfStatementAst] -and $n.Clauses[0].Item1.Extent.Text -eq '-not $BuildWhisperBatch -or -not ($Inputs -and $InputLock)'},$true))
if ($whisperGates.Count -ne 1 -or -not $whisperGates[0].ElseClause) { throw 'Whisper requires switch AND paired locked inputs.' }
$pending = $whisperGates[0].Clauses[0].Item2.Extent.Text
$native = $whisperGates[0].ElseClause.Extent.Text
if ($pending -notmatch "pending_build" -or $pending -match 'Run \$cmake') { throw 'Disabled Whisper must stay pending without execution.' }
foreach ($required in @(
    'cmake\bin\cmake.exe','ninja\ninja.exe','cmake\toolchain.cmake','whisper.cpp\CMakeLists.txt',
    "'-S'","'-B'","'-G','Ninja'",'-DCMAKE_BUILD_TYPE=Release',
    '-DCMAKE_MAKE_PROGRAM:FILEPATH=','-DCMAKE_TOOLCHAIN_FILE:FILEPATH=',
    '-DCMAKE_FIND_USE_SYSTEM_ENVIRONMENT_PATH=OFF','-DCMAKE_FIND_USE_CMAKE_ENVIRONMENT_PATH=OFF',
    '-DCMAKE_FIND_USE_CMAKE_SYSTEM_PATH=OFF','-DCMAKE_FIND_USE_PACKAGE_REGISTRY=OFF','-DCMAKE_FIND_USE_SYSTEM_PACKAGE_REGISTRY=OFF',
    '-DCMAKE_FIND_ROOT_PATH_MODE_PROGRAM=ONLY','-DCMAKE_FIND_ROOT_PATH_MODE_LIBRARY=ONLY',
    '-DFETCHCONTENT_FULLY_DISCONNECTED=ON','-DFETCHCONTENT_UPDATES_DISCONNECTED=ON',
    '-DCMAKE_SUPPRESS_REGENERATION=ON','-DWHISPER_CCACHE=OFF','-DGGML_CCACHE=OFF',
    '-DBUILD_SHARED_LIBS=OFF','-DBUILD_TESTING=OFF','-DWHISPER_BUILD_TESTS=OFF','-DWHISPER_BUILD_SERVER=OFF',
    '-DWHISPER_BUILD_EXAMPLES=ON','-DWHISPER_SDL2=OFF','-DWHISPER_CURL=OFF','-DWHISPER_FFMPEG=OFF',
    '-DWHISPER_COREML=OFF','-DWHISPER_OPENVINO=OFF','-DGGML_BACKEND_DL=OFF','-DGGML_NATIVE=OFF',
    '-DGGML_CUDA=OFF','-DGGML_HIP=OFF','-DGGML_VULKAN=OFF','-DGGML_METAL=OFF','-DGGML_SYCL=OFF',
    '-DGGML_OPENCL=OFF','-DGGML_BLAS=OFF','-DGGML_RPC=OFF','-DGGML_CANN=OFF','-DGGML_MUSA=OFF',
    "'--config','Release','--target','whisper-cli'",'whisper-batch-stage',
    "-Filter '*.dll' -File",'ReparsePoint',"'whisper.cpp/LICENSE'",'licenses/',
    "name=`$_.path; version=`$_.version; sha256=`$_.sha256; license=`$_.license",
    "Manifest 'whisper-batch' `$dir 'whisper-cli.exe' 'native' `$pins @('whisper-asr','whisper-vad') ''",
    "build='built'; startup_test='not_tested'",'--component-info is not confirmed implemented',
    "`$savedEnvironment['PATH']",'finally','Assert-Inputs'
)) {
    if (-not $native.Contains($required)) { throw "Missing native Whisper contract: $required" }
}
$functions = @{}
foreach ($f in $ast.FindAll({param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst]},$true)) { $functions[$f.Name] = $f.Body.Extent.Text }
foreach ($required in @('CMAKE_C_COMPILER','CMAKE_CXX_COMPILER','CMAKE_RC_COMPILER','CMAKE_LINKER','CMAKE_AR','CMAKE_MT','CMAKE_SYSROOT','CMAKE_FIND_ROOT_PATH','CMAKE_C_STANDARD_INCLUDE_DIRECTORIES','CMAKE_CXX_STANDARD_INCLUDE_DIRECTORIES','CMAKE_LIBRARY_PATH','Locked-WhisperFile','Locked-WhisperDirectory','Unsupported toolchain statement','Missing explicit private toolchain/SDK declaration','backslash escapes are forbidden')) {
    if (-not $functions['Read-WhisperToolchain'].Contains($required)) { throw "Missing pre-configure toolchain validation: $required" }
}
foreach ($required in @('CMAKE_C_COMPILER','CMAKE_CXX_COMPILER','CMAKE_MAKE_PROGRAM','CMAKE_TOOLCHAIN_FILE','Locked-WhisperFile','Unconfirmed private tool','CMakeCache changed private tool','CMAKE_C_COMPILER_LAUNCHER','CMAKE_RULE_LAUNCH_LINK')) {
    if (-not $functions['Assert-WhisperCache'].Contains($required)) { throw "Missing cache tool confirmation: $required" }
}
foreach ($required in @('IsPathRooted','GetFullPath','RelativePath','$lockData.inputs.path','PathType Leaf')) {
    if (-not $functions['Locked-WhisperFile'].Contains($required)) { throw "Missing locked private file check: $required" }
}
foreach ($required in @('External input lock changed','verify-lock','-Recurse -Force -File','Unpinned offline input')) {
    if (-not $functions['Assert-Inputs'].Contains($required)) { throw "Missing repeated complete input lock check: $required" }
}
# Assert configure/build ordering, including validation BEFORE configure probes tools.
$steps = @('Assert-Inputs','$declarations = Read-WhisperToolchain','Run $cmake $configure','Assert-WhisperCache','Assert-Inputs',"Run `$cmake @('--build'",'Assert-WhisperCache','Assert-Inputs',"Manifest 'whisper-batch'")
$position = 0
foreach ($step in $steps) {
    $next = $native.IndexOf($step, $position, [StringComparison]::Ordinal)
    if ($next -lt 0) { throw "Missing ordered native build gate: $step" }
    $position = $next + $step.Length
}
# Inspect actual command ASTs, not comments, to forbid smoke/recipe/host discovery shortcuts.
$commands = @($whisperGates[0].ElseClause.FindAll({param($n) $n -is [Management.Automation.Language.CommandAst]},$true))
foreach ($command in $commands) {
    if ($command.Extent.Text -match 'Metadata-Smoke|Get-Command|Invoke-Expression|Start-Process|--help|--component-info|startup-report\.json|Copy-Item[^\r\n]*-Recurse') { throw 'Native branch must not execute metadata, shell recipes or recursive collection.' }
}
if ($native -match "startup_test='passed'|protocols=|--fengshen-stream-v1") { throw 'Native batch must not claim startup or streaming success.' }
if (-not $source.Contains("protocols=@()") -or -not $source.Contains('Missing native --fengshen-stream-v1 implementation; ordinary whisper-cli is not a streaming implementation.')) { throw 'Streaming must remain explicitly pending and protocols empty.' }
# Execute only the parsed validation functions against private files, never the build pipeline.
foreach ($name in @('RelativePath','Locked-WhisperFile','Locked-WhisperDirectory','Read-WhisperToolchain','Assert-WhisperCache')) {
    $definition = @($ast.FindAll({param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq $name},$true))
    if ($definition.Count -ne 1) { throw "Missing unique validation function: $name" }
    . ([scriptblock]::Create($definition[0].Extent.Text))
}
function Expect-Rejected([scriptblock]$Action, [string]$Message) {
    $rejected = $false
    try { & $Action | Out-Null } catch { $rejected = $true }
    if (-not $rejected) { throw "Validation unexpectedly accepted: $Message" }
}
$fixture = Join-Path ([IO.Path]::GetTempPath()) ('center-build-contract-' + [Guid]::NewGuid().ToString('N'))
try {
    $Inputs = Join-Path $fixture 'inputs'
    $sdk = Join-Path $Inputs 'sdk'
    New-Item -ItemType Directory -Path $sdk -Force | Out-Null
    $tool = Join-Path $Inputs 'native.exe'
    # A genuine host binary supplies metadata only; it is never executed here.
    Copy-Item -LiteralPath ([Diagnostics.Process]::GetCurrentProcess().MainModule.FileName) -Destination $tool
    $header = Join-Path $sdk 'header.h'
    [IO.File]::WriteAllText($header, 'contract fixture')
    $lockData = [pscustomobject]@{inputs=@([pscustomobject]@{path='native.exe'},[pscustomobject]@{path='sdk/header.h'})}
    if ((Locked-WhisperFile $tool) -ine $tool -or (Locked-WhisperDirectory $sdk) -ine $sdk) { throw 'Locked private file/directory rejected.' }
    Expect-Rejected { Locked-WhisperFile 'native.exe' } 'relative tool'
    Expect-Rejected { Locked-WhisperFile (Join-Path $Inputs 'missing.exe') } 'missing or unpinned tool'
    $outside = Join-Path $fixture 'outside.txt'
    [IO.File]::WriteAllText($outside, 'outside')
    Expect-Rejected { Locked-WhisperFile $outside } 'tool outside input tree'
    Expect-Rejected { Locked-WhisperDirectory $fixture } 'parent SDK directory'
    $empty = Join-Path $Inputs 'empty'
    New-Item -ItemType Directory -Path $empty | Out-Null
    Expect-Rejected { Locked-WhisperDirectory $empty } 'SDK without locked closure'
    $toolchainPath = Join-Path $fixture 'toolchain.cmake'
    $toolForward = $tool.Replace('\','/')
    $sdkForward = $sdk.Replace('\','/')
    $lines = @('set(CMAKE_SYSTEM_NAME "Windows")','set(CMAKE_SYSTEM_PROCESSOR "AMD64")')
    foreach ($key in @('CMAKE_C_COMPILER','CMAKE_CXX_COMPILER','CMAKE_RC_COMPILER','CMAKE_LINKER','CMAKE_AR','CMAKE_MT')) {
        $lines += ('set(' + $key + ' "' + $toolForward + '")')
    }
    foreach ($key in @('CMAKE_SYSROOT','CMAKE_FIND_ROOT_PATH','CMAKE_C_STANDARD_INCLUDE_DIRECTORIES','CMAKE_CXX_STANDARD_INCLUDE_DIRECTORIES','CMAKE_LIBRARY_PATH')) {
        $lines += ('set(' + $key + ' "' + $sdkForward + '")')
    }
    [IO.File]::WriteAllLines($toolchainPath, $lines)
    $declarations = Read-WhisperToolchain $toolchainPath
    if ($declarations['CMAKE_C_COMPILER'] -ine $tool) { throw 'Private compiler declaration not resolved.' }
    foreach ($extra in @('include(host.cmake)','set(CMAKE_C_COMPILER "${ENV_CC}")','set(CMAKE_C_FLAGS "host")',('set(CMAKE_C_COMPILER "' + $toolForward + '")'))) {
        [IO.File]::WriteAllLines($toolchainPath, @($lines) + @($extra))
        Expect-Rejected { Read-WhisperToolchain $toolchainPath } $extra
    }
    [IO.File]::WriteAllText($toolchainPath, 'set(CMAKE_SYSTEM_NAME "Windows")')
    Expect-Rejected { Read-WhisperToolchain $toolchainPath } 'incomplete compiler/SDK declarations'
    $cachePath = Join-Path $fixture 'CMakeCache.txt'
    $cacheLines = @('CMAKE_BUILD_TYPE:STRING=Release','CMAKE_GENERATOR:INTERNAL=Ninja')
    foreach ($key in @('CMAKE_C_COMPILER','CMAKE_CXX_COMPILER','CMAKE_RC_COMPILER','CMAKE_LINKER','CMAKE_AR','CMAKE_MT','CMAKE_MAKE_PROGRAM','CMAKE_TOOLCHAIN_FILE')) {
        $declarations[$key] = $tool
        $cacheLines += ($key + ':FILEPATH=' + $toolForward)
    }
    [IO.File]::WriteAllLines($cachePath, $cacheLines)
    Assert-WhisperCache $cachePath $declarations
    foreach ($extra in @('CMAKE_C_COMPILER_LAUNCHER:STRING=host-launcher','CMAKE_RULE_LAUNCH_LINK:STRING=host-linker','CMAKE_C_COMPILER:FILEPATH=host.exe')) {
        [IO.File]::WriteAllLines($cachePath, @($cacheLines) + @($extra))
        Expect-Rejected { Assert-WhisperCache $cachePath $declarations } $extra
    }
    [IO.File]::WriteAllLines($cachePath, @($cacheLines | Where-Object { -not $_.StartsWith('CMAKE_C_COMPILER:') }))
    Expect-Rejected { Assert-WhisperCache $cachePath $declarations } 'missing compiler cache entry'
    [IO.File]::WriteAllLines($cachePath, @($cacheLines | ForEach-Object { $_.Replace('CMAKE_BUILD_TYPE:STRING=Release','CMAKE_BUILD_TYPE:STRING=Debug') }))
    Expect-Rejected { Assert-WhisperCache $cachePath $declarations } 'Debug configuration'
    [IO.File]::WriteAllLines($cachePath, @($cacheLines | ForEach-Object { $_.Replace('CMAKE_C_COMPILER:FILEPATH=' + $toolForward,'CMAKE_C_COMPILER:FILEPATH=' + $outside.Replace('\','/')) }))
    Expect-Rejected { Assert-WhisperCache $cachePath $declarations } 'external compiler cache entry'
} finally {
    if (Test-Path -LiteralPath $fixture) { Remove-Item -LiteralPath $fixture -Recurse -Force }
}
Write-Output 'build_model_center installer contracts and isolated validation tests passed.'
