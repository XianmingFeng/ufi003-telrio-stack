#!/bin/sh
set -e
gofmt -w main.go
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../ufi-web .
cd ..
shasum -a 256 ufi-web > WEB.SHA
