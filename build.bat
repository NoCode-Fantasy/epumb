@echo off

set version=0.2.0

REM Build: Windows AMD64
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -ldflags="-X main.version=%version% -s -w" -o dist/win.amd64/epumb.exe .

REM Build: Windows ARM64
set GOOS=windows
set GOARCH=arm64
set CGO_ENABLED=0
go build -ldflags="-X main.version=%version% -s -w" -o dist/win.arm64/epumb.exe .



REM Build: Linux AMD64
set GOOS=linux
set GOARCH=amd64
set CGO_ENABLED=0
go build -ldflags="-X main.version=%version% -s -w" -o dist/linux.amd64/epumb .

REM Build: Linux ARM64
set GOOS=linux
set GOARCH=arm64
set CGO_ENABLED=0
go build -ldflags="-X main.version=%version% -s -w" -o dist/linux.arm64/epumb .



REM Build: macOS AMD64 (Intel)
set GOOS=darwin
set GOARCH=amd64
set CGO_ENABLED=0
go build -ldflags="-X main.version=%version% -s -w" -o dist/darwin.amd64/epumb .

REM Build: macOS ARM64 (Apple Silicon)
set GOOS=darwin
set GOARCH=arm64
set CGO_ENABLED=0
go build -ldflags="-X main.version=%version% -s -w" -o dist/darwin.arm64/epumb .
