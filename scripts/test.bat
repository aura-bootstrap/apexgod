@echo off
setlocal EnableExtensions

rem Engine test entry: go vet + full go test + installed-binary channel smoke.
rem Usage: test.bat [-SkipGo] [-SkipProcess]

set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "ENGINE_DIR=%ROOT%\src\engine"
set "WORK=%ROOT%\build\test"
set "LOG=%WORK%\go-test.log"
set "SKIP_GO="
set "SKIP_PROCESS="

:parse_args
if "%~1"=="" goto args_done
if /i "%~1"=="-SkipGo" (
    set "SKIP_GO=1"
    shift
    goto parse_args
)
if /i "%~1"=="-SkipProcess" (
    set "SKIP_PROCESS=1"
    shift
    goto parse_args
)
echo [error] unknown argument: %~1
echo usage: %~nx0 [-SkipGo] [-SkipProcess]
exit /b 1

:args_done
if not exist "%WORK%" mkdir "%WORK%"
if defined SKIP_GO goto go_done

pushd "%ENGINE_DIR%"
echo.
echo === go vet ===
go vet ./...
if errorlevel 1 (
    echo [error] go vet failed
    popd
    exit /b 1
)

echo.
echo === go test (no cache) ===
go test -count=1 ./... > "%LOG%" 2>&1
set "TEST_RC=%ERRORLEVEL%"
type "%LOG%"
if not "%TEST_RC%"=="0" (
    echo [error] go test failed with exit code %TEST_RC%; log: %LOG%
    popd
    exit /b 1
)
popd
:go_done

if defined SKIP_PROCESS goto process_done
if not exist "%ROOT%\bin\engine.exe" (
    echo [error] missing bin\engine.exe; run scripts\build.bat and scripts\install.bat first
    exit /b 1
)
echo.
echo === channel process smoke ===
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%ROOT%\tests\engine_smoke.ps1" -Exe "%ROOT%\bin\engine.exe"
if errorlevel 1 (
    echo [error] channel process smoke failed
    exit /b 1
)
:process_done

echo.
echo TEST_OK
exit /b 0