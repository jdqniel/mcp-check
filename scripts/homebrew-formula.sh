#!/usr/bin/env bash
# Print the Homebrew formula for a release, using the checksums next to its
# archives. usage: scripts/homebrew-formula.sh <version> [dir]
set -euo pipefail
version=${1:?usage: homebrew-formula.sh <version> [dir]}
dir=${2:-dist}

# source_for <label>: the url and sha256 lines for one archive
source_for() {
  local file=mcp-check-$version-$1.tar.gz sum
  read -r sum _ <"$dir/$file.sha256"
  [[ $sum =~ ^[0-9a-f]{64}$ ]] || { echo "bad checksum in $file.sha256" >&2; return 1; }
  printf '      url "https://github.com/jdqniel/mcp-check/releases/download/%s/%s"\n      sha256 "%s"' "$version" "$file" "$sum"
}
macos_arm=$(source_for macos-arm64)
macos_intel=$(source_for macos-x86_64)
linux_arm=$(source_for linux-arm64)
linux_intel=$(source_for linux-x86_64)

cat <<RUBY
class McpCheck < Formula
  desc "Contract tests, token budgets and a traffic inspector for MCP servers"
  homepage "https://github.com/jdqniel/mcp-check"
  version "${version#v}"
  license "MIT"

  on_macos do
    on_arm do
$macos_arm
    end
    on_intel do
$macos_intel
    end
  end

  on_linux do
    on_arm do
$linux_arm
    end
    on_intel do
$linux_intel
    end
  end

  def install
    bin.install "mcp-check"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/mcp-check --version")
  end
end
RUBY
