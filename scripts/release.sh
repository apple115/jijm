#!/bin/sh
# Cut or trigger a CalVer (YY.MMDD.R, e.g. 26.0105.1) release for jijm across
# macOS, iOS/iPadOS, and Linux/macOS host.
#
# By default, inspects published releases on the release repo and local/remote
# tags to compute today's next sequence number (R = 1 for the first release of
# the day, 2 for the second, regardless of how many internal builds ran), then
# dispatches .github/workflows/release.yml.
#
# Usage:
#   sh scripts/release.sh [options]
#
# Options:
#   --dry-run                  Print the resolved version and plan without releasing
#   --version <YY.MMDD.R>      Explicit release version (default: auto-next for today)
#   --targets <target>         all (default), macos, ios, host, or windows
#   --ios-distribution <mode>  auto (default), unsigned, ad-hoc, development, app-store
#   --testflight               Upload signed iOS/iPadOS IPA to TestFlight
#   --tag                      Create and push git tag v<version> instead of workflow_dispatch
#   --repo <owner/repo>        Release repository (default: apple115/jijm-releases)
#   -h, --help                 Show this help
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

dry_run=0
use_tag=0
explicit_version=""
targets="all"
ios_distribution="auto"
upload_testflight="false"
release_repo=${JIJM_RELEASE_REPO:-apple115/jijm-releases}

usage() {
  sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run)
      dry_run=1
      shift
      ;;
    --tag)
      use_tag=1
      shift
      ;;
    --version)
      shift
      explicit_version=${1:?--version requires a value}
      shift
      ;;
    --targets)
      shift
      targets=${1:?--targets requires a value}
      shift
      ;;
    --ios-distribution)
      shift
      ios_distribution=${1:?--ios-distribution requires a value}
      shift
      ;;
    --testflight)
      upload_testflight="true"
      shift
      ;;
    --repo)
      shift
      release_repo=${1:?--repo requires a value}
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "release: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$targets" in
  all|macos|ios|host|windows) ;;
  *)
    echo "release: invalid --targets '$targets' (want all, macos, ios, host, or windows)" >&2
    exit 2
    ;;
esac

case "$ios_distribution" in
  auto|unsigned|ad-hoc|development|app-store) ;;
  *)
    echo "release: invalid --ios-distribution '$ios_distribution'" >&2
    exit 2
    ;;
esac

collect_existing_tags() {
  if command -v gh >/dev/null 2>&1; then
    gh release list --repo "$release_repo" --limit 1000 --json tagName,isDraft \
      --jq '.[] | select(.isDraft | not) | .tagName' 2>/dev/null || true
  fi
  git tag -l 'v[0-9][0-9].[0-9][0-9][0-9][0-9].*' 2>/dev/null || true
}

if [ -n "$explicit_version" ]; then
  version=$(printf '%s' "$explicit_version" | sed 's/^v//')
  sh "$root/scripts/app-version.sh" validate-release "$version"
else
  version=$(collect_existing_tags | sh "$root/scripts/app-version.sh" next --stdin)
fi

tag="v${version}"
build_number=$(sh "$root/scripts/app-version.sh" build-number "$version")
branch=$(git rev-parse --abbrev-ref HEAD)
commit=$(git rev-parse --short HEAD)

echo "Version:          $version ($tag)"
echo "iOS build number: $build_number"
echo "Targets:          $targets"
echo "iOS distribution: $ios_distribution (TestFlight: $upload_testflight)"
echo "Release repo:     $release_repo"
echo "Source:           $branch @ $commit"

if [ "$dry_run" -eq 1 ]; then
  echo "Dry run — no release triggered."
  exit 0
fi

if [ "$use_tag" -eq 1 ]; then
  if [ "$targets" != "all" ] || [ "$ios_distribution" != "auto" ] || [ "$upload_testflight" = "true" ]; then
    echo "release: --tag always runs the full release workflow with default options; drop --tag to pass custom inputs" >&2
    exit 2
  fi
  if [ -n "$(git status --porcelain)" ]; then
    echo "release: working tree has uncommitted changes; commit or stash before tagging" >&2
    exit 1
  fi
  if git rev-parse -q --verify "refs/tags/$tag" >/dev/null 2>&1; then
    echo "release: tag $tag already exists locally" >&2
    exit 1
  fi
  git tag -a "$tag" -m "Release $tag"
  git push origin "$tag"
  echo "Pushed tag $tag — release.yml will build and publish $version."
  exit 0
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "release: gh CLI is required for workflow_dispatch (or use --tag)" >&2
  exit 1
fi

gh workflow run release.yml \
  --ref "$branch" \
  -f "version=$version" \
  -f "targets=$targets" \
  -f "ios_distribution=$ios_distribution" \
  -f "upload_testflight=$upload_testflight"

echo "Dispatched release.yml for $tag on $branch."
