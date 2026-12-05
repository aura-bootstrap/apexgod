param(
    [Parameter(Mandatory=$true)][string]$SourceRoot
)
$ErrorActionPreference = 'Stop'
$path = Join-Path $SourceRoot 'src\whisper.cpp'
$text = [IO.File]::ReadAllText($path, [Text.UTF8Encoding]::new($false))
$old = 'std::codecvt_utf8<wchar_t>'
$new = 'std::codecvt_utf8_utf16<wchar_t>'
$count = ([regex]::Matches($text, [regex]::Escape($old))).Count
if ($count -ne 2) { throw "Expected two pinned Windows model path conversions, found $count" }
[IO.File]::WriteAllText($path, $text.Replace($old, $new), [Text.UTF8Encoding]::new($false))
