#!/bin/sh
#
# Replace a deployment's compose.yaml with the one on master, keeping the old
# one as compose.yaml.bak-<time>. Restarts nothing.
#
#   ./update-compose.sh [directory of compose.yaml, default: the current one]
set -eu

# The API, not raw.githubusercontent.com: that one serves a file up to 5 minutes
# old.
URL='https://api.github.com/repos/trick77/loom/contents/compose.yaml?ref=master'

cd -- "${1:-.}"

if [ ! -f compose.yaml ]; then
  printf 'no compose.yaml in %s\n' "$PWD" >&2
  exit 1
fi

# Master's file has no marker line: replacing would end the managed stack
# unnoticed.
if grep -q '^# ship-agent:' compose.yaml; then
  printf 'compose.yaml is managed by the ship agent, a deploy updates it; nothing replaced\n' >&2
  exit 1
fi

# In this directory: the check below reads its .env, and the move is atomic.
new=$(mktemp ./compose.yaml.new.XXXXXX)
trap 'rm -f "$new"' EXIT
trap 'exit 1' HUP INT TERM

# Takes over mode and owner; curl then only replaces the content.
cp -p compose.yaml "$new"
curl -fsSL --retry 3 --max-time 60 -H 'Accept: application/vnd.github.raw+json' -o "$new" "$URL"

if cmp -s compose.yaml "$new"; then
  printf 'compose.yaml is up to date\n'
  exit 0
fi

if ! docker compose -f "$new" config --quiet; then
  printf 'the new compose.yaml does not work with this .env, nothing replaced\n' >&2
  exit 1
fi

backup="compose.yaml.bak-$(date +%Y%m%d-%H%M%S)"
cp -p compose.yaml "$backup"
mv -f "$new" compose.yaml

diff -u "$backup" compose.yaml || true
printf '\ncompose.yaml replaced, the old one is %s/%s\n' "$PWD" "$backup"
printf 'apply it: docker compose pull && docker compose up -d\n'
