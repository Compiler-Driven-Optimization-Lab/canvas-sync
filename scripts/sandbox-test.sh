#!/bin/sh
# End-to-end test of canvas-sync against a real Canvas course. It creates,
# edits and deletes content, so run it only on a sandbox course:
#
#   CANVAS_TOKEN=... scripts/sandbox-test.sh https://canvas.example.edu/courses/123
#
# It imports the course into a temporary repository, then exercises every
# command and checks status after each step. Everything it creates is named
# e2e-<time> and deleted at the end, even when a step fails.
set -eu

url=${1:?usage: sandbox-test.sh COURSE_URL}
: "${CANVAS_TOKEN:?set CANVAS_TOKEN}"
bin=${CANVAS_SYNC_BIN:-canvas-sync}
base=$(printf '%s' "$url" | sed -E 's#^(https?://[^/]+).*#\1#')
course=$(printf '%s' "$url" | sed -E 's#.*/courses/([0-9]+).*#\1#')
work=$(mktemp -d)
tag=e2e-$(date +%s)
created=""

cs() { "$bin" -C "$work" "$@"; }
step() { printf '\n== %s\n' "$*"; }
fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}
api() {
	curl -sS -f -H "Authorization: Bearer $CANVAS_TOKEN" -H 'Content-Type: application/json' "$@"
}
commit() { git -C "$work" add -A && git -C "$work" -c user.name=e2e -c user.email=e2e@localhost -c commit.gpgsign=false commit -qm "$1"; }
# expect compares status with the expected lines (a here-document).
expect() {
	want=$(cat)
	got=$(cs status 2>/dev/null)
	[ "$got" = "$want" ] || fail "status after: $1
--- want
$want
--- got
$got"
	echo "status ok"
}

cleanup() {
	status=$?
	if [ -n "$created" ]; then
		step "clean up"
		for f in $created; do rm -f "$work/$f"; done
		rm -f "$work/.canvasignore"
		cs push --prune --force >/dev/null 2>&1 || echo "clean-up push failed; delete $tag objects by hand" >&2
	fi
	rm -rf "$work" "$work-submissions"
	[ "$status" = 0 ] && printf '\nALL STEPS PASSED\n'
	exit "$status"
}
trap cleanup EXIT

step "init imports the course"
cs init "$url" >/dev/null 2>&1
git -C "$work" init -q
commit "import"
expect "import" <<EOF
everything is in sync
EOF
cs check

step "new and push"
page=$(cs new pages "$tag page")
assignment=$(cs new assignments "$tag assignment")
discussion=$(cs new discussions "$tag discussion")
quiz=$(cs new quizzes "$tag quiz")
module=$(cs new modules "$tag module")
created="${page#"$work"/} ${assignment#"$work"/} ${discussion#"$work"/} ${quiz#"$work"/} ${module#"$work"/}"
set -- $created
page=$1 assignment=$2 discussion=$3 quiz=$4 module=$5
cat >>"$work/$discussion" <<EOF
EOF
sed -i "s/^published: false/published: false\npoints_possible: 5\ndue_at: 2030-01-15T23:59:00-07:00/" "$work/$discussion"
cat >"$work/$module" <<EOF
name: $tag module
published: false
items:
  - header: Start here
  - content: $page
  - content: $assignment
    indent: 1
  - content: $discussion
  - content: $quiz
  - url: https://example.com
    title: A link
EOF
cs check
cs push --dry-run 2>/dev/null | grep -c "(dry run) create" | grep -qx 5 || fail "dry run should create 5 objects"
cs push 2>/dev/null
expect "push" <<EOF
everything is in sync
EOF
commit "add e2e content"
for f in $created; do cs url "$f" >/dev/null || fail "url $f"; done
echo "urls ok"

step "local edit"
echo "Edited locally." >>"$work/$page"
expect "local edit" <<EOF
modified locally     $page
EOF
cs push 2>/dev/null
expect "pushing the edit" <<EOF
everything is in sync
EOF

step "edit in Canvas, Markdown stays one way"
slug=$(cs url "$page" | sed 's#.*/pages/##')
api -X PUT "$base/api/v1/courses/$course/pages/$slug" -d '{"wiki_page":{"body":"<p>Edited in Canvas.</p>"}}' >/dev/null
expect "Canvas edit" <<EOF
modified in Canvas   $page
EOF
cs pull 2>/dev/null | grep -q "generated from Markdown" || fail "pull should refuse to overwrite Markdown"
cs push 2>/dev/null | grep -q "push --force to restore" || fail "push should refuse to overwrite a Canvas edit"
cs push --force 2>/dev/null
expect "restoring the repository's version" <<EOF
everything is in sync
EOF

step "conflict on an HTML file"
html=pages/$tag-html.html
created="$created $html"
printf '<!--canvas\ntitle: %s html\npublished: false\n-->\n<p>v1</p>\n' "$tag" >"$work/$html"
cs push 2>/dev/null
html_slug=$(cs url "$html" | sed 's#.*/pages/##')
api -X PUT "$base/api/v1/courses/$course/pages/$html_slug" -d '{"wiki_page":{"body":"<p>canvas</p>"}}' >/dev/null
sed -i 's#<p>v1</p>#<p>local</p>#' "$work/$html"
expect "conflict" <<EOF
modified in both     $html
EOF
cs pull --force 2>/dev/null
grep -q "<p>canvas</p>" "$work/$html" || fail "pull --force should take Canvas's version"
expect "resolving the conflict" <<EOF
everything is in sync
EOF

step "mv keeps the link and updates modules"
renamed=pages/$tag-renamed.md
cs mv "$work/$page" "$work/$renamed" 2>/dev/null
created=$(printf '%s' "$created" | sed "s#$page#$renamed#")
grep -q "content: $renamed" "$work/$module" || fail "mv should update the module"
expect "mv" <<EOF
modified locally     $module
EOF
cs push 2>/dev/null
expect "pushing the renamed module" <<EOF
everything is in sync
EOF

step "add a question to the quiz"
cat >>"$work/$quiz" <<EOF

Title: Added
2.  The added question has [[two]] words.
EOF
quiz_id=$(cs url "$quiz" | sed 's#.*/assignments/##')
before=$(api "$base/api/quiz/v1/courses/$course/quizzes/$quiz_id/items" | grep -o '"entry_type"' | wc -l)
cs push 2>/dev/null
after=$(api "$base/api/quiz/v1/courses/$course/quizzes/$quiz_id/items" | grep -o '"entry_type"' | wc -l)
[ "$after" -eq $((before + 1)) ] || fail "quiz should have one more item ($before -> $after)"
expect "the quiz push" <<EOF
everything is in sync
EOF

step ".canvasignore leaves files alone, even when pruning"
echo "$assignment" >"$work/.canvasignore"
rm "$work/$assignment"
expect "ignoring the assignment" <<EOF
everything is in sync
EOF
cs push --prune 2>/dev/null
git -C "$work" checkout -q -- "$assignment"
rm "$work/.canvasignore"
expect "un-ignoring it" <<EOF
everything is in sync
EOF

step "dupes and submissions run"
cs dupes >/dev/null
cs submissions "$work/$assignment" -o "$work-submissions" 2>/dev/null | grep -q "0 submitted" || fail "submissions"
echo "ok"

step "prune deletes what was deleted locally"
for f in $created; do rm "$work/$f"; done
cs push --prune 2>/dev/null
created=""
expect "pruning" <<EOF
everything is in sync
EOF
api "$base/api/v1/courses/$course/pages/$html_slug" >/dev/null 2>&1 && fail "the page should be gone"
echo "deleted in Canvas"
