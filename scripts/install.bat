@echo off
setlocal EnableExtensions

rem Copy engine.exe from a build output into bin\engine.exe.
rem Usage: install.bat [build-output]

set "ROOT=%~dp0.."
for %%I in ("%ROOT%") do set "ROOT=%%~fI"
set "BUILD_ROOT=%ROOT%\build"
set "BIN=%ROOT%\bin"
if not exist "%BIN%" mkdir "%BIN%"

set "SRC=%~1"
if not defined SRC goto pick_latest
if "%SRC:~1,1%"==":" goto have_src
set "SRC=%ROOT%\%SRC%"
goto have_src

:pick_latest
set "LATEST="
for /f "delims=" %%D in ('dir /b /ad /o-n "%BUILD_ROOT%\engine-*" 2^>nul') do call :take_latest "%%D"
if not defined LATEST goto no_build
set "SRC=%BUILD_ROOT%\%LATEST%"
goto have_src

:take_latest
if not defined LATEST set "LATEST=%~1"
exit /b 0

:no_build
echo [error] no build output under %BUILD_ROOT%
echo run scripts\build.bat first.
exit /b 1

:have_src
for %%I in ("%SRC%") do set "SRC=%%~fI"
if not exist "%SRC%\engine.exe" goto missing_exe

echo [info] installing %SRC%\engine.exe
copy /y "%SRC%\engine.exe" "%BIN%\engine.exe" >nul
if errorlevel 1 goto copy_failed
echo [info] installed: %BIN%\engine.exe
certutil -hashfile "%BIN%\engine.exe" SHA256 | findstr /r /v "hash CertUtil"
exit /b 0

:missing_exe
echo [error] missing engine.exe in %SRC%
exit /b 1

:copy_failed
echo [error] copy failed; stop a running engine first: scripts\stop.bat all
exit /b 1