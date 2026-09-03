# screenshot: must set DPI awareness first, or 4K scaling captures only top-left corner
# usage: _shot.ps1 -out W:/Tmp/x.png [-proc fengshen-slicer-ui]
param([string]$out = "W:/Tmp/shot.png", [string]$proc = "fengshen-slicer-ui")
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
Add-Type @"
using System;
using System.Runtime.InteropServices;
public class DpiWin {
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  [DllImport("user32.dll")] public static extern IntPtr FindWindow(string c, string n);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr h, int cmd);
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr ins, int x, int y, int cx, int cy, uint flags);
  public struct RECT { public int Left, Top, Right, Bottom; }
}
"@
[DpiWin]::SetProcessDPIAware() | Out-Null
$procs = Get-Process $proc -ErrorAction SilentlyContinue
if (-not $procs) { Write-Error "process not found"; exit 1 }
$h = $procs[0].MainWindowHandle
[DpiWin]::ShowWindow($h, 9) | Out-Null   # SW_RESTORE
# foreground rules may block SetForegroundWindow; force topmost instead
$HWND_TOPMOST = [IntPtr]::new(-1)
$SWP_NOMOVE_NOSIZE = [uint32]3
[DpiWin]::SetWindowPos($h, $HWND_TOPMOST, 0, 0, 0, 0, $SWP_NOMOVE_NOSIZE) | Out-Null
[DpiWin]::SetForegroundWindow($h) | Out-Null
Start-Sleep -Milliseconds 800
$r = New-Object DpiWin+RECT
[DpiWin]::GetWindowRect($h, [ref]$r) | Out-Null
$w = $r.Right - $r.Left; $ht = $r.Bottom - $r.Top
$bmp = New-Object System.Drawing.Bitmap $w, $ht
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($r.Left, $r.Top, 0, 0, $bmp.Size)
$bmp.Save($out, [System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose(); $bmp.Dispose()
$size = "${w}x${ht}"
Write-Output "saved $out $size"
