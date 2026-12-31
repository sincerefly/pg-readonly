#!/usr/bin/env bash
set -euo pipefail
# Do not silently raise the minimum supported glibc in published Linux builds.
versions=$(readelf --version-info "${1:?binary required}")
highest=$(grep -oE 'GLIBC_[0-9]+(\.[0-9]+)+' <<< "$versions" | sort -Vu | tail -n 1)
[[ -n "$highest" ]]
echo "Highest glibc symbol version: $highest"
[[ "$(printf '%s\n' "$highest" GLIBC_2.34 | sort -V | tail -n 1)" == GLIBC_2.34 ]] ||
  { echo "Linux archive exceeds the documented glibc 2.34 baseline." >&2; exit 1; }
