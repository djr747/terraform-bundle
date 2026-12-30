#!/usr/bin/env bash
set -euo pipefail

exit_code=0
snyk "$@" --org="${SNYK_ORG_ID:?Snyk organization is required}" || exit_code=$?
# Snyk uses 1 for findings and separate exit codes for scan errors.
if [[ "$exit_code" == 1 && "$GITHUB_EVENT_NAME" == pull_request ]]; then
  exit 0
fi
exit "$exit_code"
