#!/usr/bin/env bash
# Build the release archives, their checksums and the Homebrew formula.
# usage: scripts/build-release.sh <version> [outdir]
set -euo pipefail
version=${1:?usage: build-release.sh <version> [outdir]}
out=${2:-dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")/.."

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export CGO_ENABLED=0 COPYFILE_DISABLE=1 # no macOS metadata files in the archives

for target in darwin/arm64/macos-arm64 darwin/amd64/macos-x86_64 linux/arm64/linux-arm64 linux/amd64/linux-x86_64; do
  IFS=/ read -r goos goarch label <<<"$target"
  name=mcp-check-$version-$label
  mkdir "$work/$name"
  GOOS=$goos GOARCH=$goarch go build -trimpath \
    -ldflags "-s -w -X github.com/jdqniel/mcp-check/internal/cli.Version=$version" \
    -o "$work/$name/mcp-check" ./cmd/mcp-check
  cp LICENSE README.md "$work/$name/"
  tar -czf "$out/$name.tar.gz" -C "$work" "$name"
  (cd "$out" && shasum -a 256 "$name.tar.gz" >"$name.tar.gz.sha256")
  echo "built $name.tar.gz"
done

scripts/homebrew-formula.sh "$version" "$out" >"$out/mcp-check.rb"
