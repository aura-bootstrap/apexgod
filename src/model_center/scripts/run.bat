@echo off
setlocal EnableExtensions

set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "BIN=%ROOT%\bin"
set "CENTER=%BIN%\fengshen-model-center.exe"
set "STATE_DIR=%ROOT%"
if exist "%ROOT%\..\..\fengshen-engine.exe" for %%I in ("%ROOT%\..\..") do set "STATE_DIR=%%~fI"
if defined FENGSHEN_STATE_DIR set "STATE_DIR=%FENGSHEN_STATE_DIR%"
set "LOGDIR=%STATE_DIR%\logs"
if not exist "%LOGDIR%" mkdir "%LOGDIR%"
rem Shared-mode PID copies use user\pids and the dev/admin config roots. An explicit
rem FENGSHEN_STATE_DIR keeps every PID in the isolated state dir.
set "PID_SYNC=1"
if defined FENGSHEN_STATE_DIR set "PID_SYNC=0"
rem PID roots must exist before Set-Content.
if "%PID_SYNC%"=="1" for %%C in (user dev admin) do if not exist "%USERPROFILE%\.fengshen\slicer\%%C" mkdir "%USERPROFILE%\.fengshen\slicer\%%C"
if "%PID_SYNC%"=="1" if not exist "%USERPROFILE%\.fengshen\slicer\user\pids" mkdir "%USERPROFILE%\.fengshen\slicer\user\pids"
set "PIDFILE=%STATE_DIR%\model_center.pid"
if "%PID_SYNC%"=="1" call :resolve_pid
set "OUTLOG=%LOGDIR%\model_center.out.log"
set "ERRLOG=%LOGDIR%\model_center.err.log"

rem Migrate only old top-level logs; never read old PID locations.
set "LEGACY=%USERPROFILE%\.fengshen"
call :migrate "%LEGACY%\model_center.out.log" "%OUTLOG%"
call :migrate "%LEGACY%\model_center.err.log" "%ERRLOG%"

if not exist "%CENTER%" (
    echo [error] missing %CENTER%
    echo run scripts\install.bat center to install it first.
    exit /b 1
)

set "ASSETS_ROOT=%~1"
set "LISTEN=%~2"
if not defined LISTEN set "LISTEN=127.0.0.1:18120"

set "CENTER_PID="
if exist "%PIDFILE%" set /p "CENTER_PID="<"%PIDFILE%"
if not defined CENTER_PID goto start_center
call :is_running "%CENTER_PID%"
if errorlevel 1 goto start_center
echo [info] already running: pid %CENTER_PID%
echo [info] pid file: %PIDFILE%
exit /b 0

:start_center
call :clear_pid

set "MANIFEST=%USERPROFILE%\.fengshen\slicer\user\assets_manifest.json"
if defined FENGSHEN_STATE_DIR set "MANIFEST=%STATE_DIR%\assets_manifest.json"
if defined FENGSHEN_ASSETS_MANIFEST set "MANIFEST=%FENGSHEN_ASSETS_MANIFEST%"
if exist "%MANIFEST%" (
    echo [info] unified assets manifest present: %MANIFEST%
) else (
    if not defined ASSETS_ROOT (
        echo [error] assets manifest not found; pass assets_root explicitly for first-time setup.
        echo usage: %~nx0 [assets_root] [listen]
        exit /b 1
    )
    if not exist "%ASSETS_ROOT%\" (
        echo [error] assets manifest not found and assets root not found: %ASSETS_ROOT%
        echo usage: %~nx0 [assets_root] [listen]
        exit /b 1
    )
    echo [info] generating unified assets manifest from %ASSETS_ROOT%
    set "WRITE_STATE_ARGS="
    if defined FENGSHEN_STATE_DIR set "WRITE_STATE_ARGS=--state-dir "%FENGSHEN_STATE_DIR%""
    "%CENTER%" --write-assets-manifest "%ASSETS_ROOT%" --channel user %WRITE_STATE_ARGS%
    if errorlevel 1 (
        echo [error] unified assets manifest generation failed
        exit /b 1
    )
)

if not exist "%STATE_DIR%" mkdir "%STATE_DIR%"
set "FENGSHEN_CENTER=%CENTER%"
set "FENGSHEN_BIN=%BIN%"
set "FENGSHEN_LISTEN=%LISTEN%"
set "FENGSHEN_OUTLOG=%OUTLOG%"
set "FENGSHEN_ERRLOG=%ERRLOG%"
set "FENGSHEN_PIDFILE=%PIDFILE%"
powershell.exe -NoProfile -Command "$ErrorActionPreference='Stop'; $a = @('--root', $env:FENGSHEN_BIN, '--install-root', $env:FENGSHEN_BIN, '--root-kind', 'installed', '--listen', $env:FENGSHEN_LISTEN); if ($env:FENGSHEN_STATE_DIR) { $a += @('--state-dir', $env:FENGSHEN_STATE_DIR) }; $p = Start-Process -FilePath $env:FENGSHEN_CENTER -ArgumentList $a -WorkingDirectory $env:FENGSHEN_BIN -WindowStyle Hidden -RedirectStandardOutput $env:FENGSHEN_OUTLOG -RedirectStandardError $env:FENGSHEN_ERRLOG -PassThru; Set-Content -LiteralPath $env:FENGSHEN_PIDFILE -Value $p.Id -Encoding ascii" >nul 2>nul
set "CENTER_PID="
if exist "%PIDFILE%" set /p "CENTER_PID="<"%PIDFILE%"
if not defined CENTER_PID (
    echo [error] failed to start center
    exit /b 1
)
ping -n 2 127.0.0.1 >nul
call :is_running "%CENTER_PID%"
if errorlevel 1 (
    echo [error] center exited after start; see %ERRLOG%
    if exist "%ERRLOG%" type "%ERRLOG%"
    call :clear_pid
    exit /b 1
)
if "%PID_SYNC%"=="1" call :sync_pid
echo [info] center started: pid %CENTER_PID%
echo [info] pid file: %PIDFILE%
echo [info] listen: http://%LISTEN%
echo [info] logs: %OUTLOG%
echo [info] stop: taskkill /T /F /PID %CENTER_PID%
exit /b 0

:migrate
if not exist "%~1" exit /b 0
if exist "%~2" (del /q "%~1" >nul 2>nul) else (move /y "%~1" "%~2" >nul 2>nul)
exit /b 0

:is_running
tasklist /FI "PID eq %~1" /FI "IMAGENAME eq fengshen-model-center.exe" /NH 2>nul | findstr /i "fengshen-model-center.exe" >nul
exit /b %ERRORLEVEL%

rem resolve_pid picks the first existing shared copy (user -> dev -> admin).
:resolve_pid
set "PIDFILE=%USERPROFILE%\.fengshen\slicer\user\pids\model_center.pid"
for %%C in (admin dev) do if exist "%USERPROFILE%\.fengshen\slicer\%%C\model_center.pid" set "PIDFILE=%USERPROFILE%\.fengshen\slicer\%%C\model_center.pid"
if exist "%USERPROFILE%\.fengshen\slicer\user\pids\model_center.pid" set "PIDFILE=%USERPROFILE%\.fengshen\slicer\user\pids\model_center.pid"
exit /b 0

:sync_pid
call :sync_one "%USERPROFILE%\.fengshen\slicer\user\pids\model_center.pid"
for %%C in (dev admin) do call :sync_one "%USERPROFILE%\.fengshen\slicer\%%C\model_center.pid"
exit /b 0

:sync_one
if /i "%~1"=="%PIDFILE%" exit /b 0
copy /y "%PIDFILE%" "%~1" >nul
exit /b 0

:clear_pid
del /q "%PIDFILE%" >nul 2>nul
if "%PID_SYNC%"=="1" del /q "%USERPROFILE%\.fengshen\slicer\user\pids\model_center.pid" >nul 2>nul
if "%PID_SYNC%"=="1" for %%C in (dev admin) do del /q "%USERPROFILE%\.fengshen\slicer\%%C\model_center.pid" >nul 2>nul
if "%PID_SYNC%"=="1" del /q "%USERPROFILE%\.fengshen\slicer\user\pids\shim-*.pid" "%USERPROFILE%\.fengshen\slicer\user\pids\component-*.pid" >nul 2>nul
if "%PID_SYNC%"=="1" for %%C in (dev admin) do del /q "%USERPROFILE%\.fengshen\slicer\%%C\shim-*.pid" "%USERPROFILE%\.fengshen\slicer\%%C\component-*.pid" >nul 2>nul
if "%PID_SYNC%"=="0" del /q "%STATE_DIR%\shim-*.pid" "%STATE_DIR%\component-*.pid" >nul 2>nul
exit /b 0