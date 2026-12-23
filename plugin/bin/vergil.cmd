@echo off
rem Vergil launcher for the Claude Code plugin on Windows (cmd.exe).
rem Same order as bin/vergil: %VERGIL_BINARY%, a development build in
rem ..\build\, then the per-user cache in %LOCALAPPDATA%\vergil (fetch.ps1).
setlocal
set "ROOT=%~dp0.."
if defined VERGIL_BINARY (
  "%VERGIL_BINARY%" %*
  exit /b %ERRORLEVEL%
)
if exist "%ROOT%\build\vergil.exe" (
  "%ROOT%\build\vergil.exe" %*
  exit /b %ERRORLEVEL%
)
set "BIN="
for /f "usebackq delims=" %%p in (`powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0fetch.ps1" -Root "%ROOT%"`) do set "BIN=%%p"
if not defined BIN exit /b 1
"%BIN%" %*
exit /b %ERRORLEVEL%
