#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: pr-diff.sh [URL | NUMBER [--repo OWNER/REPO]]" >&2
  exit 64
}

case $# in
  0) ;;
  1) [[ $1 =~ ^[0-9]+$ || $1 == https://*/pull/* ]] || usage ;;
  3) [[ $1 =~ ^[0-9]+$ && $2 == --repo && -n $3 ]] || usage ;;
  *) usage ;;
esac

snapshot() {
  gh pr view "$@" --json state,isCrossRepository,url,baseRefName,baseRefOid,headRefOid,changedFiles \
    --jq '[.state,.isCrossRepository,.url,.baseRefName,.baseRefOid,.headRefOid,.changedFiles] | @tsv'
}

before=$(snapshot "$@") || exit 1
IFS=$'\t' read -r state fork url base_ref base head count <<<"$before"
if [[ $state != OPEN || $fork != false ]]; then
  echo "Expected an open same-repository PR, got $state (cross-repository: $fork)" >&2
  exit 1
fi
if [[ $url != https://*/pull/* || -z $base_ref || ! $base =~ ^[0-9a-f]{40}$ ||
      ! $head =~ ^[0-9a-f]{40}$ || ! $count =~ ^[0-9]+$ ]]; then
  echo "Incomplete PR metadata" >&2
  exit 1
fi
printf '%s\n' "$before"

# GitHub serves the live PR diff. Discard it if the target moved during the read.
patch=$(mktemp "${TMPDIR:-/tmp}/pr-diff.XXXXXXXX")
trap 'rm -f -- "$patch"' EXIT
gh pr diff "$url" --color never >"$patch" || exit 1
after=$(snapshot "$url") || exit 1
if [[ $before != "$after" ]]; then
  echo "PR changed during download: $after" >&2
  exit 3
fi
files=$(awk '/^diff --git / {n++} END {print n+0}' "$patch")
if [[ $files == 0 || $files != "$count" ]]; then
  echo "Empty or incomplete PR diff: received $files of $count files" >&2
  exit 4
fi
printf 'diff\t%s\n' "$patch"
trap - EXIT
