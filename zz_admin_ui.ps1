param(
  [string]$Mode = 'shot',
  [string]$Keys = '',
  [int]$X = 0,
  [int]$Y = 0,
  [int]$W = 0,
  [int]$H = 0,
  [string]$Name = ''
)
# Temporary UI automation helper for admin_client (delete after use).
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public class U {
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int n);
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint f, uint dx, uint dy, uint d, IntPtr e);
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr a, int x, int y, int w, int ht, uint f);
  [DllImport("user32.dll")] public static extern void keybd_event(byte v, byte s, uint f, IntPtr e);
  public static void AltTap() { keybd_event(0x12, 0, 0, IntPtr.Zero); keybd_event(0x12, 0, 2, IntPtr.Zero); }
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int L; public int T; public int R; public int B; }
  public static int[] Bounds(IntPtr h) { RECT r; GetWindowRect(h, out r); return new int[]{ r.L, r.T, r.R, r.B }; }
  public static void Click(int x, int y) {
    SetCursorPos(x, y);
    mouse_event(0x0002, 0, 0, 0, IntPtr.Zero);
    mouse_event(0x0004, 0, 0, 0, IntPtr.Zero);
  }
}
"@
[U]::SetProcessDPIAware() | Out-Null

function Get-AdminWin {
  $p = Get-Process fengshen_card_admin -ErrorAction SilentlyContinue |
       Where-Object { $_.MainWindowHandle -ne [IntPtr]::Zero } | Select-Object -First 1
  if (-not $p) { throw 'admin window not found' }
  return $p
}
function Focus-Admin {
  $h = (Get-AdminWin).MainWindowHandle
  [U]::ShowWindow($h, 9) | Out-Null
  [U]::AltTap()
  [U]::SetForegroundWindow($h) | Out-Null
  Start-Sleep -Milliseconds 500
  if ([U]::GetForegroundWindow() -ne $h) {
    [U]::AltTap()
    [U]::SetForegroundWindow($h) | Out-Null
    Start-Sleep -Milliseconds 500
  }
  if ([U]::GetForegroundWindow() -ne $h) { throw 'cannot foreground admin window' }
  return $h
}
function Grab-Window([int[]]$b) {
  $w = $b[2] - $b[0]; $ht = $b[3] - $b[1]
  $bmp = [System.Drawing.Bitmap]::new($w, $ht)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($b[0], $b[1], 0, 0, [System.Drawing.Size]::new($w, $ht))
  $g.Dispose()
  return $bmp
}
function Take-Shot([string]$name) {
  $b = [U]::Bounds((Get-AdminWin).MainWindowHandle)
  $bmp = Grab-Window $b
  $dir = 'C:\Users\User\Documents\Claude\screenshots\fengshen-slicer'
  New-Item -ItemType Directory -Force -Path $dir | Out-Null
  $out = Join-Path $dir $name
  $bmp.Save($out, [System.Drawing.Imaging.ImageFormat]::Png)
  $w = $bmp.Width; $ht = $bmp.Height
  $bmp.Dispose()
  "saved $out  ${w}x${ht}"
}
function Find-FieldCenters([System.Drawing.Bitmap]$bmp) {
  $cx = [int]($bmp.Width / 2)
  $runs = @(); $inRun = $false; $start = 0
  for ($y = 300; $y -lt $bmp.Height - 100; $y++) {
    $c = $bmp.GetPixel($cx, $y)
    $gray = ($c.R -ge 170 -and $c.R -le 222 -and [Math]::Abs($c.R - $c.G) -le 10 -and [Math]::Abs($c.G - $c.B) -le 10)
    if ($gray -and -not $inRun) { $inRun = $true; $start = $y }
    if (-not $gray -and $inRun) { $inRun = $false; $runs += , @($start, ($y - 1)) }
  }
  return , $runs
}

switch ($Mode) {
  'scan' {
    $h = Focus-Admin
    $bmp = Grab-Window ([U]::Bounds($h))
    $runs = Find-FieldCenters $bmp
    $bmp.Dispose()
    "runs=$($runs.Count)"
    for ($i = 0; $i -lt $runs.Count; $i++) { "run[$i] $($runs[$i][0])..$($runs[$i][1])" }
  }
  'top' {
    $h = Focus-Admin
    $ins = if ($X -eq 1) { [IntPtr]::new(-1) } else { [IntPtr]::new(-2) }
    [U]::SetWindowPos($h, $ins, 0, 0, 0, 0, 0x0001 -bor 0x0002 -bor 0x0040) | Out-Null
    Start-Sleep -Milliseconds 300
  }
  'move' {
    $h = Focus-Admin
    $b0 = [U]::Bounds($h)
    "before: $($b0 -join ',')"
    [U]::SetWindowPos($h, [IntPtr]::Zero, $X, $Y, $W, $H, 0x0040) | Out-Null
    Start-Sleep -Milliseconds 500
    $b1 = [U]::Bounds($h)
    "after: $($b1 -join ',')"
    if ($Name) { Take-Shot $Name }
  }
  'shot' { Focus-Admin | Out-Null; Take-Shot $Name }
  'type' {
    Focus-Admin | Out-Null
    [System.Windows.Forms.SendKeys]::SendWait($Keys)
    Start-Sleep -Milliseconds 400
    if ($Name) { Take-Shot $Name }
  }
  'click' {
    Focus-Admin | Out-Null
    [U]::Click($X, $Y)
    Start-Sleep -Milliseconds 600
    if ($Name) { Take-Shot $Name }
  }
  'login' {
    # fetch secret BEFORE touching window focus (aws latency steals foreground)
    $env:MSYS_NO_PATHCONV = '1'
    $pass = & aws ssm get-parameter --name /fengshen-cardkey/admin-root-password `
      --with-decryption --region ap-east-1 --query Parameter.Value --output text
    if (-not $pass) { throw 'no password from SSM' }
    # SendKeys-escape the secret so it can be typed without clipboard
    $esc = $pass -replace '([+^%~(){}\[\]])', '{$1}'
    $h = Focus-Admin
    $b = [U]::Bounds($h)
    $bmp = Grab-Window $b
    $runs = Find-FieldCenters $bmp
    $bmp.Dispose()
    if ($runs.Count -lt 4) { throw "field borders not found: $($runs.Count) runs" }
    $off = 0
    if ($runs.Count -ge 5 -and ($runs[1][0] - $runs[0][1]) -gt 100) { $off = 1 }
    # username box from its border pair; password center = its top border + same box height/2
    $uTop = $runs[$off][0]
    $boxH = $runs[$off + 1][1] - $runs[$off][0]
    $uC = [int]($uTop + $boxH / 2)
    $pC = [int]($runs[$off + 2][0] + $boxH / 2)
    "uC=$uC pC=$pC runs=$($runs.Count)"
    [U]::Click($b[0] + [int]($b[2] - $b[0]) / 2, $b[1] + $uC)
    Start-Sleep -Milliseconds 300
    [System.Windows.Forms.SendKeys]::SendWait('{HOME}+{END}root')
    Start-Sleep -Milliseconds 300
    [U]::Click($b[0] + [int]($b[2] - $b[0]) / 2, $b[1] + $pC)
    Start-Sleep -Milliseconds 300
    [System.Windows.Forms.SendKeys]::SendWait('{HOME}+{END}')
    [System.Windows.Forms.SendKeys]::SendWait($esc)
    Start-Sleep -Milliseconds 300
    [System.Windows.Forms.SendKeys]::SendWait('{ENTER}')
    Start-Sleep -Milliseconds 3000
    Take-Shot $Name
  }
  default { throw "unknown mode $Mode" }
}
