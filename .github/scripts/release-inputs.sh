# Shell helpers shared by release readiness and the release workflow.

valid_release_version() {
  local version="$1"
  local core='(0|[1-9][0-9]*)'
  local identifier='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
  local pattern="^${core}\\.${core}\\.${core}(-${identifier}(\\.${identifier})*)?$"
  if ! [[ "$version" =~ $pattern ]]; then
    echo "::error::Invalid release version format" >&2
    return 1
  fi
}

validate_release_changelog() {
  local version="$1" sections body
  sections="$(awk -v ver="$version" 'index($0, "## [" ver "]") == 1 { n++ } END { print n+0 }' CHANGELOG.md)"
  if [ "$sections" != 1 ]; then
    echo "::error::CHANGELOG.md must have exactly one '## [$version]' section (found $sections)" >&2
    return 1
  fi

  body="$(awk -v ver="$version" '
    index($0, "## [" ver "]") == 1 { inside=1; next }
    inside && index($0, "## [") == 1 { exit }
    inside { print }
  ' CHANGELOG.md)"
  if [ -z "$(printf '%s' "$body" | tr -d '[:space:]')" ]; then
    echo "::error::CHANGELOG.md section for $version is empty" >&2
    return 1
  fi
}
