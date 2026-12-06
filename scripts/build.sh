#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

MODULE="natunnel"
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
COMMIT="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo none)}"
BUILD_TS="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
LDFLAGS="-s -w -X ${MODULE}/internal/version.Version=${VERSION} -X ${MODULE}/internal/version.Commit=${COMMIT} -X ${MODULE}/internal/version.BuildTime=${BUILD_TS}"

mkdir -p dist

for os in darwin linux; do
  for arch in amd64 arm64; do
    for bin in server client; do
      out="dist/natunnel-${bin}-${os}-${arch}"
      echo "building ${out}"
      CGO_ENABLED=0 GOOS="${os}" GOARCH="${arch}" \
        go build -trimpath -ldflags "${LDFLAGS}" -o "${out}" "./cmd/${bin}"
    done
  done
done

echo "done"
ls -lh dist
