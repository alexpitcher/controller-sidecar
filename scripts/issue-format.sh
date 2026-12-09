#!/usr/bin/env bash
# Checks that an issue body has the four sections every issue in this repository
# needs (AGENTS.md, .github/ISSUE_TEMPLATE). The body is read from standard input.
# Prints the missing section names, one per line, and exits 1 if any is missing.
set -u
body="$(cat)"
missing=0
for h in "Summary" "Steps to reproduce" "Expected" "Actual"; do
  if ! printf '%s\n' "$body" | grep -qE "^#{2,3} ${h}[[:space:]]*$"; then
    echo "$h"
    missing=1
  fi
done
exit "$missing"
