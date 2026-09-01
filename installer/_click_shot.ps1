# click sidebar nav then screenshot; coords are physical pixels (process is DPI aware)
param([double]$rx, [double]$ry, [string]$out)
Add-Type -AssemblyName System.Drawing
Add-Type @"
using System;
using System.Runtime.InteropServices;
public class ClickWin {
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint f, uint dx, uint dy, uint d, IntPtr e);
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr ins, int x, int y, int cx, int cy, uint flags);
  public struct RECT { public int Left, Top, Right, Bottom; }
}
"@
[ClickWin]::SetProcessDPIAware() | Out-Null
$h = (Get-Process fengshen-slicer-ui)[0].MainWindowHandle
$HWND_TOPMOST = [IntPtr]::new(-1)
[ClickWin]::SetWindowPos($h, $HWND_TOPMOST, 0, 0, 0, 0, 3) | Out-Null
Start-Sleep -Milliseconds 300
$r = New-Object ClickWin+RECT
[ClickWin]::GetWindowRect($h, [ref]$r) | Out-Null
$x = [int]($r.Left + $rx); $y = [int]($r.Top + $ry)
[ClickWin]::SetCursorPos($x, $y) | Out-Null
Start-Sleep -Milliseconds 150
[ClickWin]::mouse_event(0x0002, 0, 0, 0, [IntPtr]::Zero)  # LEFTDOWN
[ClickWin]::mouse_event(0x0004, 0, 0, 0, [IntPtr]::Zero)  # LEFTUP
Start-Sleep -Milliseconds 900
[ClickWin]::GetWindowRect($h, [ref]$r) | Out-Null
$w = $r.Right - $r.Left; $ht = $r.Bottom - $r.Top
$bmp = New-Object System.Drawing.Bitmap $w, $ht
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($r.Left, $r.Top, 0, 0, $bmp.Size)
$bmp.Save($out, [System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose(); $bmp.Dispose()
Write-Output "clicked ($x,$y) saved $out"
