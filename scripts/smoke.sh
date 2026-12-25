#!/bin/sh
set -eu

archive=$1
directory=$(mktemp -d)
trap 'rm -rf "$directory"' EXIT
tar -xzf "$archive" -C "$directory" --strip-components 1
cd "$directory"

./redelivery version
./redelivery run all --trace scenarios.json >recorded.txt
./redelivery verify scenarios.json | cmp - recorded.txt
./redelivery batch --jobs 100 --fault-rate 1 --lease 1s --policy keyed --trace batch.json |
  tee batch.txt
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
if command -v curl >/dev/null; then
  curl -fsS "$url" | grep -q '<title>Redelivery inspector</title>'
  curl -fsS "${url}trace.json" | cmp - scenarios.json
else
  wget -qO- "$url" | grep -q '<title>Redelivery inspector</title>'
  wget -qO- "${url}trace.json" | cmp - scenarios.json
fi
kill -INT "$inspector"
wait "$inspector"
echo 'release artifact passed'
