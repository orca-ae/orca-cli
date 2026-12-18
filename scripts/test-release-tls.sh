#!/usr/bin/env bash
# Copyright The Orca Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

# Run after a goreleaser snapshot build and QEMU registration, so the host can execute both linux binaries.
# Each linux archive's binary must be the binary goreleaser built (the one the image is built from), and that binary
# must pass the TLS tests.
version="$(jq -r .version dist/metadata.json)"
for arch in amd64 arm64; do
  echo "Checking linux/${arch}"
  name="ork_v${version}_linux_${arch}"
  binary="$(jq -r --arg a "${arch}" \
    '[.[] | select(.type == "Binary" and .goos == "linux" and .goarch == $a and .extra.ID == "ork")] | if length == 1 then .[0].path else error("expected one ork binary") end' \
    dist/artifacts.json)"
  binary="$(cd "$(dirname "${binary}")" && pwd)/$(basename "${binary}")"
  tar -xOzf "dist/${name}.tar.gz" "${name}/ork" | cmp - "${binary}"
  ORK_BIN="${binary}" go test -count=1 -v ./tests/tls
done
