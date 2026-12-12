[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$script:RepoRoot = Split-Path -Parent $PSScriptRoot
$script:ComponentsRoot = Join-Path $PSScriptRoot 'components'
$script:Passed = 0
$script:Failed = 0
$script:FixtureRoots = @()

# Dot-sourcing these files defines helpers only. It does not invoke git, compile
# binaries, run Inno Setup, install software, or touch an installed asset tree.
. (Join-Path $script:ComponentsRoot 'component_manifest.ps1')
. (Join-Path $script:ComponentsRoot 'installer_packaging.ps1')

function Invoke-Test {
  param([string]$Name, [scriptblock]$Body)
  try {
    & $Body
    $script:Passed++
    Write-Host "PASS $Name"
  } catch {
    $script:Failed++
    Write-Host "FAIL $Name" -ForegroundColor Red
    Write-Host $_.Exception.Message -ForegroundColor Red
    Write-Host $_.ScriptStackTrace -ForegroundColor DarkGray
  }
}

function Assert-True {
  param([bool]$Condition, [string]$Message)
  if (-not $Condition) { throw $Message }
}

function Assert-Equal {
  param($Expected, $Actual, [string]$Message)
  if ([string]$Expected -cne [string]$Actual) {
    throw "$Message Expected '$Expected', found '$Actual'."
  }
}

function Assert-Throws {
  param([scriptblock]$Body, [string]$MessagePart = '')
  $threw = $false
  try {
    & $Body
  } catch {
    $threw = $true
    if ($MessagePart -and $_.Exception.Message -notlike "*$MessagePart*") {
      throw "Expected error containing '$MessagePart', found '$($_.Exception.Message)'."
    }
  }
  if (-not $threw) { throw 'Expected failure: no error was raised.' }
}

function New-FixtureRoot {
  $path = Join-Path ([IO.Path]::GetTempPath()) ('fengshen-subtitle-delivery-tests/' + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $path -Force | Out-Null
  $script:FixtureRoots += $path
  return $path
}

function Write-TestFile {
  param([string]$Path, [string]$Text)
  New-Item -ItemType Directory -Path (Split-Path -Parent $Path) -Force | Out-Null
  [IO.File]::WriteAllText($Path, $Text, (New-Object System.Text.UTF8Encoding($false)))
}

function Get-TestTextSha256 {
  param([string]$Text)
  $algorithm = [Security.Cryptography.SHA256]::Create()
  try {
    return ([BitConverter]::ToString($algorithm.ComputeHash([Text.Encoding]::UTF8.GetBytes($Text)))).Replace('-', '').ToLowerInvariant()
  } finally {
    $algorithm.Dispose()
  }
}

function New-FontFixture {
  param([switch]$OmitSecond, [switch]$ExtraSource)
  $root = New-FixtureRoot
  $fonts = Join-Path $root 'source-fonts'
  New-Item -ItemType Directory -Path $fonts -Force | Out-Null
  $entries = @()
  $index = 0
  foreach ($item in @(@{ file = 'Alpha.otf'; text = 'alpha-font-fixture' }, @{ file = 'Beta.ttf'; text = 'beta-font-fixture' })) {
    $index++
    if ($OmitSecond -and $index -eq 2) { continue }
    Write-TestFile -Path (Join-Path $fonts $item.file) -Text $item.text
  }
  foreach ($item in @(@{ file = 'Alpha.otf'; text = 'alpha-font-fixture' }, @{ file = 'Beta.ttf'; text = 'beta-font-fixture' })) {
    $entries += [pscustomobject]@{
      file = $item.file
      size = [Text.Encoding]::UTF8.GetByteCount($item.text)
      sha256 = Get-TestTextSha256 -Text $item.text
    }
  }
  $document = [pscustomobject]@{ fonts = @($entries) }
  Write-TestFile -Path (Join-Path $fonts 'manifest.json') -Text (ConvertTo-Json -InputObject $document -Depth 8)
  if ($ExtraSource) { Write-TestFile -Path (Join-Path $fonts 'Unexpected.otf') -Text 'unexpected' }
  return [pscustomobject]@{ Root = $root; Fonts = $fonts }
}

function Get-DartBundledFonts {
  param([string]$Path)
  $text = [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8)
  $match = [regex]::Match($text, '(?s)const\s+bundledFontFiles\s*=\s*\[(?<body>.*?)\];')
  if (-not $match.Success) { throw "bundledFontFiles not found in $Path" }
  return @([regex]::Matches($match.Groups['body'].Value, "'(?<file>[^']+)'") | ForEach-Object { $_.Groups['file'].Value })
}

function Get-InstallDeleteNames {
  param([string]$Path)
  $text = [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8)
  $section = [regex]::Match($text, '(?ms)^\[InstallDelete\]\r?\n(?<body>.*?)(?=^\[|\z)')
  if (-not $section.Success) { throw "InstallDelete section missing in $Path" }
  return @([regex]::Matches($section.Groups['body'].Value, '(?m)^Type:\s*(?:files|filesandordirs);\s*Name:\s*"(?<name>[^"]+)"') | ForEach-Object { $_.Groups['name'].Value })
}

try {

Invoke-Test 'PowerShell subtitle delivery scripts parse without side effects' {
  foreach ($relative in @(
    'installer/fetch_fonts.ps1',
    'installer/components/component_manifest.ps1',
    'installer/components/installer_packaging.ps1',
    'installer/components/build_resource_center.ps1',
    'installer/components/build_engine.ps1',
    'installer/components/assemble_channel.ps1',
    'installer/test.ps1',
    'installer/test_subtitle_delivery.ps1'
  )) {
    $tokens = $null
    $errors = $null
    [void][Management.Automation.Language.Parser]::ParseFile((Join-Path $script:RepoRoot $relative), [ref]$tokens, [ref]$errors)
    Assert-Equal 0 @($errors).Count "Parse errors in $relative."
  }
}

Invoke-Test 'canonical font manifest and three Flutter declarations are identical' {
  $path = Join-Path $script:RepoRoot 'assets/fonts/manifest.json'
  $manifest = Read-InstallerFontManifest -Path $path
  Assert-InstallerFontSet -Directory (Split-Path -Parent $path) -FontManifest $manifest
  Assert-Equal 12 @($manifest.Document.fonts).Count 'Bundled font count drifted.'
  $expected = @($manifest.Document.fonts | ForEach-Object { [string]$_.file })
  foreach ($relative in @(
    'src/admin_client/lib/config_def.dart',
    'src/user_client/lib/modes/traditional/models.dart',
    'src/dev_client/lib/modes/traditional/models.dart'
  )) {
    $actual = @(Get-DartBundledFonts -Path (Join-Path $script:RepoRoot $relative))
    Assert-Equal ($expected -join "`n") ($actual -join "`n") "Font IDs drifted in $relative."
  }
}

Invoke-Test 'download and resource-center staging use manifest files and SHA256' {
  $fetch = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'installer/fetch_fonts.ps1'))
  Assert-True ($fetch.Contains('foreach ($f in $m.fonts)')) 'Font download no longer consumes manifest fonts.'
  Assert-True ($fetch.Contains('Get-FontFile $f.path $dest $f.size $f.sha256')) 'Font download dropped SHA256 validation.'
  Assert-True ($fetch.Contains('$dest.download')) 'Font download no longer stages into a temporary file.'
  $build = [IO.File]::ReadAllText((Join-Path $script:ComponentsRoot 'build_resource_center.ps1'))
  Assert-True ($build.Contains('files = @($fontManifest.Files)')) 'Resource-center fonts are not manifest-driven.'
  Assert-True ($build.Contains('Assert-InstallerFontSet -Directory $fontSource')) 'Resource-center source font set is not verified.'
  Assert-True (-not $build.Contains("include = @('manifest.json', '*.ttf', '*.otf', '*.ttc')")) 'Broad font extension staging remains.'
}

Invoke-Test 'clean and upgrade font layouts are complete and preserve unrelated files' {
  $fixture = New-FontFixture
  $release = Join-Path $fixture.Root 'release'
  $null = Sync-InstallerFonts -ReleaseDir $release -FallbackSourceDir $fixture.Fonts
  $target = Join-Path $release 'assets/fonts'
  Assert-InstallerFontSet -Directory $target -FontManifest (Read-InstallerFontManifest -Path (Join-Path $target 'manifest.json'))

  $marker = Join-Path $release 'assets/custom/legacy-user-resource.bin'
  $note = Join-Path $target 'README.user.txt'
  Write-TestFile -Path $marker -Text 'preserve-me'
  Write-TestFile -Path $note -Text 'user-note'
  $null = Sync-InstallerFonts -ReleaseDir $release -FallbackSourceDir $fixture.Fonts
  Assert-Equal 'preserve-me' ([IO.File]::ReadAllText($marker)) 'Upgrade sync changed an unrelated old resource.'
  Assert-Equal 'user-note' ([IO.File]::ReadAllText($note)) 'Upgrade sync removed a non-payload user file.'

  $extra = Join-Path $target 'Unexpected.otf'
  Write-TestFile -Path $extra -Text 'must-not-ship'
  Assert-Throws { Sync-InstallerFonts -ReleaseDir $release -FallbackSourceDir $fixture.Fonts } 'undeclared'
  Assert-True (Test-Path -LiteralPath $extra -PathType Leaf) 'Rejected extra font was deleted instead of preserved.'
  Assert-True (Test-Path -LiteralPath $marker -PathType Leaf) 'Rejected upgrade deleted an unrelated resource.'
}

Invoke-Test 'incomplete or extra font sources fail closed without deletion' {
  $missing = New-FontFixture -OmitSecond
  Assert-Throws { Sync-InstallerFonts -ReleaseDir (Join-Path $missing.Root 'release') -FallbackSourceDir $missing.Fonts } 'differs'
  $extra = New-FontFixture -ExtraSource
  $unexpected = Join-Path $extra.Fonts 'Unexpected.otf'
  Assert-Throws { Sync-InstallerFonts -ReleaseDir (Join-Path $extra.Root 'release') -FallbackSourceDir $extra.Fonts } 'differs'
  Assert-True (Test-Path -LiteralPath $unexpected -PathType Leaf) 'Source extra font was deleted.'
  Assert-Throws { Sync-InstallerFonts -ReleaseDir (Join-Path $extra.Root 'other-release') } 'incomplete fonts'
}

Invoke-Test 'resource-center font records and payload are verified before reuse' {
  $fixture = New-FontFixture
  $part = Join-Path $fixture.Root 'part'
  $source = Join-Path $part 'resource-center/assets/fonts'
  New-Item -ItemType Directory -Path $source -Force | Out-Null
  $fontManifest = Read-InstallerFontManifest -Path (Join-Path $fixture.Fonts 'manifest.json')
  $records = @()
  foreach ($name in @($fontManifest.Files)) {
    Copy-Item -LiteralPath (Join-Path $fixture.Fonts $name) -Destination (Join-Path $source $name)
    $records += [pscustomobject]@{ path = $name; sha256 = Get-ComponentSha256 -Path (Join-Path $source $name); bytes = (Get-Item -LiteralPath (Join-Path $source $name)).Length }
  }
  $extra = [pscustomobject]@{ groups = @([pscustomobject]@{ id = 'fonts'; status = 'staged'; dest = 'assets/fonts'; files = @($records) }) }
  $component = New-ComponentManifest -Component 'resource_center' -Channel 'user' -PartRoot $part -PartDir 'resource-center' -Extra $extra
  Write-ComponentManifest -Output $part -Manifest $component | Out-Null
  $release = Join-Path $fixture.Root 'release'
  $null = Sync-InstallerFonts -ReleaseDir $release -ResourceCenterPart $part
  Assert-InstallerFontSet -Directory (Join-Path $release 'assets/fonts') -FontManifest $fontManifest
}

Invoke-Test 'engine component declares subtitle report and rejects packaged task outputs' {
  $contract = Get-SubtitleDeliveryContract
  Assert-SubtitleDeliveryContract -Contract $contract
  Assert-Equal '.subtitle-report.json' $contract.report_suffix 'Subtitle report definition drifted.'
  $invalid = ConvertTo-Json -InputObject $contract -Depth 5 | ConvertFrom-Json
  $invalid.task_outputs_packaged = $true
  Assert-Throws { Assert-SubtitleDeliveryContract -Contract $invalid } 'never be packaged'
  $invalid.report_suffix = '.missing.json'
  Assert-Throws { Assert-SubtitleDeliveryContract -Contract $invalid } 'report suffix'
  $build = [IO.File]::ReadAllText((Join-Path $script:ComponentsRoot 'build_engine.ps1'))
  $assemble = [IO.File]::ReadAllText((Join-Path $script:ComponentsRoot 'assemble_channel.ps1'))
  Assert-True ($build.Contains('subtitle_delivery = Get-SubtitleDeliveryContract')) 'Engine part does not declare subtitle delivery.'
  Assert-True ($assemble.Contains("Name 'subtitle_delivery'")) 'Assembly does not require subtitle delivery metadata.'
  Assert-True ($assemble.Contains('Assert-SubtitleDeliveryContract')) 'Assembly does not validate subtitle delivery metadata.'
}

Invoke-Test 'installer payload excludes subtitle caches reports and task videos' {
  foreach ($channel in @('user_client', 'dev_client')) {
    $setup = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "installer/$channel/setup.iss"))
    foreach ($exclusion in @('workspace\*', 'output\*', 'work\*', 'cache\*', '.cache\*', '*.subtitle-report.json', '*.subtitle-tmp.mp4', '.subtitle-input.ass', 'sidecar\*', 'assets\*')) {
      Assert-True ($setup.Contains($exclusion)) "$channel no longer excludes $exclusion."
    }
  }
  $release = Join-Path (New-FixtureRoot) 'release'
  Write-TestFile -Path (Join-Path $release 'work/subtitle/key/cache.bin') -Text 'cache'
  Write-TestFile -Path (Join-Path $release 'output/task-video.mp4') -Text 'video'
  Write-TestFile -Path (Join-Path $release 'cache/task.bin') -Text 'cache'
  $asset = Join-Path $release 'assets/custom/old-resource.bin'
  Write-TestFile -Path $asset -Text 'keep'
  Clear-InstallerReleaseResidue -ReleaseDir $release | Out-Null
  Assert-True (-not (Test-Path -LiteralPath (Join-Path $release 'work'))) 'Subtitle work cache remained in staging.'
  Assert-True (-not (Test-Path -LiteralPath (Join-Path $release 'output'))) 'Task videos remained in staging.'
  Assert-True (-not (Test-Path -LiteralPath (Join-Path $release 'cache'))) 'Runtime cache remained in staging.'
  Assert-Equal 'keep' ([IO.File]::ReadAllText($asset)) 'Residue cleanup deleted an unrelated asset.'
}

Invoke-Test 'upgrade deletion stays narrow and preserves current subtitle resources' {
  $allowed = @(
    '{app}\fengshen-engine.exe', '{app}\model-center',
    '{app}\assets\runtime_bins\model-center\components\model-center',
    '{app}\assets\runtime_bins\model-center\components\haar-consumer',
    '{app}\assets\runtime_bins\model-center\components\whisper-batch',
    '{app}\assets\runtime_bins\model-center\components\whisper-stream',
    '{app}\assets\runtime_bins\model-center\components\llama-runtime',
    '{app}\assets\runtime_bins\model-center\components\vsr-runner',
    '{app}\delivery.json', '{app}\resource-layout.json', '{app}\toolchain.json',
    '{app}\build-results.json', '{app}\source-inputs.lock.json', '{app}\compiler-inputs.lock.json',
    '{app}\sidecar', '{app}\voices', '{app}\fonts', '{app}\data\template_fusion', '{app}\bin'
  )
  $channelSets = @()
  foreach ($channel in @('user_client', 'dev_client')) {
    $names = @(Get-InstallDeleteNames -Path (Join-Path $script:RepoRoot "installer/$channel/setup.iss"))
    Assert-Equal (($allowed | Sort-Object -CaseSensitive) -join "`n") (($names | Sort-Object -CaseSensitive) -join "`n") "$channel InstallDelete scope drifted."
    foreach ($name in $names) {
      Assert-True (-not ($name.Contains('*') -or $name.Contains('?'))) "Wildcard upgrade deletion is forbidden: $name"
      Assert-True ($name.StartsWith('{app}\', [StringComparison]::Ordinal)) "Upgrade deletion escapes app root: $name"
    }
    foreach ($preserved in @('{app}\assets', '{app}\assets\fonts', '{app}\assets\voices', '{app}\work', '{app}\workspace', '{app}\output')) {
      Assert-True ($names -cnotcontains $preserved) "$channel upgrade deletes current resource $preserved."
    }
    $channelSets += ,@($names)
  }
  Assert-Equal (($channelSets[0] | Sort-Object) -join "`n") (($channelSets[1] | Sort-Object) -join "`n") 'User/dev upgrade scopes differ.'
}

Invoke-Test 'real-window acceptance captures WGC evidence without GDI' {
  $capturePath = Join-Path $script:RepoRoot 'installer/subtitle_window_capture.mjs'
  $capture = [IO.File]::ReadAllText($capturePath)
  Assert-True ($capture.Contains('computer.get_window_state')) 'Acceptance capture does not use Computer Use WGC.'
  Assert-True ($capture.Contains('CAPTURED_MANUAL_REVIEW_REQUIRED')) 'Acceptance capture must not assert visual PASS automatically.'
  Assert-True ($capture.Contains("createHash('sha256')")) 'Acceptance evidence has no screenshot digest.'
  Assert-True ($capture.Contains('_flutter.screenshot?isolateId=')) 'Blank WGC frames have no real Flutter VM capture fallback.'
  Assert-True ($capture.Contains('windowSha256')) 'WGC window identity evidence is not preserved during VM capture.'
  Assert-True (-not $capture.Contains('CopyFromScreen')) 'GDI screen capture is not reliable Flutter evidence.'
  Assert-True (-not $capture.Contains('PrintWindow')) 'PrintWindow is not reliable Flutter evidence.'
  foreach ($channel in @('user_client', 'dev_client', 'admin_client')) {
    $scriptPath = Join-Path $script:RepoRoot "src/$channel/tool/subtitle_window_acceptance.mjs"
    $text = [IO.File]::ReadAllText($scriptPath)
    Assert-True ($text.Contains('captureSubtitleWindowScene')) "$channel has no WGC capture entrypoint."
    Assert-True (-not $text.Contains('CopyFromScreen')) "$channel still uses GDI capture."
    $expectedScenes = 11
    $actualScenes = [regex]::Matches($text, "(?m)^\s*\{ id: '").Count
    Assert-Equal $expectedScenes $actualScenes "$channel acceptance scene coverage drifted."
  }
}

Invoke-Test 'no Python model sidecar or experimental model becomes a default dependency' {
  foreach ($channel in @('user_client', 'dev_client', 'admin_client')) {
    $setup = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "installer/$channel/setup.iss"))
    Assert-True (-not $setup.Contains('DestDir: "{app}\sidecar"')) "$channel installs a sidecar tree."
    Assert-True (-not $setup.Contains('{#MyReleaseDir}\sidecar')) "$channel sources a sidecar payload."
  }
  $lockPath = Join-Path $script:ComponentsRoot 'model_center_native_lock.json'
  $lockText = [IO.File]::ReadAllText($lockPath)
  Assert-True ($lockText -notmatch '(?i)diffueraser|wan-vace|sidecar') 'Native lock contains a Python sidecar or experimental model.'
  $lock = $lockText | ConvertFrom-Json
  $pythonFiles = @($lock.components | ForEach-Object {
    $componentId = [string]$_.id
    @($_.files) | ForEach-Object {
      $relative = ([string]$_.path).Replace('\', '/')
      if ($relative -match '(?i)\.py[c]?$') { "$componentId`:$relative" }
    }
  })
  $allowedPythonFiles = @(
    'vsr-runner:_internal/cv2/__init__.py',
    'vsr-runner:_internal/cv2/config-3.py',
    'vsr-runner:_internal/cv2/config.py',
    'vsr-runner:_internal/cv2/load_config_py3.py',
    'vsr-runner:_internal/cv2/version.py'
  )
  Assert-Equal (($allowedPythonFiles | Sort-Object -CaseSensitive) -join "`n") (($pythonFiles | Sort-Object -CaseSensitive) -join "`n") 'Native lock Python files must be limited to the OpenCV bootstrap.'
  $weights = [IO.File]::ReadAllText((Join-Path $script:ComponentsRoot 'build_model_weights.ps1'))
  $match = [regex]::Match($weights, "(?m)^\`$expectedModels\s*=\s*@\((?<body>[^\r\n]+)\)")
  Assert-True $match.Success 'Fixed model weight list not found.'
  $models = @([regex]::Matches($match.Groups['body'].Value, "'(?<id>[^']+)'") | ForEach-Object { $_.Groups['id'].Value })
  Assert-Equal 17 $models.Count 'Default model set drifted.'
  foreach ($experimental in @('diffueraser', 'wan-vace')) {
    Assert-True ($models -cnotcontains $experimental) "Experimental model $experimental is a default dependency."
  }
  Assert-True ($weights.Contains('Weights root has unexpected directory')) 'Unexpected model directories are not rejected.'
}

} finally {
  # Only freshly created temporary fixtures are removed. No installed or legacy
  # resource is touched by this suite.
  foreach ($fixture in $script:FixtureRoots) {
    if (Test-Path -LiteralPath $fixture) {
      Remove-Item -LiteralPath $fixture -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
}

Write-Host "SUBTITLE_DELIVERY_TESTS passed=$script:Passed failed=$script:Failed"
if ($script:Failed -ne 0) { exit 1 }
