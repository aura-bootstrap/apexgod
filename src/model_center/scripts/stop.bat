@echo off
setlocal EnableExtensions

set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "STATE_DIR=%ROOT%"
if exist "%ROOT%\..\..\fengshen-engine.exe" for %%I in ("%ROOT%\..\..") do set "STATE_DIR=%%~fI"
if defined FENGSHEN_STATE_DIR set "STATE_DIR=%FENGSHEN_STATE_DIR%"
rem Shared-mode PID copies use user\pids and the dev/admin config roots; an explicit
rem FENGSHEN_STATE_DIR keeps them in the isolated state dir.
set "PID_SYNC=1"
if defined FENGSHEN_STATE_DIR set "PID_SYNC=0"
set "PIDFILE=%STATE_DIR%\model_center.pid"
if "%PID_SYNC%"=="1" call :resolve_pid

set "CENTER_PID="
if exist "%PIDFILE%" set /p "CENTER_PID="<"%PIDFILE%"
if not defined CENTER_PID (
    echo [info] not running: pid file missing
    call :clear_pid
    exit /b 0
)

call :is_running "%CENTER_PID%"
if errorlevel 1 (
    echo [info] not running: stale pid %CENTER_PID%
    call :clear_pid
    exit /b 0
)

echo [info] stopping center pid %CENTER_PID%
taskkill /T /F /PID %CENTER_PID% >nul 2>nul
if errorlevel 1 (
    call :is_running "%CENTER_PID%"
    if errorlevel 1 (
        call :clear_pid
        echo [info] already stopped
        exit /b 0
    )
    echo [error] failed to stop pid %CENTER_PID%
    exit /b 1
)
call :clear_pid
echo [info] stopped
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

:clear_pid
del /q "%PIDFILE%" >nul 2>nul
if "%PID_SYNC%"=="1" del /q "%USERPROFILE%\.fengshen\slicer\user\pids\model_center.pid" >nul 2>nul
if "%PID_SYNC%"=="1" for %%C in (dev admin) do del /q "%USERPROFILE%\.fengshen\slicer\%%C\model_center.pid" >nul 2>nul
if "%PID_SYNC%"=="0" del /q "%STATE_DIR%\model_center.pid" >nul 2>nul
rem Clear shim/component leftovers in the same final PID directories.
if "%PID_SYNC%"=="1" del /q "%USERPROFILE%\.fengshen\slicer\user\pids\shim-*.pid" "%USERPROFILE%\.fengshen\slicer\user\pids\component-*.pid" >nul 2>nul
if "%PID_SYNC%"=="1" for %%C in (dev admin) do del /q "%USERPROFILE%\.fengshen\slicer\%%C\shim-*.pid" "%USERPROFILE%\.fengshen\slicer\%%C\component-*.pid" >nul 2>nul
if "%PID_SYNC%"=="0" del /q "%STATE_DIR%\shim-*.pid" "%STATE_DIR%\component-*.pid" >nul 2>nul
exit /b 0