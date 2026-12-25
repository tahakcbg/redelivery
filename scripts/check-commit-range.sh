#!/bin/sh
set -eu

message=$(mktemp)
trap 'rm -f "$message"' EXIT
commits=$(git rev-list --reverse --no-merges "$1")
for commit in $commits; do
  git log -1 --format=%B "$commit" >"$message"
  "$(dirname "$0")/check-commit-message.sh" "$message"
done
