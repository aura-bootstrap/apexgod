@echo off
setlocal EnableExtensions

rem Stop a detached engine started by run.bat.
rem Usage: stop.bat [user|dev|admin|all]

set "TARGET=%~1"
if not defined TARGET set "TARGET=user"
if /i "%TARGET%"=="all" (
    call :stop_one user
    call :stop_one dev
    call :stop_one admin
    exit /b 0
)
set "VALID="
for %%C in (user dev admin) do if /i "%TARGET%"=="%%C" set "VALID=1"
if not defined VALID (
    echo [error] unknown channel: %TARGET%
    echo usage: %~nx0 [user^|dev^|admin^|all]
    exit /b 2
)
call :stop_one %TARGET%
exit /b %ERRORLEVEL%

:stop_one
set "CHANNEL=%~1"
set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "CONFIG_ROOT=%USERPROFILE%\.fengshen\slicer\%CHANNEL%"
if defined FENGSHEN_DATA_DIR set "CONFIG_ROOT=%FENGSHEN_DATA_DIR%"
set "PIDFILE=%CONFIG_ROOT%\engine-%CHANNEL%.pid"
rem Legacy fallbacks so instances started before the config-root move can still be stopped.
if not exist "%PIDFILE%" set "PIDFILE=%ROOT%\bin\engine-%CHANNEL%.pid"
if not exist "%PIDFILE%" set "PIDFILE=%USERPROFILE%\.fengshen\engine-%CHANNEL%.pid"
set "ENGINE_PID="
if exist "%PIDFILE%" set /p "ENGINE_PID="<"%PIDFILE%"
if not defined ENGINE_PID (
    echo [info] %CHANNEL%: not running: pid file missing
    if exist "%PIDFILE%" del /q "%PIDFILE%" >nul 2>nul
    del /q "%CONFIG_ROOT%\model-center-%CHANNEL%.pid" "%CONFIG_ROOT%\model-shim-%CHANNEL%.pid" "%CONFIG_ROOT%\shim-*.pid" "%CONFIG_ROOT%\component-*.pid" >nul 2>nul
    exit /b 0
)

call :is_running "%ENGINE_PID%"
if errorlevel 1 (
    echo [info] %CHANNEL%: not running: stale pid %ENGINE_PID%
    del /q "%PIDFILE%" >nul 2>nul
    del /q "%CONFIG_ROOT%\model-center-%CHANNEL%.pid" "%CONFIG_ROOT%\model-shim-%CHANNEL%.pid" "%CONFIG_ROOT%\shim-*.pid" "%CONFIG_ROOT%\component-*.pid" >nul 2>nul
    exit /b 0
)

echo [info] stopping %CHANNEL% engine pid %ENGINE_PID%
taskkill /T /F /PID %ENGINE_PID% >nul 2>nul
if errorlevel 1 (
    call :is_running "%ENGINE_PID%"
    if errorlevel 1 (
        del /q "%PIDFILE%" >nul 2>nul
        echo [info] %CHANNEL%: already stopped
        exit /b 0
    )
    echo [error] failed to stop %CHANNEL% engine pid %ENGINE_PID%
    exit /b 1
)
del /q "%PIDFILE%" >nul 2>nul
rem 中心随引擎树经 Job 回收;强杀不走 defer,清陈旧 PID 副本供重启检查。
del /q "%CONFIG_ROOT%\model-center-%CHANNEL%.pid" "%CONFIG_ROOT%\model-shim-%CHANNEL%.pid" >nul 2>nul
del /q "%CONFIG_ROOT%\shim-*.pid" "%CONFIG_ROOT%\component-*.pid" >nul 2>nul
echo [info] %CHANNEL%: stopped
exit /b 0

:is_running
tasklist /FI "PID eq %~1" /FI "IMAGENAME eq engine.exe" /NH 2>nul | findstr /i "engine.exe" >nul
exit /b %ERRORLEVEL%