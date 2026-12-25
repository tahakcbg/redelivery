#!/bin/sh
set -eu

subject=$(sed -n '1p' "$1")
separator=$(sed -n '2p' "$1")
types='feat|fix|perf|refactor|test|docs|build|ci|style|chore|revert'

fail() {
  printf 'commit message rejected: %s\n  %s\n' "$1" "$subject" >&2
  exit 1
}

printf '%s\n' "$subject" | LC_ALL=C grep -Eq "^($types)\([a-z0-9]+(-[a-z0-9]+)*\)!?: [^ ].*$" ||
  fail 'use type(scope): imperative description'
[ "$(printf '%s' "$subject" | wc -m)" -le 72 ] || fail 'subject exceeds 72 characters'
case $subject in *.) fail 'subject ends with a period' ;; esac
printf '%s' "$subject" | LC_ALL=C grep -q '[^ -~]' && fail 'subject contains non-ASCII characters'
description=${subject#*: }
printf '%s\n' "$description" | grep -Eiq '^(update|updates|changes|misc|stuff|wip|fixes|cleanup)$' &&
  fail 'description is too vague'
printf '%s\n' "$description" | grep -Eq '^(added|adds|adding|fixed|fixes|fixing|updated|updates|updating|removed|removes|removing|changed|changes|changing) ' &&
  fail 'use the imperative mood'
case $separator in '' | '#'*) ;; *) fail 'separate the subject and body with a blank line' ;; esac
