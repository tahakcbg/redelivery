#!/bin/sh
set -eu

check=$(dirname "$0")/check-commit-message.sh
message=$(mktemp)
trap 'rm -f "$message"' EXIT
failures=0

expect() {
  printf '%b' "$2" >"$message"
  if "$check" "$message" 2>/dev/null; then actual=accept; else actual=reject; fi
  if [ "$actual" != "$1" ]; then
    printf 'expected %s: %s\n' "$1" "$2" >&2
    failures=$((failures + 1))
  fi
}

expect accept 'feat(queue): persist claims\n'
expect accept 'feat(trace)!: rename event kinds\n\nBREAKING CHANGE: version 1 files need migration.\n'
expect accept 'feat(trace)!: rename event kinds\n\nKinds follow the lanes.\n\nBREAKING CHANGE: version 1 files need migration.\n'
expect reject 'feat(trace)!: rename event kinds\n'
expect reject 'feat(trace)!: rename event kinds\n\nVersion 1 files need migration.\n'
expect reject 'feat(trace)!: rename event kinds\n\nBREAKING CHANGE:\n'
expect reject 'feat(trace)!: rename event kinds\n\nBREAKING CHANGE version 1 files need migration.\n'
expect reject 'feat(trace)!: rename event kinds\n\nbreaking change: version 1 files need migration.\n'
expect reject 'feat(trace)!: rename event kinds\nBREAKING CHANGE: version 1 files need migration.\n'
expect reject 'feat(trace): rename event kinds\n\nBREAKING CHANGE: version 1 files need migration.\n'
expect accept 'docs(trace): explain why kinds end with !: as text\n'
expect accept 'fix(http-client): disable connection reuse\n'
expect reject 'feat: persist claims\n'
expect reject 'feature(queue): persist claims\n'
expect reject 'feat(Queue): persist claims\n'
expect reject 'feat(queue): persist claims.\n'
expect reject 'feat(queue): added claims\n'
expect reject 'fix(queue): misc\n'
expect reject 'feat(queue): persist claims\nbody without separator\n'
expect reject 'feat(queue): persist claims \0360\0237\0216\0211\n'
expect reject 'feat(queue): persist every claim with a token, a lease and one more long clause\n'
expect reject '\n'

[ "$failures" -eq 0 ]
