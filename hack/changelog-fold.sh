#!/usr/bin/env bash
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

# Fold pending changie fragments into CHANGELOG.md as a new released version section,
# then clear the fragments. CHANGELOG.md is the source of truth — this edits it in place
# and does NOT keep a per-version archive.
#
# Usage: hack/changelog-fold.sh vX.Y.Z
#   CHANGIE=/path/to/changie hack/changelog-fold.sh v0.17.0   # override the binary
#
# The new section is rendered by `changie batch --dry-run` (no disk writes, fragments left
# intact) and inserted immediately before the newest existing version heading, keeping one
# blank line between versions per Keep a Changelog. Fragments are removed only after the
# CHANGELOG.md write succeeds.
set -euo pipefail

VERSION="${1:-}"
if [ -z "$VERSION" ]; then
  echo "usage: $0 vX.Y.Z" >&2
  exit 1
fi

CHANGIE="${CHANGIE:-bin/changie}"
if [ ! -x "$CHANGIE" ]; then
  echo "changie not found at '$CHANGIE' — run: make changie" >&2
  exit 1
fi

CHANGELOG="CHANGELOG.md"

# A patch release must follow its predecessor in CHANGELOG.md. Otherwise the predecessor's
# fragments are still pending (branch cut before its changelog PR) and would be re-folded.
if [[ "$VERSION" =~ ^v([0-9]+)\.([0-9]+)\.([1-9][0-9]*)$ ]]; then
  prev="v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] - 1))"
  if ! grep -q "^## \[$prev\]" "$CHANGELOG"; then
    echo "$CHANGELOG has no '## [$prev]' section; folding $VERSION would re-include $prev fragments." >&2
    echo "Fold $prev first (or backport its changelog commit) before releasing $VERSION." >&2
    exit 1
  fi
fi

# Render the version section only (no header, no disk mutation, fragments untouched).
section="$("$CHANGIE" batch "$VERSION" --dry-run)"
if [ -z "$section" ]; then
  echo "no unreleased fragments to release for $VERSION" >&2
  exit 1
fi

# Insert the section before the first existing "## [" heading (one blank line between).
# Falls back to appending after the header block if the changelog has no versions yet.
SECTION="$section" awk '
  BEGIN { sec = ENVIRON["SECTION"] }
  /^## \[/ && !ins { print sec "\n"; ins = 1 }
  { print }
  END { if (!ins) print "\n" sec }
' "$CHANGELOG" > "$CHANGELOG.tmp"
mv "$CHANGELOG.tmp" "$CHANGELOG"

# Clear the folded fragments (keep the directory + .gitkeep).
find .changes/unreleased -maxdepth 1 -type f -name '*.yaml' -delete

echo "Folded $(basename "$VERSION") into $CHANGELOG and cleared fragments."
