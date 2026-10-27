#!/bin/sh
# Pulls changes made in Canvas by course staff into a new branch and opens
# a merge request for them, for a CI job. Changes by anyone else (students
# editing pages they may edit, starting discussions) are left out, and
# listed in the job log. Used by templates/canvas-sync.yml.
#
# Environment:
#   CANVAS_TOKEN          Canvas API token (required)
#   CANVAS_SYNC_BIN       canvas-sync binary (default: canvas-sync)
#   CANVAS_SYNC_DIR       course repository root (default: .)
#   CANVAS_SYNC_BRANCH    branch the merge request targets (required)
#   CANVAS_SYNC_PULL_URL  link to the pipeline, for the merge request
set -eu

bin=${CANVAS_SYNC_BIN:-canvas-sync}
dir=${CANVAS_SYNC_DIR:-.}
target=${CANVAS_SYNC_BRANCH:?set CANVAS_SYNC_BRANCH to the branch to merge into}
branch="canvas-sync/pull-$(date -u +%Y%m%d-%H%M%S)"

git checkout -q -B "$branch"
"$bin" -C "$dir" pull --staff-only

# Only course content: not canvas-sync's own build in the checkout.
top=$(git rev-parse --show-toplevel)
echo ".canvas-sync/" >>"$top/.git/info/exclude"
git add -A -- "$dir"
if git diff --cached --quiet; then
	echo "canvas-sync: nothing to pull"
	exit 0
fi
git -c user.name="${CANVAS_SYNC_GIT_NAME:-canvas-sync}" \
	-c user.email="${CANVAS_SYNC_GIT_EMAIL:-canvas-sync@localhost}" \
	-c commit.gpgsign=false \
	commit -q -m "chore(canvas): pull changes made in Canvas"
git push -q \
	-o merge_request.create \
	-o "merge_request.target=$target" \
	-o merge_request.remove_source_branch \
	-o "merge_request.title=Changes made in Canvas" \
	-o "merge_request.description=Pulled by canvas-sync pull --staff-only${CANVAS_SYNC_PULL_URL:+ in $CANVAS_SYNC_PULL_URL}; the job log lists changes it left for review." \
	origin "HEAD:refs/heads/$branch"
echo "canvas-sync: pushed $branch and opened a merge request into $target"
