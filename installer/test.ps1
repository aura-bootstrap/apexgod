[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$script:RepoRoot = Split-Path -Parent $PSScriptRoot
$script:VersionScript = Join-Path $PSScriptRoot 'version.ps1'
$script:MakeAllScript = Join-Path $PSScriptRoot 'make_all.ps1'
$script:ComponentsRoot = Join-Path $PSScriptRoot 'components'
$script:AssembleScript = Join-Path $script:ComponentsRoot 'assemble_channel.ps1'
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

# --- Component contract helpers ---------------------------------------------
#
# These read the component scripts as syntax trees instead of running them: the
# real scripts compile Flutter and Go, so a contract test that executed them
# would be an hours-long build. Parsing still catches the breakages that matter
# (a renamed or deleted parameter, a changed manifest identity) and cannot
# execute a side effect.

function Get-ScriptAst {
  param([Parameter(Mandatory = $true)][string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { throw "Missing script: $Path" }
  $tokens = $null
  $parseErrors = $null
  $ast = [Management.Automation.Language.Parser]::ParseFile($Path, [ref]$tokens, [ref]$parseErrors)
  Assert-Equal 0 @($parseErrors).Count "PowerShell parse errors in $Path."
  return $ast
}

function Get-ScriptParameterContract {
  param([Parameter(Mandatory = $true)][string]$Path)
  $paramBlock = (Get-ScriptAst -Path $Path).ParamBlock
  if ($null -eq $paramBlock) { return [pscustomobject]@{ Names = @(); Mandatory = @() } }
  $names = @()
  $mandatory = @()
  foreach ($parameter in @($paramBlock.Parameters)) {
    $name = $parameter.Name.VariablePath.UserPath
    $names += $name
    foreach ($attribute in @($parameter.Attributes)) {
      if ($attribute -isnot [Management.Automation.Language.AttributeAst]) { continue }
      if ($attribute.TypeName.Name -cne 'Parameter') { continue }
      foreach ($pair in @($attribute.NamedArguments)) {
        if ($pair.ArgumentName -cne 'Mandatory') { continue }
        if ([string]$pair.Argument.Extent.Text -ceq '$true') { $mandatory += $name }
      }
    }
  }
  return [pscustomobject]@{ Names = @($names); Mandatory = @($mandatory) }
}

function Get-ScriptValidateSet {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$ParameterName
  )
  $paramBlock = (Get-ScriptAst -Path $Path).ParamBlock
  if ($null -eq $paramBlock) { return @() }
  foreach ($parameter in @($paramBlock.Parameters)) {
    if ($parameter.Name.VariablePath.UserPath -cne $ParameterName) { continue }
    foreach ($attribute in @($parameter.Attributes)) {
      if ($attribute -isnot [Management.Automation.Language.AttributeAst]) { continue }
      if ($attribute.TypeName.Name -cne 'ValidateSet') { continue }
      return @($attribute.PositionalArguments | ForEach-Object { [string]$_.Extent.Text.Trim("'", '"') })
    }
  }
  return @()
}

# Named arguments of the single New-ComponentManifest call in a build script,
# keyed by parameter name. Values are AST nodes so the caller can tell a string
# literal from a variable reference.
function Get-ManifestCallArguments {
  param([Parameter(Mandatory = $true)][string]$Path)
  $calls = @((Get-ScriptAst -Path $Path).FindAll({
      param($node)
      $node -is [Management.Automation.Language.CommandAst] -and $node.GetCommandName() -ceq 'New-ComponentManifest'
    }, $true))
  if ($calls.Count -ne 1) {
    throw "Expected exactly one New-ComponentManifest call in $Path, found $($calls.Count)."
  }
  $elements = @($calls[0].CommandElements)
  $named = @{}
  for ($index = 1; $index -lt $elements.Count; $index++) {
    if ($elements[$index] -isnot [Management.Automation.Language.CommandParameterAst]) { continue }
    $name = $elements[$index].ParameterName
    if ($index + 1 -ge $elements.Count) { continue }
    if ($elements[$index + 1] -is [Management.Automation.Language.CommandParameterAst]) { continue }
    $named[$name] = $elements[$index + 1]
    $index++
  }
  return $named
}

function Get-ManifestArgumentLiteral {
  param([Parameter(Mandatory = $true)]$Arguments, [Parameter(Mandatory = $true)][string]$Name)
  if (-not $Arguments.Contains($Name)) { throw "New-ComponentManifest is not passed -$Name." }
  $node = $Arguments[$Name]
  if ($node -is [Management.Automation.Language.StringConstantExpressionAst]) { return [string]$node.Value }
  if ($node -is [Management.Automation.Language.VariableExpressionAst]) { return ('$' + $node.VariablePath.UserPath) }
  return [string]$node.Extent.Text
}

# extra.<key> reads in assemble_channel.ps1, attributed to a component through
# the variable that holds its verified part. Reading the keys back out of the
# consumer keeps this list from going stale in either direction.
function Get-AssemblyExtraReads {
  param([Parameter(Mandatory = $true)][string]$Variable)
  $text = [IO.File]::ReadAllText($script:AssembleScript)
  $pattern = [regex]::Escape('$' + $Variable) + '\.Manifest\.extra\.([A-Za-z0-9_]+)'
  return @([regex]::Matches($text, $pattern) | ForEach-Object { $_.Groups[1].Value } | Sort-Object -Unique)
}

# The variable assemble_channel.ps1 holds each verified part in, mapped to the
# build script that produces it. Both ends of the extra-key contract come from
# these two tables, so neither can drift silently.
$script:AssemblyPartVariables = [ordered]@{
  ui = 'ui'; engine = 'engine'
  resource_center = 'resource'; dev_server = 'devServer'
}
$script:ComponentBuildScripts = [ordered]@{
  ui = 'build_ui.ps1'; engine = 'build_engine.ps1'
  resource_center = 'build_resource_center.ps1'; dev_server = 'build_dev_server.ps1'
}
$script:ComponentPartDirs = [ordered]@{
  ui = 'ui'; engine = 'engine'
  resource_center = 'resource-center'; dev_server = 'dev-server'
}
$script:ComponentManifestChannelArguments = [ordered]@{
  ui = '$Channel'; engine = '$Channel'
  resource_center = '$Channel'; dev_server = 'dev'
}

# Keys of every hashtable literal in a script. The extra sections are built as
# [pscustomobject]@{...} or [ordered]@{...}, so a key the consumer reads but the
# producer never writes shows up as a hole here rather than as a runtime surprise.
function Get-ScriptHashtableKeys {
  param([Parameter(Mandatory = $true)][string]$Path)
  $keys = @()
  foreach ($table in @((Get-ScriptAst -Path $Path).FindAll({
        param($node) $node -is [Management.Automation.Language.HashtableAst]
      }, $true))) {
    foreach ($pair in @($table.KeyValuePairs)) { $keys += [string]$pair.Item1.Extent.Text }
  }
  return @($keys | Sort-Object -Unique)
}

# Source lines of every call to one of $Names. Used to prove ordering: a guard
# that runs after the work it is supposed to gate is not a guard.
function Get-CommandLineNumbers {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string[]]$Names
  )
  $lines = @()
  foreach ($call in @((Get-ScriptAst -Path $Path).FindAll({
        param($node) $node -is [Management.Automation.Language.CommandAst]
      }, $true))) {
    $command = $call.GetCommandName()
    if ($null -eq $command) { continue }
    if ($Names -cnotcontains $command) { continue }
    $lines += $call.Extent.StartLineNumber
  }
  return @($lines | Sort-Object)
}

# Which named arguments make_all.ps1 binds to each stage script, read out of the
# orchestrator's own syntax tree. Requirement 8.4 asks a renamed or deleted
# parameter to fail here rather than at the end of a multi-hour release run, so
# both directions are checked against the callee's param block.
function Get-MakeAllStageBindings {
  $ast = Get-ScriptAst -Path $script:MakeAllScript

  # $name = @{ ... } seeds a table; $name['Key'] = ... adds to it later.
  # On the right of an assignment a bare @{...} is wrapped in a
  # CommandExpressionAst, so unwrap before testing for a hashtable literal.
  $tableKeys = @{}
  foreach ($statement in @($ast.FindAll({
        param($node) $node -is [Management.Automation.Language.AssignmentStatementAst]
      }, $true))) {
    $left = $statement.Left
    if ($left -is [Management.Automation.Language.VariableExpressionAst]) {
      $right = $statement.Right
      if ($right -is [Management.Automation.Language.CommandExpressionAst]) { $right = $right.Expression }
      if ($right -isnot [Management.Automation.Language.HashtableAst]) { continue }
      $name = $left.VariablePath.UserPath
      if (-not $tableKeys.ContainsKey($name)) { $tableKeys[$name] = @() }
      foreach ($pair in @($right.KeyValuePairs)) { $tableKeys[$name] += [string]$pair.Item1.Extent.Text }
      continue
    }
    if ($left -isnot [Management.Automation.Language.IndexExpressionAst]) { continue }
    if ($left.Target -isnot [Management.Automation.Language.VariableExpressionAst]) { continue }
    if ($left.Index -isnot [Management.Automation.Language.StringConstantExpressionAst]) { continue }
    $name = $left.Target.VariablePath.UserPath
    if (-not $tableKeys.ContainsKey($name)) { $tableKeys[$name] = @() }
    $tableKeys[$name] += [string]$left.Index.Value
  }

  $bindings = [ordered]@{}
  foreach ($call in @($ast.FindAll({
        param($node)
        $node -is [Management.Automation.Language.CommandAst] -and
        (@('Invoke-ComponentBuild', 'Invoke-ComponentStage') -ccontains $node.GetCommandName())
      }, $true))) {
    $elements = @($call.CommandElements)
    $scriptName = ''
    $keys = @()
    for ($index = 1; $index -lt $elements.Count; $index++) {
      if ($elements[$index] -isnot [Management.Automation.Language.CommandParameterAst]) { continue }
      $parameter = $elements[$index].ParameterName
      if ($index + 1 -ge $elements.Count) { continue }
      if ($elements[$index + 1] -is [Management.Automation.Language.CommandParameterAst]) { continue }
      $value = $elements[$index + 1]
      $index++
      if ($parameter -ceq 'Script') {
        foreach ($literal in @($value.FindAll({
              param($node) $node -is [Management.Automation.Language.StringConstantExpressionAst]
            }, $true))) {
          if ([string]$literal.Value -clike '*.ps1') { $scriptName = [string]$literal.Value }
        }
      } elseif ($parameter -ceq 'Arguments') {
        if ($value -is [Management.Automation.Language.CommandExpressionAst]) { $value = $value.Expression }
        if ($value -is [Management.Automation.Language.HashtableAst]) {
          foreach ($pair in @($value.KeyValuePairs)) { $keys += [string]$pair.Item1.Extent.Text }
        } elseif ($value -is [Management.Automation.Language.VariableExpressionAst]) {
          $name = $value.VariablePath.UserPath
          if ($tableKeys.ContainsKey($name)) { $keys += @($tableKeys[$name]) }
        }
      }
    }
    if ([string]::IsNullOrEmpty($scriptName)) { continue }
    $bindings[$scriptName] = @($keys | Sort-Object -Unique)
  }
  return $bindings
}

# Synthetic parts for every component a channel owns, written with the real
# manifest writer and laid out exactly the way the matching build script lays
# them out. Assembly cannot tell these from a real build, which is the point:
# the tests below exercise the shipped assembly logic, not a model of it.
#
# $SourceCommit must be the repository HEAD, because assemble_channel.ps1 reads
# HEAD itself and rejects a part built from any other commit.
function New-AssemblyFixture {
  param(
    [Parameter(Mandatory = $true)][ValidateSet('user', 'dev', 'admin')][string]$Channel,
    [Parameter(Mandatory = $true)][string]$SourceCommit,
    [string]$Version = '3.0.0',
    [int]$Build = 1
  )

  $root = New-FixtureRoot
  $definition = Get-ChannelDefinition -Root $script:RepoRoot -Channel $Channel
  $owned = @(Get-ChannelComponents -Channel $Channel)

  # --- ui -------------------------------------------------------------------
  $uiPart = Join-Path $root 'ui-part'
  $uiRoot = Join-Path $uiPart 'ui'
  Write-TestFile -Path (Join-Path $uiRoot $definition.DeployedUiName) -Text "synthetic-ui-$Channel"
  Write-TestFile -Path (Join-Path $uiRoot 'data/app.so') -Text "synthetic-app-so-$Channel"
  Write-TestFile -Path (Join-Path $uiRoot 'flutter_windows.dll') -Text 'synthetic-flutter-runner'
  $appSoSha256 = Get-ComponentSha256 -Path (Join-Path $uiRoot 'data/app.so')
  Write-ComponentManifest -Output $uiPart -Manifest (New-ComponentManifest -Component 'ui' -Channel $Channel `
    -Version $Version -Build $Build -SourceCommit $SourceCommit -PartRoot $uiPart -PartDir 'ui' `
    -ArtifactPaths @("ui/$($definition.DeployedUiName)", 'ui/data/app.so', 'ui/flutter_windows.dll') `
    -Extra ([pscustomobject]@{
      deployed_ui_name = $definition.DeployedUiName
      source_ui_name = $definition.SourceUiName
      app_so_sha256 = $appSoSha256
      file_version = "$Version+$Build"
      fusion_mode = 'slim'
      fusion_png_count = 0
    })) | Out-Null

  # --- engine ---------------------------------------------------------------
  $enginePart = Join-Path $root 'engine-part'
  $engineExe = Join-Path $enginePart 'engine/engine.exe'
  Write-TestFile -Path $engineExe -Text "synthetic-engine-$Channel"
  $engineSha256 = Get-ComponentSha256 -Path $engineExe
  Write-ComponentManifest -Output $enginePart -Manifest (New-ComponentManifest -Component 'engine' -Channel $Channel `
    -SourceCommit $SourceCommit -PartRoot $enginePart -PartDir 'engine' `
    -ArtifactPaths @('engine/engine.exe') `
    -Extra ([pscustomobject]@{
      internal_flavor = [bool]$definition.InternalFlavor
      engine_sha256 = $engineSha256
    })) | Out-Null

  # --- resource center ------------------------------------------------------
  # One group per verification rule the manifest supports: sha256 (staged),
  # count (fusion PNGs) and filecount (payload tree).
  $resourcePart = ''
  if ($owned -ccontains 'resource_center') {
    $resourcePart = Join-Path $root 'resource-center-part'
    $resourceRoot = Join-Path $resourcePart 'resource-center'

    $voicesRoot = Join-Path $resourceRoot 'voices'
    $voiceRecords = @()
    foreach ($name in @('manifest.json', 'a.wav')) {
      $path = Join-Path $voicesRoot $name
      Write-TestFile -Path $path -Text "synthetic-voice-$name"
      $voiceRecords += [pscustomobject]@{
        path = $name; sha256 = (Get-ComponentSha256 -Path $path); bytes = (Get-Item -LiteralPath $path).Length
      }
    }

    $fusionRoot = Join-Path $root 'fusion-assets/mode1'
    for ($index = 1; $index -le 2; $index++) {
      Write-TestFile -Path (Join-Path $fusionRoot "t$index.png") -Text "synthetic-fusion-png-$index"
    }

    $payloadRoot = Join-Path $root 'payload/venv'
    Write-TestFile -Path (Join-Path $payloadRoot 'pyvenv.cfg') -Text 'home = synthetic'
    Write-TestFile -Path (Join-Path $payloadRoot 'lib/m1.py') -Text 'synthetic-module-1'
    Write-TestFile -Path (Join-Path $payloadRoot 'lib/m2.py') -Text 'synthetic-module-2'

    $groups = @(
      [pscustomobject]@{
        id = 'voices'; dest = 'voices'; verification = 'sha256'; status = 'staged'
        source_root = $voicesRoot; file_count = 2; bytes = 0
        files = @($voiceRecords); entries = @(); sampled = @()
      },
      [pscustomobject]@{
        id = 'template_fusion_assets'; dest = 'data/template_fusion'; verification = 'count'; status = 'referenced'
        source_root = (Split-Path -Parent $fusionRoot); file_count = 2; bytes = 0
        files = @(); entries = @([pscustomobject]@{
          rel = 'mode1'; glob = '*.png'; expected_count = 2; file_count = 2
          source_root = $fusionRoot; dest_rel = 'data/template_fusion/mode1'
        }); sampled = @()
      },
      [pscustomobject]@{
        id = 'payload'; dest = 'payload'; verification = 'filecount'; status = 'referenced'
        source_root = (Split-Path -Parent $payloadRoot); file_count = 3; bytes = 0
        files = @(); entries = @([pscustomobject]@{
          rel = 'venv'; source_root = $payloadRoot; dest_rel = 'payload/venv'; file_count = 3; missing = $false
        }); sampled = @([pscustomobject]@{
          path = 'venv/pyvenv.cfg'; sha256 = (Get-ComponentSha256 -Path (Join-Path $payloadRoot 'pyvenv.cfg'))
        })
      }
    )
    Write-ComponentManifest -Output $resourcePart -Manifest (New-ComponentManifest -Component 'resource_center' -Channel $Channel `
      -SourceCommit $SourceCommit -PartRoot $resourcePart -PartDir 'resource-center' `
      -ArtifactPaths @('resource-center/voices/manifest.json', 'resource-center/voices/a.wav') `
      -Extra ([pscustomobject]@{
        manifest_path = (Join-Path $script:RepoRoot 'src/resource_center/manifest.json')
        staged_file_count = 2
        groups = @($groups)
      })) | Out-Null
  }

  # --- dev server (receipted, never packaged) --------------------------------
  $devServerPart = ''
  if ($owned -ccontains 'dev_server') {
    $devServerPart = Join-Path $root 'dev-server-part'
    $billing = Join-Path $devServerPart 'dev-server/billing-devlocal.exe'
    Write-TestFile -Path $billing -Text 'synthetic-billing-devlocal'
    Write-ComponentManifest -Output $devServerPart -Manifest (New-ComponentManifest -Component 'dev_server' -Channel 'dev' `
      -SourceCommit $SourceCommit -PartRoot $devServerPart -PartDir 'dev-server' `
      -ArtifactPaths @('dev-server/billing-devlocal.exe') `
      -Extra ([pscustomobject]@{
        in_package = $false
        include_tools = $true
        binaries = @([pscustomobject]@{
          binary = 'billing-devlocal.exe'; package = './cmd/devlocal'
          sha256 = (Get-ComponentSha256 -Path $billing); bytes = (Get-Item -LiteralPath $billing).Length
        })
      })) | Out-Null
  }

  return [pscustomobject]@{
    Root = $root
    Channel = $Channel
    Version = $Version
    Build = $Build
    Owned = $owned
    Definition = $definition
    ReleaseDir = Join-Path $root 'release'
    AssemblyManifest = Join-Path $root "assembly-manifest-$Channel.json"
    UiPart = $uiPart
    EnginePart = $enginePart
    ResourceCenterPart = $resourcePart
    DevServerPart = $devServerPart
    AppSoSha256 = $appSoSha256
    EngineSha256 = $engineSha256
    SourceCommit = $SourceCommit
  }
}

function Invoke-AssemblyFixture {
  param([Parameter(Mandatory = $true)]$Fixture, [hashtable]$Override = @{})
  $arguments = @{
    Channel = $Fixture.Channel
    ReleaseDir = $Fixture.ReleaseDir
    UiPart = $Fixture.UiPart
    EnginePart = $Fixture.EnginePart
    Version = $Fixture.Version
    Build = $Fixture.Build
    AssemblyManifest = $Fixture.AssemblyManifest
  }
  foreach ($name in @('ResourceCenterPart', 'DevServerPart')) {
    if (-not [string]::IsNullOrEmpty([string]$Fixture.$name)) { $arguments[$name] = $Fixture.$name }
  }
  foreach ($key in @($Override.Keys)) { $arguments[$key] = $Override[$key] }
  return @(& $script:AssembleScript @arguments)
}

function Read-AssemblyManifest {
  param([Parameter(Mandatory = $true)]$Fixture)
  return ([IO.File]::ReadAllText($Fixture.AssemblyManifest, [Text.Encoding]::UTF8) | ConvertFrom-Json)
}

# Corrupts a written part manifest in place. It goes through the raw writer rather
# than Write-ComponentManifest on purpose: that function asserts first, and the
# whole point here is to produce a manifest the writer would have refused.
function Update-PartManifest {
  param(
    [Parameter(Mandatory = $true)][string]$Part,
    [Parameter(Mandatory = $true)][scriptblock]$Mutate
  )
  $path = Get-ComponentManifestPath -Output $Part
  $manifest = [IO.File]::ReadAllText($path, [Text.Encoding]::UTF8) | ConvertFrom-Json
  & $Mutate $manifest
  Write-Utf8NoBomText -Path $path -Text (ConvertTo-Json -InputObject $manifest -Depth 30)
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
      Write-TestFile -Path (Join-Path $definition.ReleaseDir 'engine.exe') -Text "fresh-engine-$channel"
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
  Remove-Item -LiteralPath (Join-Path $dev.ReleaseDir 'engine.exe')
  Assert-Throws { Assert-GroupFixture -Fixture $fixture } 'Missing required artifact'
}

Invoke-Test 'legacy V2 engine is rejected' {
  $fixture = New-GroupFixture
  $dev = $fixture.Receipts[1].Definition
  Write-TestFile -Path (Join-Path $dev.ReleaseDir 'engine-v2.exe') -Text 'stale-engine-v2'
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

Invoke-Test 'no installer packages a sidecar tree' {
  foreach ($name in @('user_client', 'dev_client', 'admin_client')) {
    $text = [IO.File]::ReadAllText((Join-Path $PSScriptRoot "$name/setup.iss"))
    Assert-True (-not $text.Contains('DestDir: "{app}\sidecar"')) "$name setup.iss still installs a sidecar tree."
    Assert-True (-not $text.Contains('{#MyReleaseDir}\sidecar')) "$name setup.iss still sources a sidecar payload."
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
  $packaging = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'installer/components/installer_packaging.ps1'))
  Assert-True ($setup.Contains('#define MyAppName "挂载生成器(用户版)"')) 'User installer display name drifted.'
  Assert-True ($setup.Contains('AppId={{C3A91E64-72B5-4E6F-9E43-9D0E0C62A8F1}')) 'V3 AppId drifted.'
  Assert-True (-not $setup.Contains('AppId={{B7E2A1C4-3F5D-4E8A-9C6B-2D1F0A8E7B3C}')) 'V3 reuses the V2 AppId.'
  Assert-True ($setup.Contains('DefaultDirName={localappdata}\Programs\FengshenSlicerV3')) 'V3 install directory is not independent.'
  Assert-True ($setup.Contains('v3-data\*')) 'Installer can include V3 runtime data.'
  Assert-True ($setup.Contains('Type: files; Name: "{app}\v3-data\app.lock"')) 'Uninstall lock cleanup escaped the V3 data root.'
  Assert-True ($packaging.Contains("'v3-data'")) 'Packaging cleanup omits V3 runtime data.'
  Assert-True ($make.Contains('components\build_installer.ps1')) 'User packaging stopped delegating to the shared installer script.'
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
  $partsRoot = New-FixtureRoot
  $definitions = @(Get-ChannelDefinitions -Root $script:RepoRoot -WorkRoot $workRoot -PartsRoot $partsRoot -Version $truth.Version -Build $truth.Build)
  foreach ($channel in @('user', 'dev')) {
    $definition = @($definitions | Where-Object { $_.Channel -ceq $channel })[0]
    Assert-Equal (Join-Path $script:RepoRoot "src/${channel}_client/frontend") $definition.FrontendDir "$channel unified frontend."
    Assert-Equal (Join-Path $script:RepoRoot 'src/engine') $definition.BackendDir "$channel unified backend."
    Assert-True $definition.IncludeEngine "$channel must include the unified engine."
    Assert-True (-not ($definition.PSObject.Properties.Name -contains 'IncludeV2')) "$channel must not define a second track."
  }
  $admin = @($definitions | Where-Object { $_.Channel -ceq 'admin' })[0]
  Assert-Equal (Join-Path $script:RepoRoot 'src/engine') $admin.BackendDir 'Admin backend must use the unified engine.'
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

Invoke-Test 'every installer PowerShell script parses and carries a BOM when non-ASCII' {
  $components = @(Get-ChildItem -LiteralPath $script:ComponentsRoot -Filter '*.ps1' -File -Force)
  Assert-Equal 10 $components.Count 'Component script count.'
  foreach ($name in (@($script:ComponentBuildScripts.Values) + @('assemble_channel.ps1', 'build_installer.ps1', 'component_matrix.ps1', 'component_manifest.ps1', 'component_flavor.ps1', 'installer_packaging.ps1'))) {
    Assert-True (Test-Path -LiteralPath (Join-Path $script:ComponentsRoot $name) -PathType Leaf) "Missing component script: $name"
  }

  # A side-effect baseline: parsing must not touch the tree it reads.
  $watched = @(Get-ChildItem -LiteralPath $script:ComponentsRoot -File -Recurse -Force)
  $before = @($watched | ForEach-Object { $_.FullName + '|' + $_.Length + '|' + $_.LastWriteTimeUtc.Ticks })

  $scripts = @(Get-ChildItem -LiteralPath $PSScriptRoot -Filter '*.ps1' -File -Recurse -Force)
  Assert-True ($scripts.Count -ge 22) "Expected at least 22 installer scripts, found $($scripts.Count)."
  foreach ($item in $scripts) {
    $bytes = [IO.File]::ReadAllBytes($item.FullName)
    $nonAscii = $false
    foreach ($byte in $bytes) { if ($byte -ge 128) { $nonAscii = $true; break } }
    if ($nonAscii) {
      $hasBom = ($bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191)
      Assert-True $hasBom "Script holds non-ASCII text but no UTF-8 BOM: $($item.FullName)"
    }
    Get-ScriptAst -Path $item.FullName | Out-Null
  }

  $after = @($watched | ForEach-Object { $_.FullName + '|' + $_.Length + '|' + $_.LastWriteTimeUtc.Ticks })
  Assert-Equal ($before -join ';') ($after -join ';') 'Parsing the installer scripts changed the tree.'
}

Invoke-Test 'component matrix matches the design table for all three channels' {
  $design = [ordered]@{
    user = 'ui,engine,resource_center'
    dev = 'ui,engine,resource_center,dev_server'
    admin = 'ui,engine'
  }
  Assert-Equal 'user,dev,admin' ((Get-ComponentMatrixChannels) -join ',') 'Channel list.'
  Assert-Equal 'ui,engine,resource_center,dev_server' ((Get-ComponentMatrixComponents) -join ',') 'Component list.'

  foreach ($channel in @($design.Keys)) {
    Assert-Equal $design[$channel] ((Get-ChannelComponents -Channel $channel) -join ',') "Components owned by $channel."
    Assert-Equal ($design[$channel] -replace ',dev_server', '') ((Get-ChannelPackagedComponents -Channel $channel) -join ',') "Components packaged by $channel."
  }
  Assert-True ((Get-ChannelComponents -Channel 'admin') -cnotcontains 'resource_center') 'admin must not own resource_center.'
  Assert-True ((Get-ChannelComponents -Channel 'admin') -cnotcontains 'dev_server') 'admin must not own dev_server.'
  Assert-True ((Get-ChannelComponents -Channel 'user') -cnotcontains 'dev_server') 'user must not own dev_server.'
  Assert-Throws { Get-ChannelComponents -Channel 'staging' } 'Unknown channel'
  Assert-Throws { Assert-ChannelSupportsComponents -Channel 'admin' -Components @('resource_center') } 'does not support component(s)'
  Assert-Throws { Assert-ChannelSupportsComponents -Channel 'user' -Components @('dev_server') } 'does not support component(s)'

  $matrix = @(Get-ComponentMatrix -Root $script:RepoRoot)
  Assert-Equal 3 $matrix.Count 'Matrix entry count.'
  foreach ($definition in $matrix) {
    $channel = [string]$definition.Channel
    Assert-Equal $design[$channel] (@($definition.Components) -join ',') "Matrix components for $channel."
    Assert-True (Test-Path -LiteralPath $definition.SetupPath -PathType Leaf) "Missing setup.iss for $channel."
    Assert-True (Test-Path -LiteralPath $definition.MakeScript -PathType Leaf) "Missing make.ps1 for $channel."
    Assert-True (Test-Path -LiteralPath $definition.FrontendDir -PathType Container) "Missing frontend directory for $channel."
    Assert-True (Test-Path -LiteralPath $definition.BackendDir -PathType Container) "Missing backend directory for $channel."
  }

  $admin = Get-ChannelDefinition -Root $script:RepoRoot -Channel 'admin'
  Assert-Equal 'fengshen_card_admin.exe' $admin.DeployedUiName 'admin deployed UI name.'
  Assert-Equal 'False' ([string]$admin.RequiresVolumes) 'admin needs no installer volumes.'
  Assert-Equal 'True' ([string](Get-ChannelDefinition -Root $script:RepoRoot -Channel 'dev').InternalFlavor) 'dev is the internal flavor.'
  Assert-Equal 'False' ([string](Get-ChannelDefinition -Root $script:RepoRoot -Channel 'user').InternalFlavor) 'user is not the internal flavor.'
  Assert-Throws { Get-ChannelDefinition -Root $script:RepoRoot -Channel 'staging' } 'Expected exactly one matrix entry'
  Assert-Throws { Get-ChannelComponents -Channel 'staging' } 'Unknown channel'
}

Invoke-Test 'every component build script declares a schema-valid manifest identity' {
  foreach ($component in @($script:ComponentBuildScripts.Keys)) {
    $path = Join-Path $script:ComponentsRoot $script:ComponentBuildScripts[$component]
    $arguments = Get-ManifestCallArguments -Path $path
    Assert-Equal $component (Get-ManifestArgumentLiteral -Arguments $arguments -Name 'Component') "Manifest component of $component."
    Assert-Equal $script:ComponentPartDirs[$component] (Get-ManifestArgumentLiteral -Arguments $arguments -Name 'PartDir') "Manifest part_dir of $component."
    Assert-Equal $script:ComponentManifestChannelArguments[$component] (Get-ManifestArgumentLiteral -Arguments $arguments -Name 'Channel') "Manifest channel of $component."
    Assert-Equal '$outputRoot' (Get-ManifestArgumentLiteral -Arguments $arguments -Name 'PartRoot') "Manifest part root of $component."
    Assert-Equal '$sourceCommit' (Get-ManifestArgumentLiteral -Arguments $arguments -Name 'SourceCommit') "Manifest source commit of $component."
    Assert-True $arguments.Contains('ArtifactPaths') "$component declares no artifacts."
    Assert-True $arguments.Contains('Extra') "$component declares no extra section."

    if ($script:ComponentManifestChannelArguments[$component] -ceq '$Channel') {
      $allowed = @(Get-ScriptValidateSet -Path $path -ParameterName 'Channel')
      $expectedChannels = @('user', 'dev', 'admin')
      if ($component -ceq 'resource_center') { $expectedChannels = @('user', 'dev') }
      Assert-Equal ($expectedChannels -join ',') ($allowed -join ',') "-Channel ValidateSet of $component."
    }

    # The manifest the script would write is validated by running the real writer
    # with the identity the syntax tree declares.
    $part = New-FixtureRoot
    $payload = Join-Path $part ($script:ComponentPartDirs[$component] + '/payload.bin')
    Write-TestFile -Path $payload -Text "synthetic-$component"
    $channel = if ($script:ComponentManifestChannelArguments[$component] -ceq '$Channel') { 'user' } else { $script:ComponentManifestChannelArguments[$component] }
    if ($component -ceq 'resource_center') { $channel = 'dev' }
    $relative = ($script:ComponentPartDirs[$component] + '/payload.bin')
    $manifest = New-ComponentManifest -Component $component -Channel $channel -Version '3.0.0' -Build 1 `
      -SourceCommit $script:TestCommit -PartRoot $part -PartDir $script:ComponentPartDirs[$component] `
      -ArtifactPaths @($relative) -Extra ([pscustomobject]@{ probe = $component })
    Write-ComponentManifest -Output $part -Manifest $manifest | Out-Null
    $reread = Read-ComponentManifest -Path (Get-ComponentManifestPath -Output $part)
    Assert-Equal $component ([string]$reread.component) "Round-tripped component of $component."
    Assert-Equal $script:ComponentPartDirs[$component] ([string]$reread.part_dir) "Round-tripped part_dir of $component."
    Assert-Equal $relative ([string]$reread.artifacts[0].path) "Round-tripped artifact path of $component."
    Assert-Equal (Get-ComponentSha256 -Path $payload) ([string]$reread.artifacts[0].sha256) "Round-tripped artifact digest of $component."
    Assert-ComponentManifestArtifacts -Manifest $reread -BaseRoot $part
  }
}

Invoke-Test 'component manifest schema rejects malformed records' {
  $root = New-FixtureRoot
  Write-TestFile -Path (Join-Path $root 'engine/engine.exe') -Text 'synthetic-engine'
  $good = New-ComponentManifest -Component 'engine' -Channel 'user' -Version '3.0.0' -Build 1 `
    -SourceCommit $script:TestCommit -PartRoot $root -PartDir 'engine' `
    -ArtifactPaths @('engine/engine.exe') -Extra ([pscustomobject]@{ engine_sha256 = 'x' })
  Assert-ComponentManifest -Manifest $good

  $cases = @(
    @{ Name = 'schema'; Message = 'unsupported schema'; Mutate = { param($manifest) $manifest.schema = 2 } },
    @{ Name = 'channel'; Message = 'unknown channel'; Mutate = { param($manifest) $manifest.channel = 'staging' } },
    @{ Name = 'component'; Message = 'unknown component'; Mutate = { param($manifest) $manifest.component = 'backend' } },
    @{ Name = 'rooted artifact'; Message = 'must be relative'; Mutate = { param($manifest) $manifest.artifacts[0].path = 'C:\absolute\engine.exe' } },
    @{ Name = 'artifact digest'; Message = '64 lowercase hex'; Mutate = { param($manifest) $manifest.artifacts[0].sha256 = 'nothex' } },
    @{ Name = 'short digest'; Message = '64 lowercase hex'; Mutate = { param($manifest) $manifest.artifacts[0].sha256 = 'abc' } },
    @{ Name = 'source commit'; Message = '40 lowercase hex'; Mutate = { param($manifest) $manifest.source_commit = 'abc123' } }
  )
  foreach ($case in $cases) {
    $clone = ($good | ConvertTo-Json -Depth 30) | ConvertFrom-Json
    & $case.Mutate $clone
    Assert-Throws { Assert-ComponentManifest -Manifest $clone } $case.Message
    Assert-Throws { Write-ComponentManifest -Output $root -Manifest $clone } $case.Message
  }

  $noPartDir = ($good | ConvertTo-Json -Depth 30) | ConvertFrom-Json
  $noPartDir.PSObject.Properties.Remove('part_dir')
  Assert-Throws { Assert-ComponentManifest -Manifest $noPartDir } "is missing 'part_dir'"

  $broken = New-FixtureRoot
  Write-TestFile -Path (Join-Path $broken 'component-manifest.json') -Text '{ not json'
  Assert-Throws { Read-ComponentManifest -Path (Join-Path $broken 'component-manifest.json') } 'not valid JSON'
  Assert-Throws { Read-ComponentManifest -Path (Join-Path $broken 'absent.json') } 'Missing component manifest'

  # A digest that is well formed but wrong is caught by the re-hash, not the schema.
  $tampered = ($good | ConvertTo-Json -Depth 30) | ConvertFrom-Json
  $tampered.artifacts[0].sha256 = 'b'.PadLeft(64, 'b')
  Assert-ComponentManifest -Manifest $tampered
  Assert-Throws { Assert-ComponentManifestArtifacts -Manifest $tampered -BaseRoot $root } 'digest mismatch'
  Assert-Throws { Assert-ComponentSourceCommit -Manifest $tampered -Expected ('b'.PadLeft(40, 'b')) } 'Rebuild it'
  Assert-Equal $script:TestCommit (Assert-ComponentSourceCommit -Manifest $tampered -Expected $script:TestCommit) 'Matching commit is accepted.'

  # Assert-Sha256Hex tests with -notmatch, which is case-insensitive, so an
  # uppercase digest clears the schema and is caught by the case-sensitive
  # re-hash comparison instead. Both halves are pinned: a future switch to
  # -cnotmatch would move the failure earlier and this test would say so.
  $uppercase = ($good | ConvertTo-Json -Depth 30) | ConvertFrom-Json
  $uppercase.artifacts[0].sha256 = 'A'.PadLeft(64, 'A')
  Assert-ComponentManifest -Manifest $uppercase
  Assert-Throws { Assert-ComponentManifestArtifacts -Manifest $uppercase -BaseRoot $root } 'digest mismatch'
}

Invoke-Test 'component scripts keep the parameter contract the orchestrator binds to' {
  $expected = [ordered]@{
    'build_ui.ps1' = @{
      Names = 'Channel,Version,Build,Output,Clean,RequireFresh'
      Mandatory = 'Channel,Version,Build,Output'
    }
    'build_engine.ps1' = @{
      Names = 'Channel,Output,RequireFresh'
      Mandatory = 'Channel,Output'
    }
    'build_resource_center.ps1' = @{
      Names = 'Channel,Output,FusionResourceDir'
      Mandatory = 'Channel,Output'
    }
    'build_dev_server.ps1' = @{
      Names = 'Output,IncludeTools,RequireFresh'
      Mandatory = 'Output'
    }
    'assemble_channel.ps1' = @{
      Names = 'Channel,ReleaseDir,UiPart,EnginePart,ResourceCenterPart,DevServerPart,Version,Build,AssemblyManifest'
      Mandatory = 'Channel,ReleaseDir,UiPart,EnginePart'
    }
    'build_installer.ps1' = @{
      Names = 'Channel,ReleaseDir,OutputDir,ResourceCenterPart,Version,Build'
      Mandatory = 'Channel'
    }
  }
  foreach ($name in @($expected.Keys)) {
    $contract = Get-ScriptParameterContract -Path (Join-Path $script:ComponentsRoot $name)
    Assert-Equal $expected[$name].Names (@($contract.Names) -join ',') "Parameters of $name."
    Assert-Equal $expected[$name].Mandatory (@($contract.Mandatory) -join ',') "Mandatory parameters of $name."
  }

  $bindings = Get-MakeAllStageBindings
  foreach ($name in @($expected.Keys)) {
    Assert-True $bindings.Contains($name) "make_all.ps1 no longer invokes $name."
    $bound = @($bindings[$name])
    $contract = Get-ScriptParameterContract -Path (Join-Path $script:ComponentsRoot $name)
    foreach ($key in $bound) {
      Assert-True (@($contract.Names) -ccontains $key) "make_all.ps1 binds -$key but $name has no such parameter."
    }
    foreach ($mandatory in @($contract.Mandatory)) {
      Assert-True ($bound -ccontains $mandatory) "$name requires -$mandatory but make_all.ps1 never binds it."
    }
  }

  # A reused part still has to come from this HEAD, so the skip switch cannot be
  # widened past the five known components.
  Assert-Equal 'ui,engine,resource_center,dev_server' ((Get-ScriptValidateSet -Path $script:MakeAllScript -ParameterName 'SkipComponents') -join ',') 'SkipComponents ValidateSet.'
}

Invoke-Test 'component output is kept outside the repository before any build work' {
  Assert-Throws { Assert-ComponentOutputOutsideRepo -Root $script:RepoRoot -Output (Join-Path $script:RepoRoot 'installer\user_client\output') } 'outside the repository'
  Assert-Throws { Assert-ComponentOutputOutsideRepo -Root $script:RepoRoot -Output $script:RepoRoot } 'outside the repository'
  Assert-Throws { Assert-ComponentOutputOutsideRepo -Root $script:RepoRoot -Output (Join-Path $script:RepoRoot 'src') } 'outside the repository'
  Assert-Throws { New-ComponentOutput -Root $script:RepoRoot -Output (Join-Path $script:RepoRoot 'release\user_client') } 'outside the repository'
  $existing = New-FixtureRoot
  Assert-Equal ([IO.Path]::GetFullPath($existing)) (Assert-ComponentOutputOutsideRepo -Root $script:RepoRoot -Output $existing) 'Output outside the repository is accepted.'
  $outside = Join-Path (New-FixtureRoot) 'part-output'
  Assert-Equal ([IO.Path]::GetFullPath($outside)) (New-ComponentOutput -Root $script:RepoRoot -Output $outside) 'A fresh output directory is created.'
  Assert-Throws { New-ComponentOutput -Root $script:RepoRoot -Output $outside } 'fresh component output directory'

  foreach ($name in @($script:ComponentBuildScripts.Values)) {
    $path = Join-Path $script:ComponentsRoot $name
    $guard = @(Get-CommandLineNumbers -Path $path -Names @('New-ComponentOutput', 'Assert-ComponentOutputOutsideRepo'))
    Assert-True ($guard.Count -gt 0) "$name never guards -Output."
    $native = @(Get-CommandLineNumbers -Path $path -Names @('Invoke-NativeComponent'))
    if ($native.Count -gt 0) {
      Assert-True ($guard[0] -lt $native[0]) "$name reaches a native build on line $($native[0]) before guarding -Output on line $($guard[0])."
    }
  }
}

Invoke-Test 'assembly reads only the extra keys the matching build script writes' {
  foreach ($component in @($script:AssemblyPartVariables.Keys)) {
    $variable = [string]$script:AssemblyPartVariables[$component]
    $reads = @(Get-AssemblyExtraReads -Variable $variable)
    Assert-True ($reads.Count -gt 0) "assemble_channel.ps1 reads no extra key from `$$variable."
    $writes = @(Get-ScriptHashtableKeys -Path (Join-Path $script:ComponentsRoot $script:ComponentBuildScripts[$component]))
    foreach ($key in $reads) {
      Assert-True ($writes -ccontains $key) "$component never writes extra.$key that assembly reads."
    }
  }
  Assert-Equal 'app_so_sha256,deployed_ui_name,file_version,fusion_png_count' ((Get-AssemblyExtraReads -Variable 'ui') -join ',') 'UI extra contract.'
  Assert-Equal 'engine_sha256,internal_flavor' ((Get-AssemblyExtraReads -Variable 'engine') -join ',') 'Engine extra contract.'
    Assert-Equal 'groups' ((Get-AssemblyExtraReads -Variable 'resource') -join ',') 'Resource-center extra contract.'
  Assert-Equal 'binaries,in_package' ((Get-AssemblyExtraReads -Variable 'devServer') -join ',') 'Dev-server extra contract.'
}

Invoke-Test 'a component a channel does not own is rejected before assembly copies anything' {
  $head = Get-ComponentSourceCommit -Root $script:RepoRoot
  $admin = New-AssemblyFixture -Channel 'admin' -SourceCommit $head
  $dev = New-AssemblyFixture -Channel 'dev' -SourceCommit $head

  Assert-Throws {
    Invoke-AssemblyFixture -Fixture $admin -Override @{ ResourceCenterPart = (Join-Path $admin.Root 'stray-resource-part') }
  } 'does not own component(s)'
  Assert-Throws {
    Invoke-AssemblyFixture -Fixture $admin -Override @{ DevServerPart = $dev.DevServerPart }
  } 'does not own component(s)'
  foreach ($rejected in @($admin, $dev)) {
    Assert-True (-not (Test-Path -LiteralPath $rejected.ReleaseDir)) 'A rejected assembly must not create the release directory.'
    Assert-True (-not (Test-Path -LiteralPath $rejected.AssemblyManifest)) 'A rejected assembly must not write a receipt.'
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $rejected.Root "assembly-failure-$($rejected.Channel).json"))) 'An ownership rejection happens before the failure record is armed.'
  }

  Assert-Throws { Invoke-AssemblyFixture -Fixture $dev -Override @{ DevServerPart = '' } } 'is missing component part(s)'
  Assert-Throws { Invoke-AssemblyFixture -Fixture $admin -Override @{ EnginePart = $admin.UiPart } } "expected 'engine'"
}

Invoke-Test 'assembly rejects a missing manifest, a tampered digest and a dirty release directory' {
  $head = Get-ComponentSourceCommit -Root $script:RepoRoot

  $missing = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Remove-Item -LiteralPath (Get-ComponentManifestPath -Output $missing.EnginePart)
  Assert-Throws { Invoke-AssemblyFixture -Fixture $missing } 'Missing component manifest'
  Assert-True (Test-Path -LiteralPath (Join-Path $missing.Root 'assembly-failure-user.json')) 'A rejected assembly must leave a failure record beside the release directory.'
  Assert-True (-not (Test-Path -LiteralPath $missing.AssemblyManifest)) 'A rejected assembly must not write a receipt.'

  $tamperedFile = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  [IO.File]::AppendAllText((Join-Path $tamperedFile.UiPart 'ui/data/app.so'), 'tampered')
  Assert-Throws { Invoke-AssemblyFixture -Fixture $tamperedFile } 'digest mismatch'

  $tamperedManifest = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $tamperedManifest.UiPart -Mutate { param($manifest) $manifest.artifacts[0].sha256 = 'b'.PadLeft(64, 'b') }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $tamperedManifest } 'digest mismatch'

  $shortened = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $shortened.EnginePart -Mutate { param($manifest) $manifest.artifacts[0].bytes = 1 }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $shortened } 'size mismatch'

  $dirty = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Write-TestFile -Path (Join-Path $dirty.ReleaseDir 'stale.txt') -Text 'stale evidence'
  Assert-Throws { Invoke-AssemblyFixture -Fixture $dirty } 'must be empty before assembly'

  $staleCommit = New-AssemblyFixture -Channel 'user' -SourceCommit ('b'.PadLeft(40, 'b'))
  Assert-Throws { Invoke-AssemblyFixture -Fixture $staleCommit } 'Rebuild it'

  $versionDrift = New-AssemblyFixture -Channel 'admin' -SourceCommit $head
  Assert-Throws { Invoke-AssemblyFixture -Fixture $versionDrift -Override @{ Version = '3.9.9' } } 'does not match the requested'
  Assert-Throws { Invoke-AssemblyFixture -Fixture $versionDrift -Override @{ Build = 7 } } 'does not match the requested'

  $insideReceipt = New-AssemblyFixture -Channel 'admin' -SourceCommit $head
  Assert-Throws {
    Invoke-AssemblyFixture -Fixture $insideReceipt -Override @{ AssemblyManifest = (Join-Path $insideReceipt.ReleaseDir 'assembly-manifest-admin.json') }
  } 'must live outside the release directory'
}

Invoke-Test 'assembly reconciles the fusion and sidecar counts before and after copying' {
  $head = Get-ComponentSourceCommit -Root $script:RepoRoot

  $fusionShort = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $fusionShort.ResourceCenterPart -Mutate { param($manifest) $manifest.extra.groups[1].entries[0].expected_count = 3 }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $fusionShort } 'expected 3'

  $sidecarShort = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $sidecarShort.ResourceCenterPart -Mutate { param($manifest) $manifest.extra.groups[2].entries[0].file_count = 5 }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $sidecarShort } 'declared 5 file(s) but 3 were placed'

  $twice = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $twice.UiPart -Mutate { param($manifest) $manifest.extra.fusion_png_count = 2 }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $twice } 'supplied twice'

  $none = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $none.ResourceCenterPart -Mutate { param($manifest) $manifest.extra.groups[1].entries = @() }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $none } 'Template fusion is missing'

  $untrusted = New-AssemblyFixture -Channel 'user' -SourceCommit $head
  Update-PartManifest -Part $untrusted.ResourceCenterPart -Mutate { param($manifest) $manifest.extra.groups[2].sampled[0].sha256 = 'c'.PadLeft(64, 'c') }
  Assert-Throws { Invoke-AssemblyFixture -Fixture $untrusted } 'sample digest mismatch'

  # A rejected reconciliation must not leave a half-staged release behind as
  # evidence: the guard on the next run is that the directory is empty.
  foreach ($fixture in @($fusionShort, $sidecarShort, $untrusted)) {
    Assert-True (Test-Path -LiteralPath (Join-Path $fixture.Root "assembly-failure-$($fixture.Channel).json")) "No failure record for $($fixture.Channel)."
    Assert-True (-not (Test-Path -LiteralPath $fixture.AssemblyManifest)) 'A rejected assembly must not write a receipt.'
  }
}

Invoke-Test 'assembly composes the expected release layout and writes its receipt beside it' {
  $head = Get-ComponentSourceCommit -Root $script:RepoRoot
  $expected = [ordered]@{
    user = @{
      Files = 11; Components = 3
      Owned = 'ui,engine,resource_center'
      Packaged = 'ui,engine,resource_center'
      Fusion = '2'; FusionSource = 'resource_center'; Ui = 'fengshen-slicer-ui.exe'; Internal = 'False'
    }
    dev = @{
      Files = 11; Components = 4
      Owned = 'ui,engine,resource_center,dev_server'
      Packaged = 'ui,engine,resource_center'
      Fusion = '2'; FusionSource = 'resource_center'; Ui = 'fengshen-slicer-ui.exe'; Internal = 'True'
    }
    admin = @{
      Files = 4; Components = 2
      Owned = 'ui,engine'
      Packaged = 'ui,engine'
      Fusion = '0'; FusionSource = 'none'; Ui = 'fengshen_card_admin.exe'; Internal = 'False'
    }
  }

  foreach ($channel in @($expected.Keys)) {
    $want = $expected[$channel]
    $fixture = New-AssemblyFixture -Channel $channel -SourceCommit $head
    $output = Invoke-AssemblyFixture -Fixture $fixture
    Assert-Equal 'ASSEMBLE_CHANNEL_OK' ([string]$output[-1]) "Sentinel for $channel."

    $files = @(Get-ChildItem -LiteralPath $fixture.ReleaseDir -Recurse -File -Force | ForEach-Object {
        $_.FullName.Substring($fixture.ReleaseDir.Length).TrimStart('\', '/').Replace('\', '/')
      } | Sort-Object)
    Assert-Equal ([string]$want.Files) ([string]$files.Count) "Release file count for $channel."

    $always = @($want.Ui, 'flutter_windows.dll', 'data/app.so', 'engine.exe')
    if ($channel -cne 'admin') {
      $always += @('voices/manifest.json', 'voices/a.wav', 'data/template_fusion/mode1/t1.png',
        'data/template_fusion/mode1/t2.png', 'payload/venv/pyvenv.cfg', 'payload/venv/lib/m1.py', 'payload/venv/lib/m2.py')
    }
    Assert-Equal (@($always | Sort-Object) -join ',') ($files -join ',') "Release layout for $channel."
    Assert-Equal $fixture.AppSoSha256 (Get-ComponentSha256 -Path (Join-Path $fixture.ReleaseDir 'data/app.so')) "Deployed app.so digest for $channel."
    Assert-Equal $fixture.EngineSha256 (Get-ComponentSha256 -Path (Join-Path $fixture.ReleaseDir 'engine.exe')) "Deployed engine digest for $channel."

    Assert-True (Test-Path -LiteralPath $fixture.AssemblyManifest -PathType Leaf) "Missing receipt for $channel."
    Assert-True (-not $fixture.AssemblyManifest.StartsWith($fixture.ReleaseDir, [StringComparison]::OrdinalIgnoreCase)) 'The receipt must live beside the release directory, not inside it.'
    $receipt = Read-AssemblyManifest -Fixture $fixture
    Assert-Equal '1' ([string]$receipt.schema) "Receipt schema for $channel."
    Assert-Equal 'assembly-manifest' ([string]$receipt.kind) "Receipt kind for $channel."
    Assert-Equal $channel ([string]$receipt.channel) "Receipt channel."
    Assert-Equal '3.0.0' ([string]$receipt.version) "Receipt version for $channel."
    Assert-Equal '1' ([string]$receipt.build) "Receipt build for $channel."
    Assert-Equal $head ([string]$receipt.source_commit) "Receipt source commit for $channel."
    Assert-Equal ([string]$want.Files) ([string]$receipt.release_file_count) "Receipt file count for $channel."
    Assert-Equal (@($want.Owned -split ',') -join ',') (@($receipt.owned_components) -join ',') "Owned components for $channel."
    Assert-Equal (@($want.Packaged -split ',') -join ',') (@($receipt.packaged_components) -join ',') "Packaged components for $channel."
    Assert-Equal $want.Fusion ([string]$receipt.fusion_png_count) "Fusion PNG count for $channel."
    Assert-Equal $want.FusionSource ([string]$receipt.fusion_source) "Fusion source for $channel."
    Assert-Equal ([string]$want.Components) ([string]@($receipt.components).Count) "Receipt component count for $channel."

    $uiRecord = @($receipt.components | Where-Object { $_.component -ceq 'ui' })[0]
    $engineRecord = @($receipt.components | Where-Object { $_.component -ceq 'engine' })[0]
    Assert-Equal $fixture.AppSoSha256 ([string]$uiRecord.app_so_sha256) "Receipt app.so digest for $channel."
    Assert-Equal '3.0.0+1' ([string]$uiRecord.file_version) "Receipt file version for $channel."
    Assert-Equal $want.Internal ([string]$engineRecord.internal_flavor) "Receipt engine flavor for $channel."

    if ($channel -ceq 'dev') {
      $serverRecord = @($receipt.components | Where-Object { $_.component -ceq 'dev_server' })[0]
      Assert-Equal 'False' ([string]$serverRecord.in_package) 'The dev server is receipted, never packaged.'
      Assert-Equal 'billing-devlocal.exe' ([string]@($serverRecord.binaries)[0].binary) 'Dev-server receipt names its binary.'
      Assert-True (-not (Test-Path -LiteralPath (Join-Path $fixture.ReleaseDir 'dev-server'))) 'The dev server must not enter the release layout.'
    } else {
      Assert-Equal 0 (@($receipt.components | Where-Object { $_.component -ceq 'dev_server' }).Count) "$channel must not receipt a dev server."
    }
  }
}

Invoke-Test 'the resource-center migration left no dead build-time reference' {
  Assert-True (-not (Test-Path -LiteralPath (Join-Path $script:RepoRoot 'resources'))) 'The pre-migration resources/ directory must be gone.'

  $manifestPath = Join-Path $script:RepoRoot 'src/resource_center/manifest.json'
  Assert-True (Test-Path -LiteralPath $manifestPath -PathType Leaf) 'Missing the resource-center manifest.'
  $manifest = [IO.File]::ReadAllText($manifestPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
  Assert-Equal '1' ([string]$manifest.schema) 'Resource-center manifest schema.'
  Assert-Equal 'assets' ([string]$manifest.root) 'Resource-center manifest root.'
  $shared = Get-SharedComponentRoots -Root $script:RepoRoot
  Assert-Equal ([IO.Path]::GetFullPath((Join-Path $script:RepoRoot 'src/resource_center'))) ([IO.Path]::GetFullPath($shared.ResourceCenter)) 'Shared resource-center root.'

  $repoPrefix = [IO.Path]::GetFullPath($script:RepoRoot) + [IO.Path]::DirectorySeparatorChar
  $ids = @()
  foreach ($group in @($manifest.groups)) {
    $id = [string]$group.id
    $ids += $id
    Assert-True (@('sha256', 'count', 'filecount') -ccontains [string]$group.verification) "Resource group '$id' has an unknown verification rule."
    if ([string]$group.resolve -ceq 'repo_relative') {
      $source = Join-Path $script:RepoRoot ([string]$group.source)
      Assert-True (Test-Path -LiteralPath $source -PathType Container) "Resource group '$id' points at a missing source: $source"
      Assert-True ([IO.Path]::GetFullPath($source).StartsWith($repoPrefix, [StringComparison]::OrdinalIgnoreCase)) "Resource group '$id' escapes the repository: $source"
    } else {
      Assert-Equal 'external' ([string]$group.resolve) "Resource group '$id' has an unknown resolve rule."
      Assert-True (-not [string]::IsNullOrEmpty([string]$group.external_key)) "External group '$id' declares no external_key."
      Assert-True (-not [string]::IsNullOrEmpty([string]$group.disable_value)) "External group '$id' declares no disable_value."
    }
  }
  Assert-Equal 'voices,fonts,template_fusion_metadata,template_fusion_assets,runtime_bins' ($ids -join ',') 'Resource-center group list.'

  # The external model center owns the timbre weights and the python runtime, so no
  # channel may ship a sidecar tree again: that would silently add ~8.4GB to every
  # install. Both the manifest and the installer scripts are pinned here.
  foreach ($group in @($manifest.groups)) {
    Assert-True (-not ([string]$group.id -clike 'sidecar*')) "Resource group '$($group.id)' reintroduces the sidecar payload."
    foreach ($channel in @($group.channels | Where-Object { -not [string]::IsNullOrEmpty([string]$_) })) {
      Assert-True (@('user', 'dev') -ccontains [string]$channel) "Resource group '$($group.id)' names unknown channel '$channel'."
    }
  }

  Assert-True ([IO.File]::ReadAllText((Join-Path $PSScriptRoot 'fetch_fonts.ps1')).Contains('assets\fonts')) 'fetch_fonts.ps1 no longer points at the migrated fonts.'

  $scan = @(Get-ChildItem -LiteralPath $PSScriptRoot -File -Recurse -Force | Where-Object { @('.ps1', '.iss') -ccontains $_.Extension })
  Assert-True ($scan.Count -ge 22) "Expected at least 22 build-time files to scan, found $($scan.Count)."
  $stale = @()
  foreach ($file in $scan) {
    if ([IO.File]::ReadAllText($file.FullName) -match 'resources[\\/](voices|template_fusion|fonts|sidecar)') { $stale += $file.FullName }
  }
  Assert-Equal '' ($stale -join ',') 'Dead pre-migration resource paths remain.'
}

Invoke-Test 'generation mode is retired by default' {
  $userMode = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'src/engine/internal/userapp/mode.go'))
  $devMode = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'src/engine/internal/devapp/mode.go'))
  Assert-True ($userMode.Contains('generationModeAvailable = false')) 'User engine generation gate must default off.'
  Assert-True ($devMode.Contains('generationModeAvailable = false')) 'Dev engine generation gate must default off.'
  $flutter = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'src/user_client/frontend/lib/work_mode.dart'))
  Assert-True ($flutter.Contains('kGenerationModeEnabled = false')) 'User shell must hide the generation mode.'
  $server = [IO.File]::ReadAllText((Join-Path $script:RepoRoot 'src/generation_server/internal/api/generation_gate.go'))
  Assert-True ($server.Contains('FENGSHEN_GENERATION_MODE')) 'Generation API must keep the environment gate.'
}

Invoke-Test 'assets installer writes the shared root and user-profile manifest' {
  $script = Join-Path $PSScriptRoot 'setup_assets_root.ps1'
  Assert-True (Test-Path -LiteralPath $script -PathType Leaf) 'Missing installer/setup_assets_root.ps1.'
  $text = [IO.File]::ReadAllText($script)
  Assert-True ($text.Contains('assets_manifest.json')) 'setup_assets_root.ps1 no longer writes assets_manifest.json.'
  Assert-True ($text.Contains('W:\assets_root')) 'setup_assets_root.ps1 no longer installs under W:\assets_root.'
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
