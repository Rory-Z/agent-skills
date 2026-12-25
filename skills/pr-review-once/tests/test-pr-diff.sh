#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TEST_DIR="$(mktemp -d)"
trap 'rm -rf "$TEST_DIR"' EXIT
export TMPDIR="$TEST_DIR/tmp" PATH="$TEST_DIR/bin:$PATH"
export URL=https://github.com/owner/repo/pull/7
mkdir -p "$TEST_DIR/bin" "$TMPDIR"
cat >"$TEST_DIR/bin/gh" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
  "pr view")
    if [[ -e "$TMPDIR/fetched" ]]; then
      [[ "$3" == "$URL" ]]
    else
      [[ "$*" == "pr view${TARGET:+ $TARGET} --json "* ]]
    fi
    state=OPEN fork=false branch=main count=1
    base=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
    head=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
    case "$MODE" in
      auth) exit 4 ;;
      closed) state=CLOSED ;;
      fork) fork=true ;;
      missing) count=2 ;;
      head) [[ ! -e "$TMPDIR/fetched" ]] || head=$base ;;
      base) [[ ! -e "$TMPDIR/fetched" ]] || base=$head ;;
      retarget) [[ ! -e "$TMPDIR/fetched" ]] || branch=release ;;
    esac
    printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$state" "$fork" "$URL" "$branch" "$base" "$head" "$count"
    ;;
  "pr diff")
    [[ "$3" == "$URL" ]]
    [[ "$MODE" != diff-auth ]] || exit 4
    touch "$TMPDIR/fetched"
    printf '%s\n' 'diff --git a/file b/file' '--- a/file' '+++ b/file' '@@ -1 +1 @@' '-old' '+remote'
    ;;
  *) exit 64 ;;
esac
SH
chmod +x "$TEST_DIR/bin/gh"

check_diff() {
  local output patch
  output="$(TARGET="$*" MODE=ok "$ROOT/scripts/pr-diff.sh" "$@")"
  patch="${output##*$'diff\t'}"
  [[ "$patch" == "$TMPDIR/"* ]]
  grep -Fxq '+remote' "$patch"
  rm "$patch" "$TMPDIR/fetched"
}

cd "$TEST_DIR"
check_diff "$URL"
git init -q -b unrelated dirty
cd dirty
echo staged >file
git add file
echo unstaged >file
check_diff 7 --repo owner/repo
check_diff 7
check_diff
[[ "$(git branch --show-current)" == unrelated && "$(git show :file)" == staged && "$(<file)" == unstaged ]]

for mode in auth diff-auth closed fork missing head base retarget; do
  rc=0
  TARGET="$URL" MODE="$mode" "$ROOT/scripts/pr-diff.sh" "$URL" >/dev/null 2>&1 || rc=$?
  case "$mode" in
    auth|diff-auth|closed|fork) [[ "$rc" == 1 && ! -e "$TMPDIR/fetched" ]] ;;
    missing) [[ "$rc" == 4 ]] ;;
    *) [[ "$rc" == 3 ]] ;;
  esac
  rm -f "$TMPDIR/fetched"
  [[ -z "$(ls -A "$TMPDIR")" ]]
done
