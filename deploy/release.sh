#!/usr/bin/env bash
# Builds and signs the agent binaries into deploy/release/.
#   deploy/release.sh <version> <path/to/release.key>
set -euo pipefail
[ $# = 2 ] || { echo "usage: $0 <version like 1.0.0> <release.key>" >&2; exit 2; }
key=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
cd "$(dirname "$0")/.."
out=deploy/release
mkdir -p "$out"
for arch in amd64 arm64; do
	GOOS=linux GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X monitor/internal/agent.Version=$1" \
		-o "$out/agent-linux-$arch" ./cmd/agent
done
go run ./cmd/release sign "$key" "$out/agent-linux-amd64" "$out/agent-linux-arm64"
cp "$(dirname "$key")/release.pub" "$out/release.pub"
echo "Signed release $1 in $out"
