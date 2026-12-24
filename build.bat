@echo off
setlocal

set "version="
set /p "version=Version: "
if not defined version (
    echo Version is required.
    exit /b 1
)

if exist dist rmdir /s /q dist
set "CGO_ENABLED=0"
set "TAR=%SystemRoot%\System32\tar.exe"

call :build windows amd64 win-amd64 epumb.exe || exit /b 1
call :build windows arm64 win-arm64 epumb.exe || exit /b 1
call :build linux amd64 linux-amd64 epumb || exit /b 1
call :build linux arm64 linux-arm64 epumb || exit /b 1
call :build darwin amd64 darwin-amd64 epumb || exit /b 1
call :build darwin arm64 darwin-arm64 epumb || exit /b 1

echo All builds completed successfully.
exit /b 0

:build
set "GOOS=%~1"
set "GOARCH=%~2"
set "target=%~3"
set "bin=%~4"
set "outdir=dist\%target%"

echo Building %target%...
go build -ldflags="-X main.version=%version% -s -w" -o "%outdir%\%bin%" . || exit /b 1
"%TAR%" -a -c -f "dist\epumb-%version%-%target%.zip" -C "%outdir%" "%bin%" || exit /b 1
rmdir /s /q "%outdir%" || exit /b 1
exit /b 0