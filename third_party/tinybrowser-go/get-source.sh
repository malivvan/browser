#!/bin/sh
# Materialize the full tinybrowser Rust workspace at the pinned commit into this
# directory (third_party/tinybrowser-go). Needs git, rsync, and network access to
# GitHub; run it from anywhere, e.g.:
#
#   sh third_party/tinybrowser-go/get-source.sh [workdir]
#
# The workdir defaults to /tmp/tinybrowser-clone. Nothing under
# browser/tinybrowser.wasm is touched.
set -eu

REPO="https://github.com/tinybrowser-dev/tinybrowser.git"
TAG="v0.0.17"
COMMIT="8fc78c86edd19e775af2bafad9759ddddc0c06ba"
DEST="$(cd "$(dirname "$0")" && pwd)"
WORK="${1:-/tmp/tinybrowser-clone}"

if [ ! -d "$WORK/.git" ]; then
    git clone "$REPO" "$WORK"
fi
git -C "$WORK" checkout "$COMMIT"
git -C "$WORK" submodule update --init --depth 1 --jobs 4 \
    third_party/blitz third_party/rquickjs third_party/html5ever
git -C "$WORK/third_party/rquickjs" submodule update --init --depth 1 sys/quickjs

# Copy the Rust workspace: manifests, toolchain pins, cargo config, wit, all
# crates, build scripts, the submodules the workspace patches in, docs, tools,
# licences. Excluded: .git, target/, node_modules/, the WPT corpus, lockfiles
# for JS deps, and image fixtures.
rsync -a \
    --exclude '.git' \
    --exclude '.gitmodules' \
    --exclude '.github/' \
    --exclude 'target/' \
    --exclude 'node_modules/' \
    --exclude 'third_party/wpt' \
    --exclude 'bun.lock' \
    --exclude 'package-lock.json' \
    --exclude '*.png' \
    --exclude '*.jpg' \
    --exclude '*.webp' \
    "$WORK"/ "$DEST"/

printf 'vendored tinybrowser %s at %s into %s\n' "$TAG" "$COMMIT" "$DEST"
