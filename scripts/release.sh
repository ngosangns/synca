#!/usr/bin/env bash
# Release the version in VERSION: the command and Synca.app, in one go.
#
#   scripts/release.sh            # check everything and print the notes; changes nothing
#   scripts/release.sh --publish  # tag, let CI build the command, add the app, publish
#
# The window needs a Mac with Apple silicon and the private ns-gpui repository,
# by default next to this one (or set NS_GPUI). A --publish that stopped half way
# can be run again: until the last step the release is a draft nobody sees.
set -euo pipefail
cd "$(dirname "$0")/.."

die() { echo "release: $*" >&2; exit 1; }
repo=ngosangns/synca
publish=0
case "${1:-}" in
  "") ;;
  --publish) publish=1 ;;
  *) die "usage: scripts/release.sh [--publish]" ;;
esac

version="$(tr -d '[:space:]' <VERSION)"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "VERSION must be X.Y.Z, got '$version'"
source_version="$(sed -n 's/.*Version *= *"\(.*\)"/\1/p' go/internal/core/models.go)"
[ "$source_version" = "$version" ] || die "VERSION $version does not match core.Version $source_version"
tag="v$version"

notes="$(mktemp)"
trap 'rm -f "$notes"' EXIT
awk -v want="## $version" '$0 == want { on = 1; next } /^## / { on = 0 } on' CHANGELOG.md | sed '/./,$!d' >"$notes"
grep -q . "$notes" || die "CHANGELOG.md has no section '## $version'"
cat >>"$notes" <<NOTES

Install Synca (command and Synca.app, Apple silicon):
\`curl -fsSL https://raw.githubusercontent.com/$repo/main/install.sh | bash\`

Already installed: run \`synca update\` (quit the app first). The app is not notarised by Apple; installing with the command above does not raise the macOS warning.
NOTES

if [ "$publish" = 0 ]; then
  echo "==> notes of $tag"
  cat "$notes"
  echo "==> nothing was published; run scripts/release.sh --publish on main to release $tag"
  exit 0
fi

gpui="${NS_GPUI:-$PWD/../ns-gpui}"
[ -f "$gpui/scripts/release-app.sh" ] || die "no ns-gpui repository at $gpui; set NS_GPUI"
[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || die "needs a Mac with Apple silicon"
[ -z "$(git status --porcelain)" ] || die "the working tree has changes"
git fetch -q origin main
head="$(git rev-parse HEAD)"
[ "$head" = "$(git rev-parse origin/main)" ] || die "check out the newest origin/main first"
passed="$(gh run list -R "$repo" --workflow ci.yml --commit "$head" --json conclusion --jq '.[0].conclusion')"
[ "$passed" = success ] || die "CI has not passed on $head (${passed:-no finished run})"
if draft="$(gh release view "$tag" -R "$repo" --json isDraft --jq .isDraft 2>/dev/null)"; then
  [ "$draft" = true ] || die "$tag is already published; release a new version instead"
fi

there="$(git ls-remote origin "refs/tags/$tag" "refs/tags/$tag^{}" | tail -1 | cut -f1)"
if [ -z "$there" ]; then
  git tag "$tag" "$head"
  git push origin "refs/tags/$tag"
elif [ "$there" != "$head" ]; then
  die "$tag exists on another commit ($there)"
fi

echo "==> waiting for CI to build the command"
run=""
for _ in $(seq 60); do
  run="$(gh run list -R "$repo" --workflow release.yml --branch "$tag" --json databaseId --jq '.[0].databaseId')"
  [ -z "$run" ] || break
  sleep 5
done
[ -n "$run" ] || die "the release workflow did not start for $tag"
gh run watch "$run" -R "$repo" --exit-status >/dev/null || true
ended="$(gh run view "$run" -R "$repo" --json conclusion --jq .conclusion)"
[ "$ended" = success ] || die "the release workflow ended with ${ended:-nothing}: gh run view $run -R $repo"

out="$PWD/dist"
NS_APP_REPO="$PWD" NS_RELEASE_OUT="$out" "$gpui/scripts/release-app.sh" synca "$tag" --notes "$notes" --publish
