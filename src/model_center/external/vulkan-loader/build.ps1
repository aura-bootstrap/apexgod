param(
    [Parameter(Mandatory=$true)][string]$DependencyRoot,
    [Parameter(Mandatory=$true)][string]$BuildDirectory
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..')).TrimEnd('\','/')
$build = [IO.Path]::GetFullPath($BuildDirectory).TrimEnd('\','/')
$buildRoot = [IO.Path]::GetFullPath((Join-Path $repo 'build'))
$insideBuild = $build.StartsWith($buildRoot + '\', [StringComparison]::OrdinalIgnoreCase)
$external = $build.StartsWith('W:\QoderCN\', [StringComparison]::OrdinalIgnoreCase)
if (-not [IO.Path]::IsPathRooted($BuildDirectory) -or (-not $insideBuild -and -not $external)) { throw 'Use a new absolute build directory under W:/QoderCN or <repo>/build' }
if (Test-Path -LiteralPath $build) { throw 'Build directory must not exist; no overwrite or source reuse' }
if ($DependencyRoot -notmatch '^[A-Za-z]:[\\/]') { throw 'DependencyRoot must be absolute' }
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
$loaderCommit = 'fa218055ff4948b159f31d43f800c808a13d51df'
$headersCommit = '6802bb4733b63ed5efd3adb308a6c885ef180ea1'
$sdkVersion = 'vulkan-sdk-1.4.363.0'
$loaderArchive = Join-Path $DependencyRoot 'vulkan-loader.tar.gz'
$headersArchive = Join-Path $DependencyRoot 'vulkan-headers.tar.gz'
if ((Hash $loaderArchive) -cne 'ae107edcf183b6fc9d6dbd4f8b78bd3e1c08dbc6168b86e55244e614acdfeb27') { throw 'Vulkan Loader archive SHA mismatch' }
if ((Hash $headersArchive) -cne '9044fbb356160e43201dc2094acb44c8a906722a63a35f48fc0f051579db9bb6') { throw 'Vulkan Headers archive SHA mismatch' }
New-Item -ItemType Directory -Path $build | Out-Null
trap {
    if (Test-Path -LiteralPath $build) { JsonFile @{schema=1; build='failed'; reason=$_.Exception.Message; inference='not_tested'} (Join-Path $build 'build-failure.json') }
    throw $_
}
$sourceRoot = Join-Path $build 'verified-source'
New-Item -ItemType Directory -Path $sourceRoot | Out-Null
$tar = "$env:SystemRoot\System32\tar.exe"
$null = Native $tar @('-xzf', $loaderArchive, '-C', $sourceRoot) (Join-Path $build 'extract-loader.log')
$null = Native $tar @('-xzf', $headersArchive, '-C', $sourceRoot) (Join-Path $build 'extract-headers.log')
$loaderSource = Join-Path $sourceRoot ('Vulkan-Loader-' + $loaderCommit)
$headersSource = Join-Path $sourceRoot ('Vulkan-Headers-' + $headersCommit)
$vs = 'C:\Program Files (x86)\Microsoft Visual Studio\18\BuildTools'
Import-Module (Join-Path $vs 'Common7\Tools\Microsoft.VisualStudio.DevShell.dll')
Enter-VsDevShell -VsInstallPath $vs -SkipAutomaticLocation -DevCmdArguments '-arch=x64 -host_arch=x64'
$cmake = Join-Path $vs 'Common7\IDE\CommonExtensions\Microsoft\CMake\CMake\bin\cmake.exe'
$ninja = Join-Path $vs 'Common7\IDE\CommonExtensions\Microsoft\CMake\Ninja\ninja.exe'
$headersObj = Join-Path $build 'headers-obj'
$headersInstall = Join-Path $build 'headers-install'
$commonArgs = @('-G', 'Ninja', "-DCMAKE_MAKE_PROGRAM=$ninja", '-DCMAKE_BUILD_TYPE=Release')
$null = Native $cmake (@('-S', $headersSource, '-B', $headersObj) + $commonArgs + @("-DCMAKE_INSTALL_PREFIX=$headersInstall")) (Join-Path $build 'configure-headers.log')
$null = Native $cmake @('--build', $headersObj, '--target', 'install', '-j', '4') (Join-Path $build 'install-headers.log')
$loaderObj = Join-Path $build 'loader-obj'
$loaderInstall = Join-Path $build 'loader-install'
$configureArgs = @('-S', $loaderSource, '-B', $loaderObj) + $commonArgs + @("-DCMAKE_INSTALL_PREFIX=$loaderInstall", "-DVULKAN_HEADERS_INSTALL_DIR=$headersInstall", '-DBUILD_TESTS=OFF', '-DBUILD_WERROR=ON', '-DUSE_MASM=ON', '-DBUILD_DLL_VERSIONINFO=1.4.363.0')
$null = Native $cmake $configureArgs (Join-Path $build 'configure-loader.log')
$null = Native $cmake @('--build', $loaderObj, '--target', 'install', '-j', '4') (Join-Path $build 'compile-loader.log')
$runtime = Join-Path $build 'runtime'
New-Item -ItemType Directory -Path $runtime | Out-Null
$installedDll = Join-Path $loaderInstall 'bin\vulkan-1.dll'
$installedLib = Join-Path $loaderInstall 'lib\vulkan-1.lib'
$license = Join-Path $loaderSource 'LICENSE.txt'
foreach ($path in @($installedDll, $installedLib, $license)) {
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Vulkan Loader build output missing: $path" }
}
Copy-Item -LiteralPath $installedDll -Destination (Join-Path $runtime 'vulkan-1.dll')
Copy-Item -LiteralPath $installedLib -Destination (Join-Path $runtime 'vulkan-1.lib')
Copy-Item -LiteralPath $license -Destination (Join-Path $runtime 'Vulkan-Loader-LICENSE.txt')
$inputList = @($loaderArchive, $headersArchive, $license, (Join-Path $headersSource 'LICENSE.md'), $PSCommandPath, $cmake, $ninja, $tar, (Get-Command cl.exe).Source, (Get-Command link.exe).Source, (Get-Command dumpbin.exe).Source)
$inputs = @()
foreach ($path in $inputList) {
    $version = if ($path -eq $headersArchive -or $path.StartsWith($headersSource, [StringComparison]::OrdinalIgnoreCase)) { $headersCommit } else { $loaderCommit }
    $licenseName = if ($path.StartsWith($vs, [StringComparison]::OrdinalIgnoreCase) -or $path -eq $tar) { 'Microsoft-toolchain-build-only' } else { 'Apache-2.0/MIT' }
    $inputs += [ordered]@{name=$path; version=$version; sha256=(Hash $path); license=$licenseName}
}
foreach ($input in $inputs) { if ((Hash $input.name) -cne $input.sha256) { throw "Build input changed: $($input.name)" } }
$imports = Native (Get-Command dumpbin.exe).Source @('/nologo', '/dependents', (Join-Path $runtime 'vulkan-1.dll')) (Join-Path $build 'pe-dependencies.txt')
$dlls = @()
foreach ($line in $imports) {
    if ($line -match '^\s+([A-Za-z0-9_.-]+\.dll)\s*$') {
        $dll = $Matches[1]
        $dlls += $dll
        if ($dll -notmatch '^(KERNEL32|ADVAPI32|USER32|GDI32|SHELL32|OLE32|SHLWAPI|MSVCRT|NTDLL|CFGMGR32|CRYPT32|BCRYPT)\.dll$' -and $dll -notmatch '^api-ms-win-') { throw "Unclosed non-system DLL dependency: $dll" }
    }
}
if ($dlls.Count -eq 0) { throw 'No PE imports parsed; dependency audit inconclusive' }
$files = @()
foreach ($name in @('vulkan-1.dll', 'vulkan-1.lib', 'Vulkan-Loader-LICENSE.txt')) {
    $path = Join-Path $runtime $name
    $files += [ordered]@{path=$name; bytes=(Get-Item -LiteralPath $path).Length.ToString([Globalization.CultureInfo]::InvariantCulture); sha256=(Hash $path)}
}
$evidence = [ordered]@{schema=1; binary_source='source-build'; upstream_binary_reused=$false; source_commit=$loaderCommit; headers_commit=$headersCommit; sdk_version=$sdkVersion; platform='windows-amd64'; crt='static /MT'; build_inputs=$inputs; system_dlls=$dlls; files=$files; build_test='passed'; upstream_tests='not_run'; runtime_smoke='deferred_to_native_consumers'; clean_environment='not_verified'; inference='not_tested'}
JsonFile $evidence (Join-Path $runtime 'build-evidence.json')
Write-Output "Vulkan Loader source runtime: $runtime"
