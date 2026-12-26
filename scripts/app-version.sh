#!/bin/sh
# Single source of truth for jijm CalVer versioning: YY.MMDD.R (e.g. 26.0105.1).
#
# - Official releases use R >= 1 (26.0105.1, 26.0105.2, ...), counted only
#   from published releases for that date — never from internal build counts.
# - Local / unreleased builds default to R = 0 (26.0105.0), which is a valid
#   three-part Apple CFBundleShortVersionString and always sorts before that
#   day's first official release (26.0105.1) and after yesterday's releases.
#
# Usage:
#   sh scripts/app-version.sh                      # JIJM_APP_VERSION or YY.MMDD.0
#   sh scripts/app-version.sh next [--stdin]       # next YY.MMDD.R (R >= 1) from tags
#   sh scripts/app-version.sh validate <version>   # validate YY.MMDD.R (R >= 0)
#   sh scripts/app-version.sh validate-release <v> # validate YY.MMDD.R (R >= 1)
#   sh scripts/app-version.sh build-number [ver]   # monotonic integer CFBundleVersion
#
# Environment:
#   JIJM_APP_VERSION   explicit version override (optional leading "v" stripped)
#   JIJM_VERSION_TZ    timezone for YY.MMDD (default: Asia/Shanghai)
#   JIJM_VERSION_DATE  explicit YY.MMDD override (for deterministic tests)
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
tz=${JIJM_VERSION_TZ:-Asia/Shanghai}

today_date() {
  if [ -n "${JIJM_VERSION_DATE:-}" ]; then
    if ! printf '%s' "$JIJM_VERSION_DATE" | grep -Eq '^[0-9]{2}\.(0[1-9]|1[0-2])(0[1-9]|[12][0-9]|3[01])$'; then
      echo "app-version: invalid JIJM_VERSION_DATE: $JIJM_VERSION_DATE (want YY.MMDD, e.g. 26.0105)" >&2
      exit 1
    fi
    printf '%s\n' "$JIJM_VERSION_DATE"
    return
  fi
  TZ="$tz" date '+%y.%m%d'
}

strip_v() {
  printf '%s' "$1" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//; s/^v//'
}

validate_version() {
  v=$(strip_v "$1")
  mode=${2:-any}
  if [ "$mode" = "release" ]; then
    pattern='^[0-9]{2}\.(0[1-9]|1[0-2])(0[1-9]|[12][0-9]|3[01])\.[1-9][0-9]*$'
  else
    pattern='^[0-9]{2}\.(0[1-9]|1[0-2])(0[1-9]|[12][0-9]|3[01])\.(0|[1-9][0-9]*)$'
  fi
  if ! printf '%s' "$v" | grep -Eq "$pattern"; then
    if [ "$mode" = "release" ]; then
      echo "app-version: invalid release version '$1' (want YY.MMDD.R with R >= 1, e.g. 26.0105.1)" >&2
    else
      echo "app-version: invalid version '$1' (want YY.MMDD.R, e.g. 26.0105.1)" >&2
    fi
    exit 1
  fi
  # Reject impossible calendar dates (e.g. 0230, 0431).
  mmdd=${v#*.}
  mmdd=${mmdd%%.*}
  mm=$(printf '%s' "$mmdd" | cut -c1-2)
  dd=$(printf '%s' "$mmdd" | cut -c3-4)
  case "$mm" in
    02)
      if [ "$dd" -gt 29 ]; then
        echo "app-version: invalid calendar date in version '$1'" >&2
        exit 1
      fi
      ;;
    04|06|09|11)
      if [ "$dd" -gt 30 ]; then
        echo "app-version: invalid calendar date in version '$1'" >&2
        exit 1
      fi
      ;;
  esac
  printf '%s\n' "$v"
}

next_release() {
  use_stdin=0
  tags_file=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --stdin)
        use_stdin=1
        shift
        ;;
      --tags-file)
        shift
        if [ $# -eq 0 ]; then
          echo "app-version: --tags-file requires a path" >&2
          exit 2
        fi
        tags_file=$1
        shift
        ;;
      *)
        echo "app-version: unknown option for next: $1" >&2
        exit 2
        ;;
    esac
  done

  prefix=$(today_date)
  if [ "$use_stdin" -eq 1 ]; then
    tags=$(cat)
  elif [ -n "$tags_file" ]; then
    tags=$(cat "$tags_file")
  else
    tags=$(git -C "$root" tag -l "v${prefix}.*" 2>/dev/null || true)
  fi

  max_r=$(printf '%s\n' "$tags" | awk -v prefix="$prefix" '
    BEGIN { max = 0 }
    {
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", $0)
      sub(/^v/, "", $0)
      if (index($0, prefix ".") == 1) {
        rest = substr($0, length(prefix) + 2)
        if (rest ~ /^[1-9][0-9]*$/) {
          n = rest + 0
          if (n > max) max = n
        }
      }
    }
    END { print max }
  ')
  printf '%s.%d\n' "$prefix" "$((max_r + 1))"
}

build_number() {
  if [ $# -gt 0 ] && [ -n "$1" ]; then
    v=$(validate_version "$1" any)
  elif [ -n "${JIJM_APP_VERSION:-}" ]; then
    v=$(validate_version "$JIJM_APP_VERSION" any)
  else
    v="$(today_date).0"
  fi
  yy=${v%%.*}
  rest=${v#*.}
  mmdd=${rest%%.*}
  r=${rest#*.}
  date_int=$(printf '%s%s' "$yy" "$mmdd" | sed 's/^0*//')
  [ -n "$date_int" ] || date_int=0
  printf '%s%03d\n' "$date_int" "$r"
}

cmd=${1:-current}
case "$cmd" in
  current)
    if [ -n "${JIJM_APP_VERSION:-}" ]; then
      validate_version "$JIJM_APP_VERSION" any
    else
      printf '%s.0\n' "$(today_date)"
    fi
    ;;
  next)
    shift
    next_release "$@"
    ;;
  validate)
    shift
    if [ $# -ne 1 ]; then
      echo "usage: app-version.sh validate <version>" >&2
      exit 2
    fi
    validate_version "$1" any >/dev/null
    ;;
  validate-release)
    shift
    if [ $# -ne 1 ]; then
      echo "usage: app-version.sh validate-release <version>" >&2
      exit 2
    fi
    validate_version "$1" release >/dev/null
    ;;
  build-number)
    shift
    build_number "${1:-}"
    ;;
  *)
    echo "usage: app-version.sh [current|next|validate|validate-release|build-number]" >&2
    exit 2
    ;;
esac
