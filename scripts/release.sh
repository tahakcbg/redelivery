#!/bin/sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
if [ -n "$(git status --porcelain)" ]; then
  echo 'release refused: commit or remove these changes first' >&2
  git status --short >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git clone --quiet "$root" "$work/source"
git -C "$work/source" checkout --quiet --detach "$(git rev-parse HEAD)"
cd "$work/source"
make web
if [ -n "$(git status --porcelain)" ]; then
  echo 'release refused: building the inspector changed tracked files' >&2
  git status --short >&2
  exit 1
fi

committed=$(TZ=UTC git log -1 --date=format-local:%Y%m%d%H%M.%S --format=%cd)
if tar --version | grep -q bsdtar; then
  set_owner='--uid 0 --gid 0 --uname root --gname root'
else
  set_owner='--owner=root:0 --group=root:0'
fi
mkdir "$work/dist"
for platform in "$@"; do
  name=redelivery-$(echo "$platform" | tr / -)
  directory=$work/dist/$name
  mkdir "$directory"
  CGO_ENABLED=0 GOOS=${platform%/*} GOARCH=${platform#*/} \
    go build -trimpath -ldflags='-s -w' -o "$directory/redelivery" ./cmd/redelivery
  cp docs/binary-release.md "$directory/README.md"
  cp LICENSE THIRD_PARTY_NOTICES.md "$directory/"
  chmod 755 "$directory" "$directory/redelivery"
  chmod 644 "$directory/LICENSE" "$directory/README.md" "$directory/THIRD_PARTY_NOTICES.md"
  TZ=UTC touch -t "$committed" "$directory"/* "$directory"
  # shellcheck disable=SC2086
  (cd "$work/dist" && COPYFILE_DISABLE=1 tar --format ustar --no-recursion $set_owner -cf - \
    "$name" "$name/LICENSE" "$name/README.md" "$name/THIRD_PARTY_NOTICES.md" "$name/redelivery") | gzip -n >"$directory.tar.gz"
  rm -r "${directory:?}"
done

(cd "$work/dist" && if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz; else shasum -a 256 -- *.tar.gz; fi >SHA256SUMS)
scripts/verify-release.sh "$work/dist" "$@"
rm -rf "$root/dist"
mv "$work/dist" "$root/dist"
