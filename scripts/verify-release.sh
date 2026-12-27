#!/bin/sh
set -eu

usage='usage: verify-release.sh DIRECTORY PLATFORM...'
dist=$(cd "${1:?$usage}" && pwd)
shift
[ $# -gt 0 ] || { echo "$usage" >&2 && exit 1; }
cd "$(dirname "$0")/.."
revision=$(git rev-parse HEAD)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
  printf 'release check failed: %s\n' "$1" >&2
  exit 1
}

embeds() {
  size=$(wc -c <"$2")
  start=$(head -n 1 "$2" | cut -c 1-60)
  grep -aboF -- "$start" "$1" | cut -d : -f 1 | while read -r offset; do
    tail -c "+$((offset + 1))" "$1" | head -c "$size" | cmp -s - "$2" && echo found
  done | grep -q found
}

[ -f internal/inspector/dist/index.html ] || fail 'build the inspector first, with make web'
for platform in "$@"; do
  printf 'redelivery-%s.tar.gz\n' "$(echo "$platform" | tr / -)"
done | sort >"$work/expected"
(cd "$dist" && ls) | grep -v '^SHA256SUMS$' | sort | cmp -s "$work/expected" - ||
  fail "the directory does not hold exactly the archives for $*"
awk '{ print $2 }' "$dist/SHA256SUMS" | sort | cmp -s "$work/expected" - ||
  fail 'SHA256SUMS does not list exactly the archives'
grep -Evq '^[0-9a-f]{64}  ' "$dist/SHA256SUMS" && fail 'SHA256SUMS has a malformed line'
(cd "$dist" && if command -v sha256sum >/dev/null; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi) >"$work/sums" ||
  fail "$(cat "$work/sums")"

for platform in "$@"; do
  name=redelivery-$(echo "$platform" | tr / -)
  archive=$dist/$name.tar.gz
  printf '%s\n' "$name/" "$name/LICENSE" "$name/README.md" "$name/THIRD_PARTY_NOTICES.md" "$name/redelivery" >"$work/layout"
  tar -tzf "$archive" | cmp -s "$work/layout" - || fail "$name has unexpected files"
  tar -tvzf "$archive" | awk '{ print $1 }' >"$work/modes"
  printf '%s\n' drwxr-xr-x -rw-r--r-- -rw-r--r-- -rw-r--r-- -rwxr-xr-x | cmp -s - "$work/modes" || fail "$name has unexpected modes"
  tar -tvzf "$archive" | grep -vq root && fail "$name names the account that built it"
  tar -xzf "$archive" -C "$work"

  cmp -s docs/binary-release.md "$work/$name/README.md" || fail "the README in $name differs from docs/binary-release.md"
  cmp -s LICENSE "$work/$name/LICENSE" || fail "the LICENSE in $name differs from the repository"
  cmp -s THIRD_PARTY_NOTICES.md "$work/$name/THIRD_PARTY_NOTICES.md" || fail "the THIRD_PARTY_NOTICES.md in $name differs from the repository"
  grep -Eo '\]\([^)#]+' "$work/$name/README.md" | sed 's/^](//' | grep -Ev '^https?://' | while read -r link; do
    [ -e "$work/$name/$link" ] || fail "the README of $name links to $link, which is not in the archive"
  done

  binary=$work/$name/redelivery
  go version -m "$binary" >"$work/build"
  while read -r setting; do
    grep -Fq "$(printf '\tbuild\t%s' "$setting")" "$work/build" || fail "$name was not built with $setting"
  done <<SETTINGS
vcs.revision=$revision
vcs.modified=false
GOOS=${platform%/*}
GOARCH=${platform#*/}
CGO_ENABLED=0
-trimpath=true
SETTINGS
  grep -aFq "${HOME%/}/" "$binary" && fail "$name contains a path from the machine that built it"
  find internal/inspector/dist -type f ! -name .gitkeep | while read -r asset; do
    embeds "$binary" "$asset" || fail "$name does not embed the current $asset"
  done
  echo "$name: archive, license, notices, README, assets and revision $revision verified"
done
