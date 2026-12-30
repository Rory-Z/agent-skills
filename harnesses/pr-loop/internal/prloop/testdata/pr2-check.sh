#!/bin/bash
set -euo pipefail
cd skills/pr-review-loop
bash tests/test-wait-for-head.sh
later=0
bash tests/later.sh || later=$?

# Exercise mixed read outcomes without sleeping or contacting GitHub.
mkdir bin
export PATH="$PWD/bin:$PATH"
cat >bin/sleep <<'SH'
#!/bin/bash
echo "$*" >>delays
SH
cat >bin/gh <<'SH'
#!/bin/bash
set -eu
n=$(($(<reads) + 1))
echo "$n" >reads
case "$MODE:$n" in
  invalid:[123]|mixed:2|reset:1|reset:4) echo UNKNOWN ;;
  mixed:1|reset:2|reset:5) exit 1 ;;
  mixed:3) echo OPEN ;;
  reset:3) printf 'OPEN\told-head\n' ;;
  reset:6|warning:1)
    if [[ $MODE == warning ]]; then echo diagnostic >&2; fi
    printf 'OPEN\tnew-head\n' ;;
  *) echo CLOSED ;;
esac
SH
chmod +x bin/gh bin/sleep

poll() {
  echo 0 >reads
  : >delays
  rc=0
  MODE=$1 scripts/wait-for-head.sh owner/repo 7 old-head >out 2>err || rc=$?
}
failed_three() {
  [[ $rc == 2 && $(<reads) == 3 && ! -s out && $(<delays) == $'600\n600' ]] &&
    grep -Fq 'GitHub read failed three times' err
}
poll invalid
if [[ $later == 1 && $rc == 0 && $(<reads) == 4 && $(<out) == $'closed\tCLOSED' ]]; then
  echo fourth-read
  exit 42
fi
failed_three || { echo invalid; exit 42; }
[[ $later == 0 ]]
poll mixed
failed_three || { echo mixed; exit 42; }
poll reset
[[ $rc == 0 && $(<reads) == 6 && $(<out) == $'head\tnew-head' && $(<delays) == $'600\n600\n600\n600\n600' ]] || { echo reset; exit 42; }
poll warning
[[ $rc == 0 && $(<reads) == 1 && $(<out) == $'head\tnew-head' && ! -s delays ]] || { echo warning; exit 42; }
echo passed
