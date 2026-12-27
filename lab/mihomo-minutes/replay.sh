#!/usr/bin/env bash
set -euo pipefail

lab=$(cd -- "$(dirname -- "$0")" && pwd)
patches=("$lab"/patches/{0001-ledger,0002-trackers,0003-epochs,0004-route}.patch)
for patch in "${patches[@]}"; do
    if [[ ! -f $patch ]]; then
        echo "missing patch ${patch##*/}" >&2
        exit 1
    fi
done
shopt -s dotglob
found=("$lab"/patches/*.patch)
if (( ${#found[@]} != ${#patches[@]} )); then
    echo "unexpected extra patch in $lab/patches" >&2
    exit 1
fi
work="$lab/../../.superpowers/sdd/2026-12-27-mihomo-minute-stats"
mkdir -p -- "$work"
OUT=${OUT:-$(mktemp -d "$work/build.XXXXXXXX")}
mkdir -p -- "$OUT"
OUT=$(cd -- "$OUT" && pwd)
scratch=$(mktemp -d "$work/replay.XXXXXXXX")
trap 'rm -rf -- "$scratch"' EXIT

version=v1.19.19
sha=11000dccd77625ce31a54ccbeb053a539c5a5631
git clone --depth 1 --branch "$version" https://github.com/MetaCubeX/mihomo.git "$scratch/core"
cd "$scratch/core"
head=$(git rev-parse HEAD)
if [[ $head != "$sha" ]]; then
    echo "expected $sha, got $head" >&2
    exit 1
fi
printf 'Mihomo %s %s\n' "$version" "$head"
export GOEXPERIMENT='' GOTOOLCHAIN=go1.23.12 GOWORK=off
go version
build() {
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags with_gvisor -trimpath \
        -ldflags "-X github.com/metacubex/mihomo/constant.Version=$1" -o "$scratch/$2" .
}
build "$version" original
for patch in "${patches[@]}"; do
    printf 'Applying %s\n' "${patch##*/}"
    git apply --check "$patch"
    git apply "$patch"
done
build "$version-minute-stats" patched
mv -- "$scratch/original" "$scratch/patched" "$OUT/"
printf 'Built %s/original and %s/patched\n' "$OUT" "$OUT"
