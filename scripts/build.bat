@echo off
setlocal EnableExtensions

rem Build the unified client engine into build\engine-<timestamp>\engine.exe.
rem Mirrors fengshen_model_center/scripts/build.bat.

set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "ENGINE_DIR=%ROOT%\src\engine"
set "BUILD_ROOT=%ROOT%\build"
if not exist "%BUILD_ROOT%" mkdir "%BUILD_ROOT%"

where go.exe >nul 2>nul
if errorlevel 1 (
    echo [error] go.exe not found in PATH
    exit /b 1
)
if not exist "%ENGINE_DIR%\go.mod" (
    echo [error] missing engine module: %ENGINE_DIR%\go.mod
    exit /b 1
)

set "STAMP="
for /f "delims=" %%I in ('powershell.exe -NoProfile -Command "Get-Date -Format yyyyMMdd-HHmmss"') do set "STAMP=%%I"
if not defined STAMP set "STAMP=manual"
set "OUT=%BUILD_ROOT%\engine-%STAMP%"
if exist "%OUT%\" (
    echo [error] build output already exists: %OUT%
    exit /b 1
)
mkdir "%OUT%"

echo [info] building engine
echo [info] source: %ENGINE_DIR%
echo [info] output: %OUT%\engine.exe
pushd "%ENGINE_DIR%"
go build -trimpath -o "%OUT%\engine.exe" ./cmd/engine
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo [error] go build failed with %RC%
    exit /b %RC%
)
if not exist "%OUT%\engine.exe" (
    echo [error] build produced no engine.exe
    exit /b 1
)

echo [info] built: %OUT%\engine.exe
certutil -hashfile "%OUT%\engine.exe" SHA256 | findstr /r /v "hash CertUtil"
echo [info] install: scripts\install.bat "%OUT%"
exit /b 0