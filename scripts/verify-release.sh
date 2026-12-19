#!/usr/bin/env bash
# Run on Linux against a downloaded release. Derive names from the build
# matrix so a truncated checksums.txt cannot silently drop a platform.
set -euo pipefail
export LC_ALL=C
version="${1#v}"
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][a-zA-Z0-9.-]+)?$ ]]; then
  echo "Invalid release version: $version" >&2
  exit 1
fi
cd "$2"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for os in darwin linux windows; do
  for arch in amd64 arm64; do
    base="lazyadb_${version}_${os}_${arch}"
    archive="$base.tar.gz"
    if [[ "$os" == windows ]]; then archive="$base.zip"; fi
    sha256sum -- "$archive" >> "$tmp/computed"
  done
done
sort checksums.txt > "$tmp/manifest"
sort "$tmp/computed" > "$tmp/sorted"
diff -u "$tmp/manifest" "$tmp/sorted"

for os in darwin linux windows; do
  for arch in amd64 arm64; do
    base="lazyadb_${version}_${os}_${arch}"
    if [[ "$os" == windows ]]; then
      archive="$base.zip"
      unzip -tq "$archive"
      unzip -p "$archive" lazyadb.exe > "$tmp/binary"
    else
      archive="$base.tar.gz"
      tar -xOzf "$archive" lazyadb > "$tmp/binary"
    fi
    # Inspect Go's embedded build settings without running downloaded code.
    go version -m "$tmp/binary" > "$tmp/settings"
    if ! grep -Fxq $'\tbuild\t'"GOOS=$os" "$tmp/settings" ||
       ! grep -Fxq $'\tbuild\t'"GOARCH=$arch" "$tmp/settings"; then
        echo "$archive does not contain a $os/$arch binary" >&2
        exit 1
    fi
    echo "Checked $archive"
  done
done
