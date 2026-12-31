#!/usr/bin/env bash
set -euo pipefail

script="$(cd "$(dirname "$0")/.." && pwd)/.github/scripts/release.sh"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

expect_failure() {
  if "$@" >"$tmp/failure.log" 2>&1; then
    echo "Unexpected success: $*" >&2
    exit 1
  fi
}

for format in sha1 sha256; do
  export GIT_DEFAULT_HASH="$format"
  git init -q --bare --initial-branch=main "$tmp/$format.git"
  git clone -q "$tmp/$format.git" "$tmp/$format"
  cd "$tmp/$format"
  git config user.name Test
  git config user.email test@example.invalid
  printf 'v0.1.0\n' > VERSION
  git add VERSION
  git commit -qm baseline
  git push -q origin main
  export PREVIOUS_SHA=$(git rev-parse HEAD)
  export GITHUB_SHA="$PREVIOUS_SHA" GITHUB_EVENT_NAME=push GITHUB_REF=refs/heads/main
  export GITHUB_OUTPUT="$tmp/output"
  : > "$GITHUB_OUTPUT"
  bash "$script" detect
  test ! -s "$GITHUB_OUTPUT"

  printf 'v0.1.1\n' > VERSION
  git commit -qam bump
  git push -q origin main
  export GITHUB_SHA=$(git rev-parse HEAD)
  bash "$script" detect
  test "$(cat "$GITHUB_OUTPUT")" = version=v0.1.1
  : > "$GITHUB_OUTPUT"
  GITHUB_EVENT_NAME=pull_request bash "$script" detect
  GITHUB_REF=refs/heads/feature bash "$script" detect
  GITHUB_REF=refs/tags/v0.1.1 bash "$script" detect
  test ! -s "$GITHUB_OUTPUT"
  expect_failure env PREVIOUS_SHA=invalid bash "$script" detect

  printf 'v0.0.9\n' > VERSION
  expect_failure bash "$script" detect
  printf 'v0.01.2\n' > VERSION
  expect_failure bash "$script" detect
  printf 'v0.1.2\n\n' > VERSION
  expect_failure bash "$script" detect
  git restore VERSION

  export VERSION=v0.1.1
  bash "$script" prepare
  expect_failure env VERSION=v0.1.2 bash "$script" prepare
  expect_failure env GITHUB_REF=refs/heads/feature bash "$script" prepare
  expect_failure env GITHUB_REF=refs/tags/v0.1.1 bash "$script" prepare
  git tag "$VERSION" "$PREVIOUS_SHA"
  git push -q origin "refs/tags/$VERSION"
  expect_failure bash "$script" prepare
  git push -q origin ":refs/tags/$VERSION"
  git tag -d "$VERSION" >/dev/null
  bash "$script" tag
  test "$(git ls-remote --tags origin "refs/tags/$VERSION" | awk '{print $1}')" = "$GITHUB_SHA"
  bash "$script" tag
  GITHUB_REF=refs/tags/v0.1.1 bash "$script" prepare
  git remote set-url origin "$tmp/nonexistent"
  expect_failure bash "$script" prepare
done
echo "Release trigger and tag validation tests passed (SHA-1 and SHA-256)."
