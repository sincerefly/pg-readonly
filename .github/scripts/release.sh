#!/usr/bin/env bash
set -euo pipefail

fail() { echo "$*" >&2; exit 1; }

validate_version() {
  [[ "$1" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    fail "Version must be vMAJOR.MINOR.PATCH."
}

recorded_version() {
  local version
  version=$(cat VERSION) || fail "Unable to read VERSION."
  validate_version "$version"
  printf '%s\n' "$version" | cmp -s VERSION - ||
    fail "VERSION must contain exactly one newline-terminated version."
  printf '%s\n' "$version"
}

check_tag() {
  local ref="refs/tags/$VERSION" listing existing peeled
  listing=$(git ls-remote --tags origin "$ref" "$ref^{}") ||
    fail "Unable to read remote tags."
  existing=$(awk -v ref="$ref" '$2 == ref {print $1}' <<< "$listing")
  peeled=$(awk -v ref="$ref^{}" '$2 == ref {print $1}' <<< "$listing")
  [[ -n "$existing" ]] || return 1
  [[ "${peeled:-$existing}" == "$GITHUB_SHA" ]] ||
    fail "Tag $VERSION already points to a different commit."
}

prepare() {
  validate_version "$VERSION"
  [[ "$(recorded_version)" == "$VERSION" ]] ||
    fail "Requested version must match VERSION."
  [[ "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]] ||
    fail "Unexpected checkout."
  case "$GITHUB_REF" in
    refs/heads/main) ;;
    "refs/tags/$VERSION") ;;
    *) fail "Releases must target main or the requested version tag." ;;
  esac
  git fetch origin main || fail "Unable to fetch main."
  git merge-base --is-ancestor "$GITHUB_SHA" refs/remotes/origin/main ||
    fail "Release commit must be in main history."
  if check_tag; then
    : # A same-commit tag allows recovery if publishing failed after tag creation.
  elif [[ "$GITHUB_REF" == refs/tags/* ]]; then
    fail "Release tag is missing."
  fi
}

case "${1:-}" in
  detect)
    if [[ "$GITHUB_EVENT_NAME" == push && "$GITHUB_REF" == refs/heads/main ]]; then
      version=$(recorded_version)
      git cat-file -e "$PREVIOUS_SHA^{commit}" ||
        fail "Previous main commit is unavailable."
      previous=$(git show "$PREVIOUS_SHA:VERSION") ||
        fail "Previous VERSION is missing."
      validate_version "$previous"
      if [[ "$version" != "$previous" ]]; then
        [[ "$(printf '%s\n' "$previous" "$version" | sort -V | tail -n 1)" == "$version" ]] ||
          fail "VERSION must increase."
        printf 'version=%s\n' "$version" >> "$GITHUB_OUTPUT"
      fi
    fi
    ;;
  prepare)
    prepare
    ;;
  tag)
    prepare
    if ! check_tag; then
      git tag "$VERSION" "$GITHUB_SHA"
      git push origin "refs/tags/$VERSION"
      check_tag || fail "Created tag could not be verified."
    fi
    ;;
  *) fail "Usage: release.sh detect|prepare|tag" ;;
esac
