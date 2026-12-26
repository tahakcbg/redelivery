#!/bin/sh
set -eu

archive=$1
directory=$(mktemp -d)
inspector=
trap '[ -z "$inspector" ] || kill "$inspector" || :; rm -rf "$directory"' EXIT
tar -xzf "$archive" -C "$directory" --strip-components 1
cd "$directory"

host=$(uname -m)
if [ "$(uname -s)" = Darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then
  host=arm64
fi
case $host in aarch64) host=arm64 ;; x86_64) host=amd64 ;; esac
version=$(./redelivery version)
execution=translated
case $version in *"/$host)"*) execution=native ;; esac
grep -Eqs 'VirtualApple|QEMU' /proc/cpuinfo && execution=translated
echo "$version, $execution"

./redelivery run all --trace scenarios.json >recorded.txt
./redelivery verify scenarios.json | cmp - recorded.txt
./redelivery batch --jobs 100 --fault-rate 1 --lease 1s --policy keyed --trace batch.json >batch.txt
cat batch.txt
./redelivery verify batch.json | cmp - batch.txt
grep -Eq '^duplicated requests +0 ' batch.txt
grep -Eq '^missing records +0$' batch.txt

./redelivery inspect scenarios.json >inspector.txt &
inspector=$!
attempts=0
until url=$(grep -Eo 'http://127\.0\.0\.1:[0-9]+/' inspector.txt); do
  attempts=$((attempts + 1))
  [ "$attempts" -lt 100 ] || {
    echo 'inspector did not start' >&2
    exit 1
  }
  sleep 0.1
done
fetch() {
  if command -v curl >/dev/null; then curl -fsS "$1"; else wget -qO- "$1"; fi
}
fetch "$url" >page.html
grep -q '<title>Redelivery inspector</title>' page.html
grep -Eo 'assets/[A-Za-z0-9_-]+\.(js|css)' page.html | sort -u >assets.txt
[ "$(wc -l <assets.txt)" -eq 2 ]
while read -r asset; do
  fetch "$url$asset" >asset
  [ "$(wc -c <asset)" -gt 1000 ]
done <assets.txt
fetch "${url}trace.json" | cmp - scenarios.json
kill -INT "$inspector"
wait "$inspector"
inspector=
echo "release artifact passed, $execution execution"
