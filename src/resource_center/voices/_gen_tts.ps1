param([string]$TextFile, [string]$VoiceName, [string]$OutWav)
Add-Type -AssemblyName System.Speech
$text = Get-Content -Raw -Encoding UTF8 $TextFile
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
$s.SelectVoice($VoiceName)
$s.Rate = 0
$s.SetOutputToWaveFile($OutWav)
$s.Speak($text)
$s.Dispose()
Write-Output "OK $OutWav"
