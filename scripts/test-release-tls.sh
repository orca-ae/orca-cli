#!/usr/bin/env bash
# Copyright The Orca Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

# Run after QEMU registration so the host can execute both staged binaries.
tag="${1:?usage: test-release-tls.sh TAG}"
for arch in amd64 arm64; do
  echo "Checking linux/${arch}"
  name="ork_${tag}_linux_${arch}"
  binary="$PWD/dist/docker/linux-${arch}/ork"
  tar -xOzf "dist/${name}.tar.gz" "${name}/ork" | cmp - "${binary}"
  ORK_BIN="${binary}" go test -count=1 -v ./tests/tls
done
