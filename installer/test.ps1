[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$script:RepoRoot = Split-Path -Parent $PSScriptRoot
$script:VersionScript = Join-Path $PSScriptRoot 'version.ps1'
$script:MakeAllScript = Join-Path $PSScriptRoot 'make_all.ps1'
$script:Passed = 0
$script:Failed = 0
$script:FixtureRoots = @()
$script:TestCommit = 'a'.PadLeft(40, 'a')

. $script:MakeAllScript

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
  if (-not $Condition) {
    throw $Message
  }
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
  if (-not $threw) {
    throw "Expected failure${MessagePart}: no error was raised."
  }
}

function New-FixtureRoot {
  $path = Join-Path ([IO.Path]::GetTempPath()) ('fengshen-v3-tests/' + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $path -Force | Out-Null
  $script:FixtureRoots += $path
  return $path
}

function Write-TestFile {
  param([string]$Path, [string]$Text)
  $parent = Split-Path -Parent $Path
  New-Item -ItemType Directory -Path $parent -Force | Out-Null
  $encoding = New-Object System.Text.UTF8Encoding($false)
  [IO.File]::WriteAllText($Path, $Text, $encoding)
}

function Replace-TestText {
  param([string]$Path, [string]$Old, [string]$New)
  $text = [IO.File]::ReadAllText($Path)
  if (-not $text.Contains($Old)) {
    throw "Fixture text not found in ${Path}: $Old"
  }
  Write-TestFile -Path $Path -Text $text.Replace($Old, $New)
}

function Get-VersionFixturePaths {
  return @(
    'src/user_client/frontend/pubspec.yaml',
    'src/user_client/frontend/lib/modes/ai/app_shell.dart',
    'src/user_client/frontend/lib/modes/traditional/app_shell.dart',
    'installer/user_client/setup.iss',
    'src/dev_client/frontend/pubspec.yaml',
    'src/dev_client/frontend/lib/modes/ai/app_shell.dart',
    'src/dev_client/frontend/lib/modes/traditional/app_shell.dart',
    'installer/dev_client/setup.iss',
    'src/admin_client/pubspec.yaml',
    'src/admin_client/lib/main.dart',
    'installer/admin_client/setup.iss'
  )
}

function New-VersionFixture {
  param([string]$Truth = '{"version":"3.0.0","build":1}')
  $root = New-FixtureRoot
  $current = Get-Content -LiteralPath (Join-Path $script:RepoRoot 'version.json') -Raw | ConvertFrom-Json
  $curVersion = [string]$current.version
  $curBuild = [string]$current.build
  foreach ($relative in (Get-VersionFixturePaths)) {
    $destination = Join-Path $root $relative
    New-Item -ItemType Directory -Path (Split-Path -Parent $destination) -Force | Out-Null
    Copy-Item -LiteralPath (Join-Path $script:RepoRoot $relative) -Destination $destination
    if ($relative -like '*pubspec.yaml') {
      Replace-TestText -Path $destination -Old "$curVersion+$curBuild" -New '3.0.0+1'
    } elseif ($relative -like '*.dart') {
      Replace-TestText -Path $destination -Old "const kAppVersion = '$curVersion';" -New "const kAppVersion = '3.0.0';"
    } else {
      Replace-TestText -Path $destination -Old "#define MyAppVersion `"$curVersion`"" -New '#define MyAppVersion "3.0.0"'
      Replace-TestText -Path $destination -Old "#define MyAppBuild `"$curBuild`"" -New '#define MyAppBuild "1"'
    }
  }
  Write-TestFile -Path (Join-Path $root 'version.json') -Text $Truth
  return $root
}

function Restore-VersionFixtureFile {
  param([string]$Fixture, [string]$Relative)
  Copy-Item -LiteralPath (Join-Path $script:RepoRoot $relative) -Destination (Join-Path $Fixture $relative) -Force
}

function New-TestDefinition {
  param([string]$Root, [string]$Channel)
  $requiresVolumes = $Channel -ne 'admin'
  return [pscustomobject]@{
    Channel = $Channel
    ReleaseDir = Join-Path $Root "release/$Channel"
    OutputDir = Join-Path $Root "output/$Channel"
    DeployedUiName = "$Channel-ui.exe"
    IncludeEngine = $true
    IncludeRuntimeAssets = $Channel -ne 'admin'
    RequiresVolumes = $requiresVolumes
    ExtraArtifacts = @()
    InstallerBaseName = "$Channel-v3.0.0-installer"
  }
}

function New-GroupFixture {
  $root = New-FixtureRoot
  $receipts = @()
  $sourceAppPaths = @{}
  foreach ($channel in @('user', 'dev', 'admin')) {
    $definition = New-TestDefinition -Root $root -Channel $channel
    New-Item -ItemType Directory -Path (Join-Path $definition.ReleaseDir 'data') -Force | Out-Null
    New-Item -ItemType Directory -Path $definition.OutputDir -Force | Out-Null
    Write-TestFile -Path (Join-Path $definition.ReleaseDir $definition.DeployedUiName) -Text "fresh-ui-$channel"
    if ($definition.IncludeEngine) {
      Write-TestFile -Path (Join-Path $definition.ReleaseDir 'fengshen-engine.exe') -Text "fresh-engine-$channel"
    }
    $sourceApp = Join-Path $root "built/$channel/data/app.so"
    Write-TestFile -Path $sourceApp -Text "fresh-app-so-$channel"
    $sourceAppPaths[$channel] = $sourceApp
    Write-TestFile -Path (Join-Path $definition.ReleaseDir 'data/app.so') -Text "fresh-app-so-$channel"
    Write-TestFile -Path (Join-Path $definition.OutputDir ($definition.InstallerBaseName + '.exe')) -Text "fresh-installer-$channel"
    if ($definition.RequiresVolumes) {
      Write-TestFile -Path (Join-Path $definition.OutputDir ($definition.InstallerBaseName + '-1.bin')) -Text "volume-1-$channel"
      Write-TestFile -Path (Join-Path $definition.OutputDir ($definition.InstallerBaseName + '-2.bin')) -Text "volume-2-$channel"
    }
    $evidence = [pscustomobject]@{
      StartedUtc = [DateTime]::UtcNow.AddSeconds(-2)
      AppSoSha256 = Get-Sha256 -Path $sourceApp
      SourceCommit = $script:TestCommit
    }
    $receipts += New-ChannelReceipt -Definition $definition -Evidence $evidence -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit
  }
  $reader = {
    param($Path)
    $expected = '3.0.0+1'
    if ($Path -match '[\\/]output[\\/]') {
      $expected = '3.0.0.1'
    }
    return [pscustomobject]@{ FileVersion = $expected; ProductVersion = $expected }
  }
  return [pscustomobject]@{
    Root = $root
    Receipts = $receipts
    Reader = $reader
    SourceAppPaths = $sourceAppPaths
  }
}

function Assert-GroupFixture {
  param($Fixture)
  return Assert-ReleaseGroup -Receipts $Fixture.Receipts -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit -WindowsInfoReader $Fixture.Reader
}

function New-ManifestPackageFixture {
  param($Manifest, $Fixture)
  $package = Join-Path $Fixture.Root 'package'
  New-Item -ItemType Directory -Path $package -Force | Out-Null
  foreach ($receipt in $Fixture.Receipts) {
    $destination = Join-Path $package "output/$($receipt.Definition.Channel)"
    New-Item -ItemType Directory -Path $destination -Force | Out-Null
    foreach ($file in @(Get-ChildItem -LiteralPath $receipt.Definition.OutputDir -File)) {
      Copy-Item -LiteralPath $file.FullName -Destination $destination
    }
  }
  Write-TestFile -Path (Join-Path $package 'manifest.json') -Text ($Manifest | ConvertTo-Json -Depth 8)
  $zip = Join-Path $Fixture.Root 'group.zip'
  New-ZipFromDirectory -SourceDirectory $package -DestinationPath $zip
  return [pscustomobject]@{ Package = $package; Zip = $zip }
}

Invoke-Test 'real repository has eleven consistent version projections' {
  $projections = @(Get-VersionProjections -Root $script:RepoRoot)
  Assert-Equal 11 $projections.Count 'Projection count.'
  & $script:VersionScript -Check -Root $script:RepoRoot
}

Invoke-Test 'sync repairs all projections and writes UTF-8 without BOM' {
  $fixture = New-VersionFixture
  foreach ($relative in (Get-VersionFixturePaths)) {
    $path = Join-Path $fixture $relative
    if ($relative -like '*pubspec.yaml') {
      Replace-TestText -Path $path -Old '3.0.0+1' -New '2.9.0+9'
    } elseif ($relative -like '*.dart') {
      Replace-TestText -Path $path -Old "const kAppVersion = '3.0.0';" -New "const kAppVersion = '2.9.0';"
    } else {
      Replace-TestText -Path $path -Old '#define MyAppVersion "3.0.0"' -New '#define MyAppVersion "2.9.0"'
      Replace-TestText -Path $path -Old '#define MyAppBuild "1"' -New '#define MyAppBuild "9"'
    }
  }
  & $script:VersionScript -Root $fixture
  & $script:VersionScript -Check -Root $fixture
  foreach ($relative in (Get-VersionFixturePaths)) {
    $bytes = [IO.File]::ReadAllBytes((Join-Path $fixture $relative))
    Assert-True ($bytes.Length -lt 3 -or -not ($bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)) "BOM found in $relative."
  }
}

Invoke-Test 'version drift is rejected in every one of eleven projections' {
  $fixture = New-VersionFixture
  $cases = @(
    @('src/user_client/frontend/pubspec.yaml', '3.0.0+1', '3.0.1+1'),
    @('src/user_client/frontend/lib/modes/ai/app_shell.dart', "const kAppVersion = '3.0.0';", "const kAppVersion = '3.0.1';"),
    @('src/user_client/frontend/lib/modes/traditional/app_shell.dart', "const kAppVersion = '3.0.0';", "const kAppVersion = '3.0.1';"),
    @('installer/user_client/setup.iss', '#define MyAppVersion "3.0.0"', '#define MyAppVersion "3.0.1"'),
    @('src/dev_client/frontend/pubspec.yaml', '3.0.0+1', '3.0.1+1'),
    @('src/dev_client/frontend/lib/modes/ai/app_shell.dart', "const kAppVersion = '3.0.0';", "const kAppVersion = '3.0.1';"),
    @('src/dev_client/frontend/lib/modes/traditional/app_shell.dart', "const kAppVersion = '3.0.0';", "const kAppVersion = '3.0.1';"),
    @('installer/dev_client/setup.iss', '#define MyAppVersion "3.0.0"', '#define MyAppVersion "3.0.1"'),
    @('src/admin_client/pubspec.yaml', '3.0.0+1', '3.0.1+1'),
    @('src/admin_client/lib/main.dart', "const kAppVersion = '3.0.0';", "const kAppVersion = '3.0.1';"),
    @('installer/admin_client/setup.iss', '#define MyAppVersion "3.0.0"', '#define MyAppVersion "3.0.1"')
  )
  foreach ($case in $cases) {
    $path = Join-Path $fixture $case[0]
    Replace-TestText -Path $path -Old $case[1] -New $case[2]
    $before = Get-Sha256 -Path (Join-Path $fixture 'version.json')
    Assert-Throws { & $script:VersionScript -Check -Root $fixture } 'drift'
    Assert-Equal $before (Get-Sha256 -Path (Join-Path $fixture 'version.json')) 'Read-only check changed version.json.'
    Restore-VersionFixtureFile -Fixture $fixture -Relative $case[0]
  }
}

Invoke-Test 'build drift is rejected in pubspec and Inno projections' {
  $fixture = New-VersionFixture
  $paths = @(
    'src/user_client/frontend/pubspec.yaml',
    'src/dev_client/frontend/pubspec.yaml',
    'src/admin_client/pubspec.yaml'
  )
  foreach ($relative in $paths) {
    Replace-TestText -Path (Join-Path $fixture $relative) -Old '3.0.0+1' -New '3.0.0+2'
    Assert-Throws { & $script:VersionScript -Check -Root $fixture } 'drift'
    Restore-VersionFixtureFile -Fixture $fixture -Relative $relative
  }
  foreach ($relative in @('installer/user_client/setup.iss', 'installer/dev_client/setup.iss', 'installer/admin_client/setup.iss')) {
    Replace-TestText -Path (Join-Path $fixture $relative) -Old '#define MyAppBuild "1"' -New '#define MyAppBuild "2"'
    Assert-Throws { & $script:VersionScript -Check -Root $fixture } 'drift'
    Restore-VersionFixtureFile -Fixture $fixture -Relative $relative
  }
}

Invoke-Test 'invalid V3 versions and builds are rejected' {
  foreach ($version in @('2.14.4', '4.0.0', 'v3.0.0', '3.0', '3.0.0.0', '3.01.0', '3.0.0-beta')) {
    $fixture = New-VersionFixture -Truth ("{`"version`":`"$version`",`"build`":1}")
    Assert-Throws { & $script:VersionScript -Check -Root $fixture } 'Invalid V3 version'
  }
  foreach ($build in @('0', '-1', '65536', '1.5', '"1"')) {
    $fixture = New-VersionFixture -Truth "{`"version`":`"3.0.0`",`"build`":$build}"
    Assert-Throws { & $script:VersionScript -Check -Root $fixture } 'build'
  }
}

Invoke-Test 'source gate requires r3 and a clean worktree' {
  Assert-Throws {
    Assert-ReleaseSource -Version '3.0.0' -Branch 'r2' -Head $script:TestCommit
  } 'requires branch r3'
  Assert-Throws {
    Assert-ReleaseSource -Version '3.0.0' -Branch 'r3' -StatusLines @('?? src/generation_server/') -Head $script:TestCommit
  } 'clean source worktree'
}

Invoke-Test 'first V3 release needs no tag and later versions use formal tags only' {
  Assert-ReleaseSource -Version '3.0.0' -Branch 'r3' -Head $script:TestCommit -Tags @()
  Assert-ReleaseSource -Version '3.10.0' -Branch 'r3' -Head $script:TestCommit -Tags @('v2.14.4', 'v3.9.9', 'v3.10.0-beta', 'not-a-tag')
  Assert-Equal 'v3.9.9' (Get-LatestFormalV3Tag -Tags @('v3.2.0', 'v3.9.9', 'v3.10.0-beta')) 'Formal tag selection.'
}

Invoke-Test 'same-version and downgrade releases are rejected' {
  Assert-Throws {
    Assert-ReleaseSource -Version '3.0.0' -Branch 'r3' -Head $script:TestCommit -Tags @('v3.0.0')
  } 'must be higher'
  Assert-Throws {
    Assert-ReleaseSource -Version '3.0.0' -Branch 'r3' -Head $script:TestCommit -Tags @('v3.0.1')
  } 'must be higher'
}

Invoke-Test 'HEAD changes are rejected' {
  Assert-Throws {
    Assert-HeadUnchanged -Expected $script:TestCommit -Actual ('b'.PadLeft(40, 'b'))
  } 'HEAD changed'
  $fixture = New-GroupFixture
  $fixture.Receipts[0].SourceCommit = 'b'.PadLeft(40, 'b')
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'HEAD changed'
}

Invoke-Test 'missing package is rejected before manifest creation' {
  $fixture = New-GroupFixture
  $admin = $fixture.Receipts[2].Definition
  Remove-Item -LiteralPath (Join-Path $admin.OutputDir ($admin.InstallerBaseName + '.exe'))
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'exactly one'
}

Invoke-Test 'stale package is rejected' {
  $fixture = New-GroupFixture
  $user = $fixture.Receipts[0].Definition
  $path = Join-Path $user.OutputDir ($user.InstallerBaseName + '.exe')
  (Get-Item -LiteralPath $path).LastWriteTimeUtc = [DateTime]::UtcNow.AddHours(-1)
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'Stale artifact'
}

Invoke-Test 'wrong source commit is rejected' {
  $fixture = New-GroupFixture
  $fixture.Receipts[1].SourceCommit = 'c'.PadLeft(40, 'c')
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'HEAD changed'
}

Invoke-Test 'wrong installer hash is rejected' {
  $fixture = New-GroupFixture
  $dev = $fixture.Receipts[1].Definition
  $path = Join-Path $dev.OutputDir ($dev.InstallerBaseName + '.exe')
  [IO.File]::AppendAllText($path, 'tampered')
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'hash/size mismatch'
}

Invoke-Test 'wrong deployed app.so hash is rejected' {
  $fixture = New-GroupFixture
  $user = $fixture.Receipts[0].Definition
  Write-TestFile -Path (Join-Path $user.ReleaseDir 'data/app.so') -Text 'wrong-app-so'
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'app.so hash mismatch'
}

Invoke-Test 'missing unified engine is rejected' {
  $fixture = New-GroupFixture
  $dev = $fixture.Receipts[1].Definition
  Remove-Item -LiteralPath (Join-Path $dev.ReleaseDir 'fengshen-engine.exe')
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'Missing required artifact'
}

Invoke-Test 'legacy V2 engine is rejected' {
  $fixture = New-GroupFixture
  $dev = $fixture.Receipts[1].Definition
  Write-TestFile -Path (Join-Path $dev.ReleaseDir 'fengshen-engine-v2.exe') -Text 'stale-engine-v2'
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'Legacy V2 payload'
}

Invoke-Test 'legacy V2 UI directory is rejected' {
  $fixture = New-GroupFixture
  $dev = $fixture.Receipts[1].Definition
  Write-TestFile -Path (Join-Path $dev.ReleaseDir 'v2/data/app.so') -Text 'stale-v2-ui'
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'Legacy V2 payload'
}

Invoke-Test 'missing installer volume is rejected' {
  $fixture = New-GroupFixture
  $user = $fixture.Receipts[0].Definition
  Remove-Item -LiteralPath (Join-Path $user.OutputDir ($user.InstallerBaseName + '-2.bin'))
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'artifact count changed'
}

Invoke-Test 'Windows FileVersion and ProductVersion drift is rejected' {
  $fixture = New-GroupFixture
  $badReader = {
    param($Path)
    return [pscustomobject]@{ FileVersion = '3.0.0+1'; ProductVersion = '3.0.0+1' }
  }
  Assert-Throws {
    Assert-ReleaseGroup -Receipts $fixture.Receipts -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit -WindowsInfoReader $badReader
  } 'Windows version mismatch'
}

Invoke-Test 'Inno padded version strings are accepted' {
  $fixture = New-GroupFixture
  $paddedReader = {
    param($Path)
    $expected = '3.0.0+1'
    if ($Path -match '[\\/]output[\\/]') {
      $expected = '3.0.0.1'
    }
    return [pscustomobject]@{
      FileVersion = $expected.PadRight(20)
      ProductVersion = $expected.PadRight(43)
    }
  }
  $manifest = Assert-ReleaseGroup -Receipts $fixture.Receipts -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit -WindowsInfoReader $paddedReader
  Assert-Equal '3.0.0' $manifest.version 'Manifest version.'
  Assert-Equal 3 $manifest.channels.Count 'Manifest channel count.'
}

Invoke-Test 'Flutter generated Windows files are exempt from EOL conversion' {
  $paths = @(
    'src/admin_client/windows/flutter/generated_plugin_registrant.cc',
    'src/admin_client/windows/flutter/generated_plugin_registrant.h',
    'src/admin_client/windows/flutter/generated_plugins.cmake',
    'src/dev_client/frontend/windows/flutter/generated_plugin_registrant.cc',
    'src/dev_client/frontend/windows/flutter/generated_plugin_registrant.h',
    'src/dev_client/frontend/windows/flutter/generated_plugins.cmake',
    'src/user_client/frontend/windows/flutter/generated_plugin_registrant.cc',
    'src/user_client/frontend/windows/flutter/generated_plugin_registrant.h',
    'src/user_client/frontend/windows/flutter/generated_plugins.cmake'
  )
  foreach ($relative in $paths) {
    $lines = @(git -C $script:RepoRoot check-attr text -- $relative)
    Assert-Equal 1 $lines.Count "check-attr line count for $relative."
    Assert-True ($lines[0] -like '*: text: unset') "EOL conversion must stay disabled for $relative, found '$($lines[0])'."
  }
}

Invoke-Test 'sidecar payload is exempt from runtime junk excludes' {
  foreach ($channel in @('user', 'dev')) {
    $iss = Join-Path $script:RepoRoot "installer/${channel}_client/setup.iss"
    $entries = @()
    $current = $null
    foreach ($line in @([IO.File]::ReadAllLines($iss))) {
      if ($line -match '^Source:') {
        if ($null -ne $current) { $entries += $current }
        $current = $line
      } elseif ($null -ne $current -and $line -match '^\s+Excludes:') {
        $current += ' ' + $line.Trim()
      } elseif ($line -match '^\[') {
        if ($null -ne $current) { $entries += $current }
        $current = $null
      }
    }
    if ($null -ne $current) { $entries += $current }

    $sidecar = @($entries | Where-Object { $_ -match 'sidecar\\\*' -and $_ -match 'DestDir: "\{app\}\\sidecar"' })
    Assert-Equal 1 $sidecar.Count "$channel sidecar entry count."
    $sidecarExcludes = [regex]::Match($sidecar[0], 'Excludes: "([^"]*)"').Groups[1].Value
    Assert-Equal '.git,*\.git\*' $sidecarExcludes "$channel sidecar must only exclude .git."
    Assert-True ($sidecar[0] -match 'skipifsourcedoesntexist') "$channel sidecar entry must tolerate a slim payload."

    $general = @($entries | Where-Object { $_ -match '^Source: "\{#MyReleaseDir\}\\\*"' })
    Assert-Equal 1 $general.Count "$channel general entry count."
    $generalExcludes = [regex]::Match($general[0], 'Excludes: "([^"]*)"').Groups[1].Value
    Assert-True ($generalExcludes -match 'sidecar\\\*') "$channel general entry must hand sidecar off, found '$generalExcludes'."
  }
}

Invoke-Test 'Web and Android generated metadata are checked for both fields' {
  $fixture = New-FixtureRoot
  $web = Join-Path $fixture 'web'
  Write-TestFile -Path (Join-Path $web 'version.json') -Text '{"version":"3.0.0","build_number":"1"}'
  Assert-WebVersionMetadata -WebDirectory $web -Version '3.0.0' -Build 1
  Assert-AndroidVersionMetadata -BadgingText "package: name='fixture' versionCode='1' versionName='3.0.0'" -Version '3.0.0' -Build 1
  Write-TestFile -Path (Join-Path $web 'version.json') -Text '{"version":"3.0.1","build_number":"1"}'
  Assert-Throws { Assert-WebVersionMetadata -WebDirectory $web -Version '3.0.0' -Build 1 } 'Web version drift'
  Write-TestFile -Path (Join-Path $web 'version.json') -Text '{"version":"3.0.0","build_number":"2"}'
  Assert-Throws { Assert-WebVersionMetadata -WebDirectory $web -Version '3.0.0' -Build 1 } 'Web version drift'
  Assert-Throws {
    Assert-AndroidVersionMetadata -BadgingText "package: name='fixture' versionCode='2' versionName='3.0.0'" -Version '3.0.0' -Build 1
  } 'Android version drift'
  Assert-Throws {
    Assert-AndroidVersionMetadata -BadgingText "package: name='fixture' versionCode='1' versionName='3.0.1'" -Version '3.0.0' -Build 1
  } 'Android version drift'
}

Invoke-Test 'release gate rejects Provider canaries in installers and release metadata' {
  $canaries = @('test-deepseek-key-not-for-production', 'test-minimax-key-not-for-production')
  $installerFixture = New-GroupFixture
  $user = $installerFixture.Receipts[0].Definition
  $installerPath = Join-Path $user.OutputDir ($user.InstallerBaseName + '.exe')
  Write-TestFile -Path $installerPath -Text ('fresh-installer-' + $canaries[0])
  $evidence = [pscustomobject]@{
    StartedUtc = [DateTime]::UtcNow.AddSeconds(-2)
    AppSoSha256 = Get-Sha256 -Path $installerFixture.SourceAppPaths['user']
    SourceCommit = $script:TestCommit
  }
  $installerFixture.Receipts[0] = New-ChannelReceipt -Definition $user -Evidence $evidence -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit
  Assert-Throws {
    Assert-ReleaseGroup -Receipts $installerFixture.Receipts -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit -WindowsInfoReader $installerFixture.Reader -SecretCanaries $canaries
  } 'Provider secret canary'

  $metadataFixture = New-GroupFixture
  $metadataPath = Join-Path $metadataFixture.Receipts[1].Definition.ReleaseDir 'artifact-metadata.json'
  Write-TestFile -Path $metadataPath -Text ('{"credential":"' + $canaries[1] + '"}')
  Assert-Throws {
    Assert-ReleaseGroup -Receipts $metadataFixture.Receipts -Version '3.0.0' -Build 1 -SourceCommit $script:TestCommit -WindowsInfoReader $metadataFixture.Reader -SecretCanaries $canaries
  } 'Provider secret canary'
}

Invoke-Test 'successful group emits one-commit manifest with channels, hashes and optional artifacts' {
  $fixture = New-GroupFixture
  $adminReceipt = $fixture.Receipts[2]
  Write-TestFile -Path (Join-Path $adminReceipt.Definition.OutputDir 'admin.web.zip') -Text 'web-fixture'
  Add-ChannelExtraArtifact -Receipt $adminReceipt -Name 'admin.web.zip'
  Write-TestFile -Path (Join-Path $adminReceipt.Definition.OutputDir 'admin.apk') -Text 'android-fixture'
  Add-ChannelExtraArtifact -Receipt $adminReceipt -Name 'admin.apk'
  $manifest = Assert-GroupFixture -Fixture $fixture
  Assert-Equal '3.0.0' $manifest.version 'Manifest version.'
  Assert-Equal 1 $manifest.build 'Manifest build.'
  Assert-Equal $script:TestCommit $manifest.source_commit 'Manifest commit.'
  Assert-Equal 3 $manifest.channels.Count 'Manifest channel count.'
  Assert-Equal 'user,dev,admin' (($manifest.channels | ForEach-Object { $_.channel }) -join ',') 'Manifest channels.'
  Assert-Equal 3 $manifest.channels[2].artifacts.Count 'Optional admin artifacts.'
  foreach ($channel in $manifest.channels) {
    Assert-Equal $script:TestCommit $channel.source_commit 'Channel commit.'
    foreach ($artifact in $channel.artifacts) {
      $path = Join-Path $fixture.Root $artifact.path
      Assert-Equal $artifact.sha256 (Get-Sha256 -Path $path) "Manifest hash for $($artifact.path)."
    }
  }
  $package = New-ManifestPackageFixture -Manifest $manifest -Fixture $fixture
  Assert-ZipArtifacts -ZipPath $package.Zip -Manifest $manifest
}

Invoke-Test 'zip verification rejects a volume missing from the package' {
  $fixture = New-GroupFixture
  $manifest = Assert-GroupFixture -Fixture $fixture
  $package = New-ManifestPackageFixture -Manifest $manifest -Fixture $fixture
  $missing = Join-Path $package.Package 'output/user/user-v3.0.0-installer-2.bin'
  Remove-Item -LiteralPath $missing
  $badZip = Join-Path $fixture.Root 'bad-group.zip'
  New-ZipFromDirectory -SourceDirectory $package.Package -DestinationPath $badZip
  Assert-Throws { Assert-ZipArtifacts -ZipPath $badZip -Manifest $manifest } 'Formal zip is missing'
}

Invoke-Test 'V3 user installer identity and uninstall scope are isolated from V2' {
  $setup = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'installer/user_client/setup.iss'))
  $make = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'installer/user_client/make.ps1'))
  Assert-True ($setup.Contains('#define MyAppName "挂载生成器(用户版)"')) 'User installer display name drifted.'
  Assert-True ($setup.Contains('AppId={{C3A91E64-72B5-4E6F-9E43-9D0E0C62A8F1}')) 'V3 AppId drifted.'
  Assert-True (-not $setup.Contains('AppId={{B7E2A1C4-3F5D-4E8A-9C6B-2D1F0A8E7B3C}')) 'V3 reuses the V2 AppId.'
  Assert-True ($setup.Contains('DefaultDirName={localappdata}\Programs\FengshenSlicerV3')) 'V3 install directory is not independent.'
  Assert-True ($setup.Contains('v3-data\*')) 'Installer can include V3 runtime data.'
  Assert-True ($setup.Contains('Type: files; Name: "{app}\v3-data\app.lock"')) 'Uninstall lock cleanup escaped the V3 data root.'
  Assert-True ($make.Contains("'v3-data'")) 'Packaging cleanup omits V3 runtime data.'
}

Invoke-Test 'mount generator names preserve internal identities and install directories' {
  $cases = @(
    @{ Channel = 'user'; Edition = '用户版'; Exe = 'fengshen-slicer-ui.exe'; InstallDir = 'FengshenSlicerV3'; Original = 'fengshen_ui.exe' },
    @{ Channel = 'dev'; Edition = '开发版'; Exe = 'fengshen-slicer-ui.exe'; InstallDir = 'FengshenSlicerInternal'; Original = 'fengshen_ui.exe' },
    @{ Channel = 'admin'; Edition = '管理版'; Exe = 'fengshen_card_admin.exe'; InstallDir = 'FengshenCardAdmin'; Original = 'fengshen_card_admin.exe' }
  )
  foreach ($case in $cases) {
    $channel = $case.Channel
    $setup = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "installer/${channel}_client/setup.iss"))
    Assert-True ($setup.Contains("#define MyAppName `"挂载生成器($($case.Edition))`"")) "$channel app name."
    Assert-True ($setup.Contains("OutputBaseFilename=挂载生成器-$($case.Edition)-v{#MyAppVersion}-installer")) "$channel artifact name."
    Assert-True ($setup.Contains("#define MyAppExeName `"$($case.Exe)`"")) "$channel executable identity changed."
    Assert-True ($setup.Contains("DefaultDirName={localappdata}\Programs\$($case.InstallDir)")) "$channel install directory changed."
    Assert-True (-not $setup.Contains('峰神引擎-切片生成器')) "$channel old installer name remains."

    $frontend = if ($channel -eq 'admin') { 'src/admin_client' } else { "src/${channel}_client/frontend" }
    $runner = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "$frontend/windows/runner/Runner.rc"))
    Assert-True ($runner.Contains("VALUE `"ProductName`", `"挂载生成器($($case.Edition))`"")) "$runner product name."
    Assert-True ($runner.Contains("VALUE `"FileDescription`", `"挂载生成器($($case.Edition))`"")) "$runner file description."
    Assert-True ($runner.Contains("VALUE `"OriginalFilename`", `"$($case.Original)`"")) "$runner original filename changed."

    $nativeTitle = switch ($case.Edition) {
      '用户版' { '\u6302\u8F7D\u751F\u6210\u5668(\u7528\u6237\u7248)' }
      '开发版' { '\u6302\u8F7D\u751F\u6210\u5668(\u5F00\u53D1\u7248)' }
      '管理版' { '\u6302\u8F7D\u751F\u6210\u5668(\u7BA1\u7406\u7248)' }
    }
    $main = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "$frontend/windows/runner/main.cpp"))
    Assert-True ($main.Contains($nativeTitle)) "$channel native window title."
  }
}

Invoke-Test 'standard window sizes match the ModelSurge reference at both startup layers' {
  $cases = @(
    @{ Channel = 'user'; Frontend = 'src/user_client/frontend'; Entry = 'lib/main.dart' },
    @{ Channel = 'dev'; Frontend = 'src/dev_client/frontend'; Entry = 'lib/main.dart' },
    @{ Channel = 'admin'; Frontend = 'src/admin_client'; Entry = 'lib/window_frame_io.dart' }
  )
  foreach ($case in $cases) {
    $native = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "$($case.Frontend)/windows/runner/main.cpp"))
    Assert-True ($native.Contains('Win32Window::Size size(1280, 720);')) "$($case.Channel) native standard size drifted."

    $flutter = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "$($case.Frontend)/$($case.Entry)"))
    Assert-True ($flutter.Contains('size: Size(1180, 760)')) "$($case.Channel) Flutter standard size drifted."
    Assert-True ($flutter.Contains('minimumSize: Size(900, 600)')) "$($case.Channel) minimum window size drifted."
  }
}

Invoke-Test 'channel definitions use unified frontends and a single engine' {
  $truth = Read-VersionTruth -Root $script:RepoRoot
  $workRoot = New-FixtureRoot
  $definitions = @(Get-ChannelDefinitions -Root $script:RepoRoot -WorkRoot $workRoot -Version $truth.Version -Build $truth.Build)
  foreach ($channel in @('user', 'dev')) {
    $definition = @($definitions | Where-Object { $_.Channel -ceq $channel })[0]
    Assert-Equal (Join-Path $script:RepoRoot "src/${channel}_client/frontend") $definition.FrontendDir "$channel unified frontend."
    Assert-Equal (Join-Path $script:RepoRoot "src/${channel}_client/backend") $definition.BackendDir "$channel unified backend."
    Assert-True $definition.IncludeEngine "$channel must include the unified engine."
    Assert-True (-not ($definition.PSObject.Properties.Name -contains 'IncludeV2')) "$channel must not define a second track."
  }
  $admin = @($definitions | Where-Object { $_.Channel -ceq 'admin' })[0]
  Assert-Equal (Join-Path $script:RepoRoot 'src/admin_client/backend') $admin.BackendDir 'Admin backend must contain the local engine.'
  Assert-True $admin.IncludeEngine 'Admin must include its local engine.'
  Assert-True (-not $admin.IncludeRuntimeAssets) 'Admin must not ship slicing runtime assets.'
  Assert-True (-not ($admin.PSObject.Properties.Name -contains 'IncludeV2')) 'Admin must not define a second track.'
}

Invoke-Test 'user and dev installers use the unified root layout and clean legacy root locks' {
  foreach ($channel in @('user', 'dev')) {
    $setup = [IO.File]::ReadAllText((Join-Path $script:RepoRoot "installer/${channel}_client/setup.iss"))
    Assert-True ($setup.Contains('#define MyAppExeName "fengshen-slicer-ui.exe"')) "$channel default executable drifted."
    Assert-True ($setup.Contains('Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon')) "$channel desktop shortcut must open the unified root app."
    Assert-True ($setup.Contains('Type: files; Name: "{app}\app.lock"')) "$channel uninstall must clean the legacy root lock."
    $general = [regex]::Match($setup, '(?m)^Source: "\{#MyReleaseDir\}\\\*"; DestDir: "\{app\}"; Flags: .*recursesubdirs.*$')
    Assert-True $general.Success "$channel installer must recursively include the unified payload."
  }
}

Invoke-Test 'development build credentials are validated and normalized to base64' {
  $raw = ('dev' + 'key with spaces').PadRight(32, 'x')
  Assert-Equal 32 ([Text.Encoding]::UTF8.GetByteCount($raw)) 'Raw credential fixture size.'
  Assert-Equal ([Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($raw))) (ConvertTo-DevelopmentKeyBase64 -Key $raw) 'Raw credential normalization.'

  $bytes = [byte[]](0..31)
  $encoded = [Convert]::ToBase64String($bytes)
  Assert-Equal $encoded (ConvertTo-DevelopmentKeyBase64 -Key $encoded) 'Base64 credential normalization.'
  Assert-Throws { ConvertTo-DevelopmentKeyBase64 -Key '' } '32'
  Assert-Throws { ConvertTo-DevelopmentKeyBase64 -Key 'short' } '32'
  Assert-Throws { ConvertTo-DevelopmentKeyBase64 -Key ([Convert]::ToBase64String([byte[]](0..15))) } '32'
  Assert-Throws { ConvertTo-DevelopmentKeyBase64 -Key ('开'.PadRight(32, '发')) } '32'
}

Invoke-Test 'changed PowerShell files parse without executing make_all' {
  foreach ($relative in @('installer/version.ps1', 'installer/make_all.ps1', 'installer/test.ps1', 'installer/user_client/make.ps1', 'installer/dev_client/make.ps1', 'installer/admin_client/make.ps1')) {
    $tokens = $null
    $errors = $null
    [void][Management.Automation.Language.Parser]::ParseFile((Join-Path $script:RepoRoot $relative), [ref]$tokens, [ref]$errors)
    Assert-Equal 0 $errors.Count "PowerShell parse errors in $relative."
  }
}

foreach ($fixture in $script:FixtureRoots) {
  if (Test-Path -LiteralPath $fixture) {
    Remove-Item -LiteralPath $fixture -Recurse -Force -ErrorAction SilentlyContinue
  }
}

Write-Host "Tests complete: $script:Passed passed, $script:Failed failed."
if ($script:Failed -ne 0) {
  exit 1
}
exit 0
