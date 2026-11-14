@echo off
setlocal EnableExtensions

rem Start bin\engine.exe as a detached local service.
rem Usage: run.bat [user|dev|admin]

set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "BIN=%ROOT%\bin"
set "ENGINE=%BIN%\engine.exe"
set "CHANNEL=%~1"
if not defined CHANNEL set "CHANNEL=user"

set "VALID="
for %%C in (user dev admin) do if /i "%CHANNEL%"=="%%C" set "VALID=1"
if not defined VALID (
    echo [error] unknown channel: %CHANNEL%
    echo usage: %~nx0 [user^|dev^|admin]
    exit /b 2
)

if not exist "%ENGINE%" (
    echo [error] missing %ENGINE%
    echo run scripts\install.bat first.
    exit /b 1
)

set "STATE_DIR=%BIN%"
set "LOGDIR=%BIN%\logs"
if not exist "%LOGDIR%" mkdir "%LOGDIR%"
set "PIDFILE=%STATE_DIR%\engine-%CHANNEL%.pid"
set "OUTLOG=%LOGDIR%\engine-%CHANNEL%.out.log"
set "ERRLOG=%LOGDIR%\engine-%CHANNEL%.err.log"

rem Migrate pre-existing user-profile runtime state (pid/stdout/stderr) back to exeDir.
rem ~/.fengshen is now the config-root parent (~/.fengshen/slicer/<channel>): only move
rem the legacy launcher files, NEVER remove the parent dir. Config/logs themselves are
rem resolved by the engine; FENGSHEN_DATA_DIR is inherited for per-instance sandbox isolation.
set "LEGACY=%USERPROFILE%\.fengshen"
call :migrate "%LEGACY%\engine-%CHANNEL%.pid" "%PIDFILE%"
call :migrate "%LEGACY%\engine-%CHANNEL%.out.log" "%OUTLOG%"
call :migrate "%LEGACY%\engine-%CHANNEL%.err.log" "%ERRLOG%"

set "ENGINE_PID="
if exist "%PIDFILE%" set /p "ENGINE_PID="<"%PIDFILE%"
if not defined ENGINE_PID goto start_engine
call :is_running "%ENGINE_PID%"
if errorlevel 1 goto start_engine
echo [info] already running channel %CHANNEL%: pid %ENGINE_PID%
echo [info] stop: scripts\stop.bat %CHANNEL%
exit /b 0

:start_engine
if exist "%PIDFILE%" del /q "%PIDFILE%" >nul 2>nul
if /i "%CHANNEL%"=="dev" (
    if not exist "%BIN%\development.key" (
        echo [warn] dev channel has no bin\development.key; local authorization will report unavailable.
    )
)

set "FENGSHEN_ENGINE=%ENGINE%"
set "FENGSHEN_CHANNEL=%CHANNEL%"
set "FENGSHEN_OUTLOG=%OUTLOG%"
set "FENGSHEN_ERRLOG=%ERRLOG%"
set "FENGSHEN_PIDFILE=%PIDFILE%"
powershell.exe -NoProfile -Command "$ErrorActionPreference='Stop'; $p = Start-Process -FilePath $env:FENGSHEN_ENGINE -ArgumentList @('-channel', $env:FENGSHEN_CHANNEL, '-serve', '-port', '0', '-standalone') -WorkingDirectory (Split-Path -Parent $env:FENGSHEN_ENGINE) -WindowStyle Hidden -RedirectStandardOutput $env:FENGSHEN_OUTLOG -RedirectStandardError $env:FENGSHEN_ERRLOG -PassThru; Set-Content -LiteralPath $env:FENGSHEN_PIDFILE -Value $p.Id -Encoding ascii" >nul 2>nul
set "ENGINE_PID="
if exist "%PIDFILE%" set /p "ENGINE_PID="<"%PIDFILE%"
if not defined ENGINE_PID (
    echo [error] failed to start engine
    exit /b 1
)
ping -n 2 127.0.0.1 >nul
call :is_running "%ENGINE_PID%"
if errorlevel 1 (
    echo [error] engine exited after start; see %ERRLOG%
    if exist "%ERRLOG%" type "%ERRLOG%"
    del /q "%PIDFILE%" >nul 2>nul
    exit /b 1
)
echo [info] engine started: channel=%CHANNEL% pid=%ENGINE_PID%
echo [info] logs: %OUTLOG%
echo [info] stop: scripts\stop.bat %CHANNEL%
exit /b 0

:migrate
if not exist "%~1" exit /b 0
if exist "%~2" (del /q "%~1" >nul 2>nul) else (move /y "%~1" "%~2" >nul 2>nul)
exit /b 0

:is_running
tasklist /FI "PID eq %~1" /FI "IMAGENAME eq engine.exe" /NH 2>nul | findstr /i "engine.exe" >nul
exit /b %ERRORLEVEL%