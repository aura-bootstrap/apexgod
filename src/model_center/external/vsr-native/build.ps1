param(
    [Parameter(Mandatory=$true)][string]$DependencyRoot,
    [Parameter(Mandatory=$true)][string]$BuildDirectory,
    [Parameter(Mandatory=$true)][string]$TestOcrModel,
    [switch]$Cuda
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../../..')).TrimEnd('\','/')
$build = [IO.Path]::GetFullPath($BuildDirectory).TrimEnd('\','/')
$buildRoot = [IO.Path]::GetFullPath((Join-Path $repo 'build'))
$insideBuild = $build.StartsWith($buildRoot + '\', [StringComparison]::OrdinalIgnoreCase)
$external = $build.StartsWith('W:\QoderCN\', [StringComparison]::OrdinalIgnoreCase)
if ($BuildDirectory -notmatch '^[Ww]:[\\/]' -or (-not $insideBuild -and -not $external)) { throw 'Use a new absolute build directory under W:/QoderCN or <repo>/build' }
if (Test-Path -LiteralPath $build) { throw 'Build directory must not exist; no overwrite or source reuse' }
if ($DependencyRoot -notmatch '^[A-Za-z]:[\\/]') { throw 'DependencyRoot must be absolute' }
if ($TestOcrModel -notmatch '^[A-Za-z]:[\\/]' -or -not (Test-Path -LiteralPath $TestOcrModel -PathType Leaf)) { throw 'TestOcrModel must be an existing absolute PP-OCRv5 mobile model path' }
function Hash([string]$Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
function JsonFile($Value, [string]$Path) { [IO.File]::WriteAllText($Path, ($Value | ConvertTo-Json -Depth 30), [Text.UTF8Encoding]::new($false)) }
function Native([string]$Program, [string[]]$Arguments, [string]$Log) {
    $ErrorActionPreference = 'Continue'
    $lines = @(& $Program @Arguments 2>&1 | ForEach-Object { [string]$_ })
    $code = $LASTEXITCODE
    [IO.File]::WriteAllLines($Log, [string[]]$lines, [Text.UTF8Encoding]::new($false))
    JsonFile @{program=$Program; arguments=$Arguments; exit_code=$code} ($Log + '.command.json')
    if ($code -ne 0) { throw "Native command failed with exit code ${code}: $Program; see $Log" }
    return $lines
}
$ortVersion = '1.24.4'
$opencvVersion = '4.10.0'
$torchVersion = $(if ($Cuda) { '2.7.1+cu126' } else { '2.7.1+cpu' })
$version = $(if ($Cuda) { 'vsr-1.4.0-native-v1-cuda' } else { 'vsr-1.4.0-native-v1' })
$driverRequirements = @('Windows x64 CPU')
if ($Cuda) { $driverRequirements = @('Windows x64; NVIDIA driver with CUDA 12.6 support optional, CPU fallback') }
$ortArchive = Join-Path $DependencyRoot 'onnxruntime-directml.zip'
$opencvArchive = Join-Path $DependencyRoot 'opencv.tar.gz'
$clipperArchive = Join-Path $DependencyRoot 'clipper2.zip'
$torchArchive = Join-Path $DependencyRoot $(if ($Cuda) { 'libtorch-cu126.zip' } else { 'libtorch-cpu.zip' })
$torchSha = $(if ($Cuda) { '3d63369698dd145ae11c4a0629c51014a05b4bead4a5aac76f784cfaa7543b8b' } else { 'a294845080d67ff579073b7b6e17e7da1cc856dde6e63fca2d71498b482580f8' })
$json = Join-Path $DependencyRoot 'json.hpp'
$jsonLicense = Join-Path $DependencyRoot 'json-LICENSE.MIT'
$ffmpeg = Join-Path $DependencyRoot 'ffmpeg.exe'
if ((Hash $ortArchive) -cne '57e9f11b73437bef7a309496135d4c1f96b1a8e9ddba60013fa27bfc1d788681') { throw 'ONNX Runtime archive SHA mismatch' }
if ((Hash $opencvArchive) -cne 'b2171af5be6b26f7a06b1229948bbb2bdaa74fcf5cd097e0af6378fce50a6eb9') { throw 'OpenCV archive SHA mismatch' }
if ((Hash $clipperArchive) -cne 'ebb6d9833a779a0d4bd4aa70daa7dda55116eb5b5f860221eac9ebb9f3a9530d') { throw 'Clipper2 archive SHA mismatch' }
if ((Hash $torchArchive) -cne $torchSha) { throw 'LibTorch archive SHA mismatch' }
if ((Hash $json) -ne 'aaf127c04cb31c406e5b04a63f1ae89369fccde6d8fa7cdda1ed4f32dfc5de63') { throw 'JSON header SHA mismatch' }
if ((Hash $jsonLicense) -ne '46a65cffd1ea955132d95a8dd921640714a8d6b537d2e4e482d31145ae95b603') { throw 'JSON license SHA mismatch' }
if ((Hash $ffmpeg) -cne '78c5b75623a0ac03c0fb9b047474685127f453bc6cef00b9af7d80e9eaf50c96') { throw 'FFmpeg binary SHA mismatch' }
New-Item -ItemType Directory -Path $build | Out-Null
trap {
    if (Test-Path -LiteralPath $build) { JsonFile @{schema=1; build='failed'; reason=$_.Exception.Message; clean_environment='not_verified'; inference='not_tested'} (Join-Path $build 'build-failure.json') }
    throw $_
}
$dependencyDir = Join-Path $build 'verified-source'
New-Item -ItemType Directory -Path $dependencyDir | Out-Null
$tar = "$env:SystemRoot\System32\tar.exe"
$null = Native $tar @('-xzf', $opencvArchive, '-C', $dependencyDir) (Join-Path $build 'extract-opencv.log')
Expand-Archive -LiteralPath $ortArchive -DestinationPath (Join-Path $dependencyDir 'onnxruntime')
Expand-Archive -LiteralPath $torchArchive -DestinationPath $dependencyDir
Expand-Archive -LiteralPath $clipperArchive -DestinationPath $dependencyDir
$ort = Join-Path $dependencyDir 'onnxruntime'
$torch = Join-Path $dependencyDir 'libtorch'
$clipper = Join-Path $dependencyDir 'Clipper2-Clipper2_1.5.4'
$opencv = Join-Path $dependencyDir ('opencv-' + $opencvVersion)
foreach ($path in @((Join-Path $ort 'LICENSE'), (Join-Path $ort 'ThirdPartyNotices.txt'), (Join-Path $ort 'build/native/include/onnxruntime_cxx_api.h'), (Join-Path $ort 'runtimes/win-x64/native/onnxruntime.dll'), (Join-Path $ort 'runtimes/win-x64/native/onnxruntime.lib'), (Join-Path $torch 'share/cmake/Torch/TorchConfig.cmake'), (Join-Path $torch 'lib/torch_cpu.dll'), (Join-Path $clipper 'CPP/Clipper2Lib/include/clipper2/clipper.h'), (Join-Path $opencv 'LICENSE'))) {
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Verified dependency artifact missing: $path" }
}
$vs = 'C:\Program Files (x86)\Microsoft Visual Studio\18\BuildTools'
Import-Module (Join-Path $vs 'Common7\Tools\Microsoft.VisualStudio.DevShell.dll')
Enter-VsDevShell -VsInstallPath $vs -SkipAutomaticLocation -DevCmdArguments '-arch=x64 -host_arch=x64'
$cmake = Join-Path $vs 'Common7\IDE\CommonExtensions\Microsoft\CMake\CMake\bin\cmake.exe'
$ninja = Join-Path $vs 'Common7\IDE\CommonExtensions\Microsoft\CMake\Ninja\ninja.exe'
$ctest = Join-Path (Split-Path $cmake) 'ctest.exe'
# Static minimal OpenCV: only image primitives and inpainting are linked. Video
# decode/encode runs through the bundled FFmpeg CLI, never OpenCV videoio.
$opencvObj = Join-Path $build 'opencv-obj'
$opencvInstall = Join-Path $build 'opencv-install'
$opencvArgs = @('-S', $opencv, '-B', $opencvObj, '-G', 'Ninja', "-DCMAKE_MAKE_PROGRAM=$ninja", '-DCMAKE_BUILD_TYPE=Release',
    "-DCMAKE_INSTALL_PREFIX=$opencvInstall", '-DBUILD_LIST=core,imgproc,photo', '-DBUILD_SHARED_LIBS=OFF', '-DBUILD_WITH_STATIC_CRT=OFF',
    '-DBUILD_IPPICV=OFF', '-DWITH_IPP=OFF', '-DWITH_OPENCL=OFF', '-DWITH_CUDA=OFF', '-DWITH_FFMPEG=OFF', '-DWITH_MSMF=OFF', '-DWITH_DSHOW=OFF',
    '-DWITH_WIN32UI=OFF', '-DWITH_OPENEXR=OFF', '-DWITH_EIGEN=OFF', '-DWITH_TBB=OFF', '-DWITH_OPENMP=OFF', '-DWITH_PROTOBUF=OFF', '-DWITH_QUIRC=OFF', '-DWITH_ADE=OFF',
    '-DWITH_PNG=OFF', '-DWITH_JPEG=OFF', '-DWITH_TIFF=OFF', '-DWITH_OPENJPEG=OFF', '-DWITH_WEBP=OFF', '-DWITH_JASPER=OFF', '-DWITH_PXM=OFF',
    '-DBUILD_EXAMPLES=OFF', '-DBUILD_TESTS=OFF', '-DBUILD_PERF_TESTS=OFF', '-DBUILD_opencv_apps=OFF', '-DBUILD_DOCS=OFF',
    '-DBUILD_JAVA=OFF', '-DBUILD_opencv_python_bindings_generator=OFF', '-DOPENCV_PYTHON_SKIP_DETECTION=ON')
$null = Native $cmake $opencvArgs (Join-Path $build 'configure-opencv.log')
$null = Native $cmake @('--build', $opencvObj, '--target', 'install', '-j', '4') (Join-Path $build 'compile-opencv.log')
$opencvConfig = Get-Item -LiteralPath (Join-Path $opencvInstall 'staticlib\OpenCVConfig.cmake')
if ($null -eq $opencvConfig) { throw 'OpenCV install CMake config missing' }
$entry = $PSScriptRoot
$obj = Join-Path $build 'obj'
$crtSource = Get-ChildItem -LiteralPath (Join-Path $vs 'VC\Redist\MSVC') -Directory | Where-Object { $_.Name -match '^\d+\.\d+\.\d+$' } | Sort-Object { [version]$_.Name } -Descending | Select-Object -First 1
if ($null -eq $crtSource) { throw 'MSVC redistributable version directory missing' }
$crtDir = Get-ChildItem -LiteralPath (Join-Path $crtSource.FullName 'x64') -Directory -Filter 'Microsoft.VC*.CRT' | Select-Object -First 1
if ($null -eq $crtDir) { throw 'MSVC x64 CRT directory missing' }
$crtFiles = @('msvcp140.dll', 'vcruntime140.dll', 'vcruntime140_1.dll', 'concrt140.dll') | ForEach-Object { Join-Path $crtDir.FullName $_ }
$inputs = @()
$inputList = @($ortArchive, $opencvArchive, $torchArchive, $clipperArchive, $json, $jsonLicense, $ffmpeg, (Join-Path $ort 'LICENSE'), (Join-Path $ort 'ThirdPartyNotices.txt'), (Join-Path $opencv 'LICENSE'))
$inputList += @(Get-ChildItem -LiteralPath $entry -File | ForEach-Object { $_.FullName })
$inputList += @($PSCommandPath, $cmake, $ctest, $ninja, $tar, (Get-Command cl.exe).Source, (Get-Command link.exe).Source, (Get-Command dumpbin.exe).Source)
$inputList += $crtFiles
foreach ($p in $inputList) {
    $inputVersion = $(if ($crtFiles -contains $p) { $crtSource.Name } elseif ($p -eq $ortArchive -or $p.StartsWith($ort, [StringComparison]::OrdinalIgnoreCase)) { 'onnxruntime-directml-' + $ortVersion } elseif ($p -eq $opencvArchive -or $p.StartsWith($opencv, [StringComparison]::OrdinalIgnoreCase)) { 'opencv-' + $opencvVersion } elseif ($p -eq $clipperArchive) { 'clipper2-1.5.4' } elseif ($p -eq $torchArchive -or $p.StartsWith($torch, [StringComparison]::OrdinalIgnoreCase)) { 'libtorch-' + $torchVersion } elseif ($p -eq $ffmpeg) { 'vsr-1.4.0-bundled-ffmpeg' } else { 'vsr-native-v1' })
    $license = $(if ($crtFiles -contains $p) { 'Microsoft-redistributable' } elseif ($p.StartsWith($vs, [StringComparison]::OrdinalIgnoreCase) -or $p -eq $tar) { 'Microsoft-toolchain-build-only' } elseif ($p -eq $ortArchive -or $p.StartsWith($ort, [StringComparison]::OrdinalIgnoreCase)) { 'MIT' } elseif ($p -eq $clipperArchive) { 'BSL-1.0' } elseif ($p -eq $torchArchive -or $p.StartsWith($torch, [StringComparison]::OrdinalIgnoreCase)) { 'BSD-3-Clause-libtorch' } elseif ($p -eq $ffmpeg) { 'GPL/LGPL-upstream-vsr-bundled' } else { 'MIT/Apache-2.0-project-source' })
    $inputs += [ordered]@{name=$p; version=$inputVersion; sha256=(Hash $p); license=$license}
}
$configureArgs = @('-S', $entry, '-B', $obj, '-G', 'Ninja', "-DCMAKE_MAKE_PROGRAM=$ninja", '-DCMAKE_BUILD_TYPE=Release',
    "-DTORCH_ROOT=$torch", "-DONNXRUNTIME_ROOT=$ort", "-DCLIPPER_ROOT=$clipper", "-DOpenCV_DIR=$($opencvConfig.DirectoryName)", "-DJSON_HEADER=$json", "-DFFMPEG_EXE=$ffmpeg", "-DVSR_TEST_OCR_MODEL=$TestOcrModel")
if ($Cuda) { $configureArgs += '-DVSR_NATIVE_CUDA=ON' }
$null = Native $cmake $configureArgs (Join-Path $build 'configure.log')
$null = Native $cmake @('--build', $obj, '--target', 'vsr-runner', 'vsr-runner-test', '-j', '4') (Join-Path $build 'compile.log')
$delivery = Join-Path $build 'components\vsr-runner'
New-Item -ItemType Directory -Path $delivery -Force | Out-Null
Copy-Item -LiteralPath (Join-Path $obj 'vsr-runner.exe') -Destination $delivery
Copy-Item -LiteralPath (Join-Path $ort 'runtimes/win-x64/native/onnxruntime.dll') -Destination $delivery
Copy-Item -LiteralPath (Join-Path $ort 'runtimes/win-x64/native/onnxruntime.pdb') -Destination (Join-Path $build 'onnxruntime.pdb') -ErrorAction SilentlyContinue
Copy-Item -Path (Join-Path $torch 'lib\*.dll') -Destination $delivery
foreach ($crt in $crtFiles) {
    Copy-Item -LiteralPath $crt -Destination $delivery
}
Copy-Item -LiteralPath $ffmpeg -Destination $delivery
Copy-Item -LiteralPath $jsonLicense -Destination $delivery
Copy-Item -LiteralPath (Join-Path $ort 'LICENSE') -Destination (Join-Path $delivery 'onnxruntime-LICENSE')
Copy-Item -LiteralPath (Join-Path $ort 'ThirdPartyNotices.txt') -Destination $delivery
Copy-Item -LiteralPath (Join-Path $opencv 'LICENSE') -Destination (Join-Path $delivery 'opencv-LICENSE')
if (Test-Path -LiteralPath (Join-Path $torch 'LICENSE')) { Copy-Item -LiteralPath (Join-Path $torch 'LICENSE') -Destination (Join-Path $delivery 'libtorch-LICENSE') }
if (Test-Path -LiteralPath (Join-Path $clipper 'LICENSE')) { Copy-Item -LiteralPath (Join-Path $clipper 'LICENSE') -Destination (Join-Path $delivery 'clipper2-LICENSE') }
$null = Native $ctest @('--test-dir', $obj, '--output-on-failure', '-V') (Join-Path $build 'regression.log')
JsonFile @{command=@($ctest, '--test-dir', $obj, '--output-on-failure', '-V'); exit_code=0; model_load=$true; tests=@('vsr-runner-contract','vsr-runner-unicode-argv','vsr-runner-no-subtitle'); unicode_native_argv=$true; no_subtitle_passthrough=$true; test_ocr_model=@{path=$TestOcrModel; sha256=(Hash $TestOcrModel)}} (Join-Path $build 'regression-evidence.json')
foreach ($input in $inputs) { if ((Hash $input.name) -cne $input.sha256) { throw "Build input changed: $($input.name)" } }
$exe = Join-Path $delivery 'vsr-runner.exe'
$imports = Native (Get-Command dumpbin.exe).Source @('/nologo', '/dependents', $exe) (Join-Path $delivery 'pe-dependencies.txt')
$bundled = @{}
Get-ChildItem -LiteralPath $delivery -Filter '*.dll' | ForEach-Object { $bundled[$_.Name.ToLowerInvariant()] = $true }
$dlls = @()
foreach ($line in $imports) {
    if ($line -match '^\s+([A-Za-z0-9_.-]+\.dll)\s*$') {
        $dll = $Matches[1]; $dlls += $dll
        if ($bundled.ContainsKey($dll.ToLowerInvariant())) { continue }
        if ($dll -match '^api-ms-win-crt-[a-z0-9-]+\.dll$') { continue }
        if ($dll -notmatch '^(KERNEL32|ADVAPI32|WS2_32|CRYPT32|BCRYPT|USER32|SHELL32|OLE32|OLEAUT32|SHLWAPI|MSVCRT|NTDLL|IPHLPAPI|CFGMGR32)\.dll$') { throw "Unclosed non-system DLL dependency: $dll" }
    }
}
if ($dlls.Count -eq 0) { throw 'No PE imports parsed; dependency audit inconclusive' }
if ($dlls -notcontains 'onnxruntime.dll') { throw 'Component has no bundled ONNX Runtime dependency' }
$metadata = Native $exe @('--component-info') (Join-Path $delivery 'metadata-smoke.json')
$info = ($metadata -join "`n") | ConvertFrom-Json
$expectedBackend = $(if ($Cuda) { 'cuda' } else { 'none' })
if ($info.schema -ne 1 -or $info.component_id -cne 'vsr-runner' -or $info.version -cne $version -or $info.os -cne 'windows' -or $info.arch -cne 'amd64' -or $info.packaging -cne 'native' -or @($info.protocols).Count -ne 1 -or $info.protocols[0] -cne 'subtitle_remove/v1' -or $info.native -isnot [bool] -or -not $info.native -or $info.gpu_backend -cne $expectedBackend -or $info.inference -cne 'not_tested') { throw 'Native vsr metadata mismatch' }
$evidence = [ordered]@{schema=1; component_id='vsr-runner'; binary_source='source-build'; upstream_binary_reused=$false; platform=$(if ($Cuda) { 'windows-amd64-cuda126' } else { 'windows-amd64-cpu' }); crt='dynamic /MD with bundled VC runtime'; gpu_backend=$expectedBackend; system_dlls=$dlls; build_inputs=$inputs; metadata_arguments=@('--component-info'); startup_test='passed'; clean_environment='not_verified'; inference='not_tested'}
$evidence['bundled_runtime'] = @(
    [ordered]@{path='onnxruntime.dll'; sha256=(Hash (Join-Path $delivery 'onnxruntime.dll')); binary_source='upstream-official-binary'; version=('onnxruntime-directml-' + $ortVersion); license='MIT'; fallback='cpu'},
    [ordered]@{path='ffmpeg.exe'; sha256=(Hash $ffmpeg); binary_source='upstream-vsr-bundled-binary'; version='vsr-1.4.0-bundled-ffmpeg'; license='GPL/LGPL-upstream-vsr-bundled'})
$evidence['bundled_runtime'] += @(Get-ChildItem -LiteralPath $delivery -Filter '*.dll' | Where-Object { $_.Name -ine 'onnxruntime.dll' } | Sort-Object Name | ForEach-Object {
    [ordered]@{path=$_.Name; sha256=(Hash $_.FullName); binary_source=$(if ($_.Name -match '^(msvcp140|vcruntime140|concrt140)') { 'msvc-redist-binary' } else { 'upstream-official-binary' }); version=$(if ($_.Name -match '^(msvcp140|vcruntime140|concrt140)') { $crtSource.Name } else { 'libtorch-' + $torchVersion }); license=$(if ($_.Name -match '^(msvcp140|vcruntime140|concrt140)') { 'Microsoft-redistributable' } else { 'BSD-3-Clause-libtorch-and-vendored' })}
})
JsonFile $evidence (Join-Path $delivery 'build-evidence.json')
$files = @(Get-ChildItem -LiteralPath $delivery -File -Recurse | Sort-Object FullName | ForEach-Object { [ordered]@{path=$_.FullName.Substring($delivery.Length+1).Replace('\','/'); bytes=$_.Length.ToString([Globalization.CultureInfo]::InvariantCulture); sha256=(Hash $_.FullName)} })
JsonFile ([ordered]@{schema=1; component_id='vsr-runner'; version=$version; os='windows'; arch='amd64'; entry_type='executable'; entry='vsr-runner.exe'; packaging='native'; protocols=@('subtitle_remove/v1'); files=$files; runtime_dependencies=@(); model_refs=@('vsr-sttn-auto','vsr-sttn-det','vsr-lama','vsr-propainter','pp-ocrv5-mobile','pp-ocrv5-server'); driver_requirements=$driverRequirements; build_inputs=$inputs; startup_report_ref='startup-report.json'}) (Join-Path $delivery 'manifest.json')
JsonFile ([ordered]@{schema=1; component_id='vsr-runner'; version=$version; manifest_sha256=(Hash (Join-Path $delivery 'manifest.json')); startup_test='passed'; metadata_only=@{arguments=@('--component-info'); exit_code=0; checked_at=[DateTime]::UtcNow.ToString('o'); no_model_load=$true; no_network=$true; no_compilation=$true}; clean_environment='not_verified'; protocol_evidence='declared_not_tested'; inference='not_tested'}) (Join-Path $delivery 'startup-report.json')
JsonFile @{schema=1; files=@(@{path='manifest.json'; sha256=(Hash (Join-Path $delivery 'manifest.json'))}, @{path='startup-report.json'; sha256=(Hash (Join-Path $delivery 'startup-report.json'))})} (Join-Path $build 'delivery-index.json')
Write-Output "Native source delivery: $delivery"
