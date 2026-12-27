#!/bin/sh
set -eu

scripts=$(cd "$(dirname "$0")" && pwd)
dist=$(cd "${1:?usage: verify-release-test.sh DIRECTORY PLATFORM}" && pwd)
platform=$2
name=redelivery-$(echo "$platform" | tr / -)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failures=0
GOPATH=$(go env GOPATH)
GOMODCACHE=$(go env GOMODCACHE)
GOCACHE=$(go env GOCACHE)
export GOPATH GOMODCACHE GOCACHE

pack() {
  (cd "$work" && COPYFILE_DISABLE=1 tar --format ustar --no-recursion -cf - "$name" "$name/LICENSE" "$name/README.md" "$name/THIRD_PARTY_NOTICES.md" "$name/redelivery") 2>/dev/null |
    gzip -n >"$work/dist/$name.tar.gz"
}

checksum() {
  (cd "$work/dist" && if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz; else shasum -a 256 -- *.tar.gz; fi >SHA256SUMS)
}

expect() {
  if message=$("$scripts/verify-release.sh" "$work/dist" "$platform" 2>&1); then message=accepted; fi
  case $message in
    *"$2"*) ;;
    *)
      printf '%s: expected "%s", got "%s"\n' "$1" "$2" "$message" >&2
      failures=$((failures + 1))
      ;;
  esac
}

reset() {
  rm -rf "${work:?}/dist" "${work:?}/$name"
  mkdir "$work/dist"
  cp "$dist/$name.tar.gz" "$work/dist/"
  tar -xzf "$dist/$name.tar.gz" -C "$work"
  checksum
}

reset
expect 'untouched archive' accepted
echo >>"$work/dist/$name.tar.gz"
expect 'changed archive' FAILED
reset
cp "$work/dist/$name.tar.gz" "$work/dist/extra.tar.gz"
expect 'unexpected archive' 'exactly the archives'
reset
: >"$work/dist/SHA256SUMS"
expect 'missing checksum' 'SHA256SUMS does not list'
reset
printf 'not-a-checksum  %s.tar.gz\n' "$name" >"$work/dist/SHA256SUMS"
expect 'malformed checksum' 'malformed line'
reset
rm "$work/$name/THIRD_PARTY_NOTICES.md"
pack
checksum
expect 'missing notices' 'unexpected files'
reset
chmod 644 "$work/$name/redelivery"
pack
checksum
expect 'lost permission' 'unexpected modes'
reset
printf '%s/source.go' "$HOME" >>"$work/$name/redelivery"
pack
checksum
expect 'path below the home directory' 'that built it'
reset
HOME=/root
expect 'home directory that starts like a source file name' accepted

[ "$failures" -eq 0 ]
