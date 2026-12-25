#!/bin/sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
rm -rf dist
mkdir -p dist
[ -f internal/inspector/dist/index.html ] || {
  echo 'inspector assets are missing; run make web' >&2
  exit 1
}

for platform in "$@"; do
  name=redelivery-$(echo "$platform" | tr / -)
  mkdir "dist/$name"
  CGO_ENABLED=0 GOOS=${platform%/*} GOARCH=${platform#*/} \
    go build -trimpath -ldflags='-s -w' -o "dist/$name/redelivery" ./cmd/redelivery
  cp README.md THIRD_PARTY_NOTICES.md "dist/$name/"
  tar -czf "dist/$name.tar.gz" -C dist "$name"
  rm -r "dist/${name:?}"
done

cd dist
if command -v sha256sum >/dev/null; then
  sha256sum -- *.tar.gz >SHA256SUMS
else
  shasum -a 256 -- *.tar.gz >SHA256SUMS
fi
