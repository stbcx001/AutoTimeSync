@echo off
setlocal
set GOEXE=D:\Golang\go\bin\go.exe
cd /d "%~dp0"

echo Building AutoTimeSync.exe ...
%GOEXE% build -ldflags "-H=windowsgui" -o AutoTimeSync.exe .
if errorlevel 1 (
    echo.
    echo [FAILED] Build error, see messages above.
    pause
    exit /b 1
)

echo.
echo [OK] Built: %~dp0AutoTimeSync.exe
pause
