@echo off
if exist "%~dp0dist\codex-quota.exe" if exist "%~dp0dist\quota-locate.exe" (
    start "" "%~dp0dist\codex-quota.exe"
    exit /b
)
>&2 echo Codex Quota requires the executables built by build-native.ps1.
exit /b 0
