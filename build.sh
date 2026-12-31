#!/bin/sh
# Собирает dist/pult.exe. Перед первым запуском выполните ./deps.sh.
set -eu
cd "$(dirname "$0")"
export GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-w64-mingw32-gcc-posix CXX=x86_64-w64-mingw32-g++-posix
go build -tags h264 -trimpath -ldflags '-s -w' -o dist/pult.exe .
sha256sum dist/pult.exe
