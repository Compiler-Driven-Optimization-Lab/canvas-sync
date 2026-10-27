#!/bin/sh
# Reports edits made in Canvas that the course repository does not have,
# for a scheduled CI job: prints canvas-sync status and fails when anything
# was changed, added or deleted in Canvas. Local changes waiting to be
# published do not fail it. Used by templates/canvas-sync.yml.
#
# Environment:
#   CANVAS_TOKEN       Canvas API token (required)
#   CANVAS_SYNC_BIN    canvas-sync binary (default: canvas-sync)
#   CANVAS_SYNC_DIR    course repository root (default: .)
set -eu

bin=${CANVAS_SYNC_BIN:-canvas-sync}
dir=${CANVAS_SYNC_DIR:-.}

out=$("$bin" -C "$dir" status)
printf '%s\n' "$out"
drift=$(printf '%s\n' "$out" | grep -E '^(modified in Canvas|modified in both|deleted in Canvas|only in Canvas) ' || true)
if [ -n "$drift" ]; then
	echo
	echo "canvas-sync: the course was changed in Canvas. Pull the changes into the"
	echo "repository (canvas-sync pull), or publish again to overwrite them."
	exit 1
fi
