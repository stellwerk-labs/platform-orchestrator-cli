#!/usr/bin/env bash
# Build the independently scanned Cosign source closure for the recovery runner.
set -euo pipefail
umask 077
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
workspace="$(realpath -m "${1:?new build workspace required}")"
root_patch="$root/scripts/recover-v2.6.1-cosign.patch"
printf '3480a09e4da59ac893d46673045fa9d8ff055c70740bd8def3708f7b16024af8  %s\n' "$root_patch" | sha256sum --check --strict --quiet
export GOTOOLCHAIN=local GOWORK=off GOENV=off CGO_ENABLED=0 GOOS=linux GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org
unset GOFLAGS GOEXPERIMENT GOPRIVATE GONOSUMDB GONOPROXY
test "$(go env GOVERSION)" = go1.27.5
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64) export GOARCH=amd64 GOAMD64=v1; expected=a6867bd90e775390cd5a102472b72b9b37f035f6454ed6ff00518651ee5583e4 ;;
  Linux/aarch64) export GOARCH=arm64 GOARM64=v8.0; expected=d20ccedce858453f9ed8093c8e9fa8537f213306e4f68d96911682736d4180b2 ;;
  *) exit 1 ;;
esac
mkdir "$workspace"
git init -q "$workspace/src"
git -C "$workspace/src" fetch --no-tags --depth=1 https://github.com/sigstore/cosign.git refs/tags/v3.1.6:refs/tags/v3.1.6
test "$(git -C "$workspace/src" rev-parse refs/tags/v3.1.6)" = 859cd19d53aa3ad500ece5640efdc577e6243afb
git -C "$workspace/src" checkout --detach refs/tags/v3.1.6
test "$(git -C "$workspace/src" rev-parse HEAD)" = 252f10a80ba871152a12e5ee324ad1e02c85d079
test "$(git -C "$workspace/src" rev-parse 'HEAD^{tree}')" = 077de8e2ed718c86ce9b4b7a679e81e1857f3116
git -C "$workspace/src" apply --check "$root_patch"
git -C "$workspace/src" apply "$root_patch"
(cd "$workspace/src" && go build -mod=readonly -trimpath -ldflags=-w -o "$workspace/cosign" ./cmd/cosign)
printf '%s  %s\n' "$expected" "$workspace/cosign" | sha256sum --check --strict --quiet
chmod 0555 "$workspace/cosign"
