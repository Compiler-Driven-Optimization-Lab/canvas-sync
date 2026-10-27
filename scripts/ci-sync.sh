#!/bin/sh
# Publishes a course repository to Canvas from CI: shows the status, pushes
# (or previews the push), and commits back the files push rewrote, so later
# runs know what is synced. Used by action.yml and templates/canvas-sync.yml.
#
# Environment:
#   CANVAS_TOKEN           Canvas API token (required)
#   CANVAS_SYNC_BIN        canvas-sync binary (default: canvas-sync)
#   CANVAS_SYNC_DIR        course repository root (default: .)
#   CANVAS_SYNC_DRY_RUN    true to preview only, as for pull requests
#   CANVAS_SYNC_FORCE      true (default) to overwrite edits made in Canvas;
#                          the repository is the source of truth
#   CANVAS_SYNC_PRUNE      true to delete objects whose files were deleted
#   CANVAS_SYNC_COMMIT     true (default) to commit and push the sync state
#   CANVAS_SYNC_BRANCH     branch to push the commit to (required to commit)
set -eu

bin=${CANVAS_SYNC_BIN:-canvas-sync}
dir=${CANVAS_SYNC_DIR:-.}

flags=""
[ "${CANVAS_SYNC_PRUNE:-false}" = true ] && flags="$flags --prune"

# Files kept in Git LFS are pointers until fetched, and canvas-sync will
# not upload a pointer. Fetch them when the repository uses LFS. Without
# git-lfs, carry on if the checkout fetched them already (GitLab's runner
# does), and stop if any is still a pointer.
if grep -qs "filter=lfs" "$dir/.gitattributes"; then
	if git lfs version >/dev/null 2>&1; then
		git -C "$dir" lfs pull
	else
		git -C "$dir" ls-files ':(attr:filter=lfs)' | while IFS= read -r f; do
			if head -c 43 "$dir/$f" | grep -q '^version https://git-lfs'; then
				echo "canvas-sync: $f is a Git LFS pointer and git-lfs is not installed to fetch it" >&2
				exit 1
			fi
		done
	fi
fi

"$bin" -C "$dir" status

if [ "${CANVAS_SYNC_DRY_RUN:-false}" = true ]; then
	# shellcheck disable=SC2086 # flags is a list
	exec "$bin" -C "$dir" push --dry-run $flags
fi

[ "${CANVAS_SYNC_FORCE:-true}" = true ] && flags="$flags --force"
# shellcheck disable=SC2086
"$bin" -C "$dir" push $flags

[ "${CANVAS_SYNC_COMMIT:-true}" = true ] || exit 0
cd "$dir"
# The checkout is clean, so the only changes are push's: the state file
# and quiz and module files rewritten with the IDs Canvas assigned.
git add -- .canvas-state.json
git add -u -- .
if git diff --cached --quiet; then
	echo "canvas-sync: nothing to commit"
	exit 0
fi
# CI has no signing key, so signing is off whatever the global config says.
git -c user.name="${CANVAS_SYNC_GIT_NAME:-canvas-sync}" \
	-c user.email="${CANVAS_SYNC_GIT_EMAIL:-canvas-sync@localhost}" \
	-c commit.gpgsign=false \
	commit -q -m "chore(canvas): record sync state [skip ci]"
git push -q origin "HEAD:${CANVAS_SYNC_BRANCH:?set CANVAS_SYNC_BRANCH to commit the sync state}"
echo "canvas-sync: committed the sync state to ${CANVAS_SYNC_BRANCH}"
