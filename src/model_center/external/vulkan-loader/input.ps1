function Resolve-FengshenVulkanLoader([string]$Directory) {
    if ($Directory -notmatch '^[A-Za-z]:[\\/]') { throw 'VulkanLoader must be an absolute source-build runtime directory' }
    $root = [IO.Path]::GetFullPath($Directory).TrimEnd('\','/')
    $evidencePath = Join-Path $root 'build-evidence.json'
    if (-not (Test-Path -LiteralPath $evidencePath -PathType Leaf)) { throw 'Vulkan Loader build evidence missing' }
    $evidence = Get-Content -LiteralPath $evidencePath -Raw | ConvertFrom-Json
    if ($evidence.schema -ne 1 -or $evidence.binary_source -cne 'source-build' -or $evidence.upstream_binary_reused -ne $false -or $evidence.source_commit -cne 'fa218055ff4948b159f31d43f800c808a13d51df' -or $evidence.headers_commit -cne '6802bb4733b63ed5efd3adb308a6c885ef180ea1' -or $evidence.sdk_version -cne 'vulkan-sdk-1.4.363.0' -or $evidence.crt -cne 'static /MT') { throw 'Vulkan Loader evidence identity mismatch' }
    $expected = @('vulkan-1.dll', 'vulkan-1.lib', 'Vulkan-Loader-LICENSE.txt')
    $records = @($evidence.files)
    if ($records.Count -ne $expected.Count) { throw 'Vulkan Loader evidence file count mismatch' }
    foreach ($name in $expected) {
        $matches = @($records | Where-Object { $_.path -ceq $name })
        if ($matches.Count -ne 1) { throw "Vulkan Loader evidence file missing: $name" }
        $path = Join-Path $root $name
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Vulkan Loader artifact missing: $name" }
        $item = Get-Item -LiteralPath $path
        if ($item.Length.ToString([Globalization.CultureInfo]::InvariantCulture) -cne $matches[0].bytes -or (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() -cne $matches[0].sha256) { throw "Vulkan Loader artifact digest mismatch: $name" }
    }
    return [pscustomobject]@{
        Root = $root
        Dll = Join-Path $root 'vulkan-1.dll'
        Lib = Join-Path $root 'vulkan-1.lib'
        License = Join-Path $root 'Vulkan-Loader-LICENSE.txt'
        Evidence = $evidencePath
        Commit = $evidence.source_commit
        HeadersCommit = $evidence.headers_commit
        SdkVersion = $evidence.sdk_version
    }
}
