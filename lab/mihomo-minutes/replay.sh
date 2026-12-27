#!/usr/bin/env bash
set -euo pipefail

lab=$(cd -- "$(dirname -- "$0")" && pwd)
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
number=1
for patch in "$lab"/patches/*.patch; do
    printf -v prefix '%04d-' "$number"
    if [[ ! -f $patch || ${patch##*/} != "$prefix"* ]]; then
        echo "expected patch $prefix*.patch, got ${patch##*/}" >&2
        exit 1
    fi
    printf 'Applying %s\n' "${patch##*/}"
    git apply --check "$patch"
    git apply "$patch"
    number=$((number + 1))
done
build "$version-minute-stats" patched
mv -- "$scratch/original" "$scratch/patched" "$OUT/"
printf 'Built %s/original and %s/patched\n' "$OUT" "$OUT"
