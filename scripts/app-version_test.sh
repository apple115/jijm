#!/bin/sh
# Self-test for scripts/app-version.sh CalVer (YY.MMDD.R) semantics.
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
script="$root/scripts/app-version.sh"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_eq() {
  got=$1
  want=$2
  desc=$3
  if [ "$got" != "$want" ]; then
    fail "$desc: got '$got', want '$want'"
  fi
}

assert_ok() {
  desc=$1
  shift
  if ! "$@" >/dev/null 2>&1; then
    fail "$desc: expected success for: $*"
  fi
}

assert_fail() {
  desc=$1
  shift
  if "$@" >/dev/null 2>&1; then
    fail "$desc: expected failure for: $*"
  fi
}

# 1. Default local build version is YY.MMDD.0
got=$(JIJM_APP_VERSION="" JIJM_VERSION_DATE="26.0105" sh "$script")
assert_eq "$got" "26.0105.0" "default local version"

# 2. Explicit JIJM_APP_VERSION override (with and without leading v)
got=$(JIJM_APP_VERSION="26.0105.1" sh "$script")
assert_eq "$got" "26.0105.1" "explicit override"

got=$(JIJM_APP_VERSION="v26.1225.2" sh "$script")
assert_eq "$got" "26.1225.2" "explicit override strips v"

# 3. Auto-increment next release R for today (independent of internal build count)
got=$(printf '' | JIJM_VERSION_DATE="26.0105" sh "$script" next --stdin)
assert_eq "$got" "26.0105.1" "first release of day"

got=$(printf 'v0.1.1-preview.8\napp-latest\nhost-latest\nv26.0104.9\n' | JIJM_VERSION_DATE="26.0105" sh "$script" next --stdin)
assert_eq "$got" "26.0105.1" "ignores older dates and rolling/legacy tags"

got=$(printf 'v26.0105.1\n' | JIJM_VERSION_DATE="26.0105" sh "$script" next --stdin)
assert_eq "$got" "26.0105.2" "second release of day"

got=$(printf 'v26.0105.1\nv26.0105.2\nv26.0105.9\nv26.0105.10\n' | JIJM_VERSION_DATE="26.0105" sh "$script" next --stdin)
assert_eq "$got" "26.0105.11" "numeric max above 9"

# 4. Validation rules
assert_ok "valid release 26.0105.1" sh "$script" validate-release 26.0105.1
assert_ok "valid release v26.1225.2" sh "$script" validate-release v26.1225.2
assert_ok "valid local 26.0105.0" sh "$script" validate 26.0105.0
assert_fail "reject .0 for release" sh "$script" validate-release 26.0105.0
assert_fail "reject unpadded MMDD 26.105.1" sh "$script" validate 26.105.1
assert_fail "reject padded R 26.0105.01" sh "$script" validate 26.0105.01
assert_fail "reject invalid month 26.1305.1" sh "$script" validate 26.1305.1
assert_fail "reject Feb 30" sh "$script" validate 26.0230.1
assert_fail "reject Apr 31" sh "$script" validate 26.0431.1
assert_fail "reject legacy semver" sh "$script" validate 0.1.1-preview.1

# 5. Monotonic integer CFBundleVersion (build-number) for iOS/iPadOS
assert_eq "$(sh "$script" build-number 26.0105.1)" "260105001" "build-number 26.0105.1"
assert_eq "$(sh "$script" build-number 26.0105.2)" "260105002" "build-number 26.0105.2"
assert_eq "$(sh "$script" build-number 26.0105.12)" "260105012" "build-number 26.0105.12"
assert_eq "$(sh "$script" build-number 26.1226.0)" "261226000" "build-number 26.1226.0"

echo "PASS: app-version.sh CalVer tests"
