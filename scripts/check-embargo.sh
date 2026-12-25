#!/usr/bin/env bash
set -euo pipefail

# Pre-commit & repo-wide embargo / secret leak checker for svarfuzz.
# Usage:
#   ./scripts/check-embargo.sh          # checks git staged diff (pre-commit mode)
#   ./scripts/check-embargo.sh --all    # checks all tracked files in repo

MODE="${1:-staged}"
REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
EMBARGO_FILE="$REPO_ROOT/.embargo"

# Hardcoded patterns that must NEVER appear in public commits.
HARDCODED_PATTERNS=(
  "docs\.buildwithfern\.com"
  "sk_[A-Za-z0-9_-]{16,}"
  "api-subscription-key:[[:space:]]*[A-Za-z0-9_-]{20,}"
)

# Block committing forbidden files directly.
if [[ "$MODE" == "staged" ]]; then
  STAGED_FILES="$(git diff --cached --name-only || true)"
  for forbidden in ".env" ".embargo"; do
    if echo "$STAGED_FILES" | grep -qx "$forbidden"; then
      echo "ERROR [embargo]: Refusing to commit forbidden file '$forbidden'." >&2
      exit 1
    fi
  done
  CONTENT="$(git diff --cached --unified=0 -- . ':!scripts/check-embargo.sh' || true)"
else
  CONTENT="$(git grep -n '' -- . ':!scripts/check-embargo.sh' 2>/dev/null || true)"
fi

if [[ -z "$CONTENT" ]]; then
  exit 0
fi

FAILED=0

for pat in "${HARDCODED_PATTERNS[@]}"; do
  if echo "$CONTENT" | grep -E -i -q "$pat"; then
    echo "ERROR [embargo]: Matched forbidden pattern '$pat'!" >&2
    FAILED=1
  fi
done

if [[ -f "$EMBARGO_FILE" ]]; then
  while IFS= read -r line || [[ -n "$line" ]]; do
    # Skip blank lines and comments
    [[ -z "$line" || "$line" =~ ^[[:space:]]*# ]] && continue
    if echo "$CONTENT" | grep -F -i -q "$line"; then
      echo "ERROR [embargo]: Staged content contains an embargoed string from .embargo!" >&2
      FAILED=1
    fi
  done < "$EMBARGO_FILE"
else
  echo "WARN [embargo]: $EMBARGO_FILE not found. Create it with one embargoed term per line (untracked) for full protection." >&2
fi

if [[ "$FAILED" -ne 0 ]]; then
  echo "Commit blocked by scripts/check-embargo.sh. Remove embargoed/secret strings and retry." >&2
  exit 1
fi

exit 0
