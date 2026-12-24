#!/bin/sh
set -e
gofmt -w .
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../ufi-bark .
cd ..
shasum -a 256 ufi-bark > BARK.SHA
