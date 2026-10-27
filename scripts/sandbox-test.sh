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
# expect compares status, without its summary line, with the expected
# lines (a here-document).
expect() {
	want=$(cat)
	got=$(cs status 2>/dev/null | sed '/^$/,$d')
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
		sed -i "/$tag/d" "$work/.gitattributes"
		sed -i "/name: $tag group/d" "$work/course.yml"
		# The first push deletes the content, the later ones its now-empty
		# group, once Canvas has caught up with the deletions.
		{
			cs push --prune --force
			for _ in 1 2 3 4 5 6; do
				sleep 5
				cs push --prune --force
				cs status | grep -q "$tag group" || break
			done
			! cs status | grep -q "$tag"
		} >/dev/null 2>&1 || echo "clean-up push failed; delete $tag objects by hand" >&2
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
module=$(cs new module "$tag module")
mdir=$(dirname "$module")
page=$(cs new page "$tag page" -m "$mdir")
assignment=$(cs new assignment "$tag assignment" -m "$mdir")
discussion=$(cs new discussion "$tag discussion" -m "$mdir")
quiz=$(cs new quiz "$tag quiz" -m "$mdir")
created="${page#"$work"/} ${assignment#"$work"/} ${discussion#"$work"/} ${quiz#"$work"/} ${module#"$work"/}"
set -- $created
page=$1 assignment=$2 discussion=$3 quiz=$4 module=$5
mdir=${module%/module.yml}
sed -i "s/^published: false/published: false\npoints_possible: 5\ndue_at: 2030-01-15T23:59:00-07:00/" "$work/$discussion"
grep -q "^  - $(basename "$quiz")\$" "$work/$module" || fail "new -m should list the quiz in the module"
cat >"$work/$module" <<EOF
name: $tag module
published: false
items:
  - header: Start here
  - $(basename "$page")
  - content: $(basename "$assignment")
    indent: 1
  - $(basename "$discussion")
  - $(basename "$quiz")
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
html=unfiled/$tag-html.page.html
created="$created $html"
printf '<!--canvas\ntitle: %s html\npublished: false\n-->\n<p>v1</p>\n' "$tag" >"$work/$html"
cs push 2>/dev/null
html_slug=$(cs url "$html" | sed 's#.*/pages/##')
sleep 1 # updated_at has one-second resolution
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
renamed=$mdir/$tag-renamed.page.md
cs mv "$work/$page" "$work/$renamed" 2>/dev/null
created=$(printf '%s' "$created" | sed "s#$page#$renamed#")
page=$renamed
grep -q "^  - $(basename "$renamed")\$" "$work/$module" || fail "mv should update the module"
expect "mv" <<EOF
modified locally     $module
EOF
cs push 2>/dev/null
expect "pushing the renamed module" <<EOF
everything is in sync
EOF

step "mv moves a whole module"
newdir=modules/$tag-moved
cs mv "$work/$mdir" "$work/$newdir" 2>/dev/null
created=$(printf '%s' "$created" | sed "s#$mdir/#$newdir/#g")
set -- $created
page=$1 assignment=$2 discussion=$3 quiz=$4 module=$5 html=$6
mdir=$newdir
cs check >/dev/null
expect "moving the module" <<EOF
modified locally     $module
EOF
cs push 2>/dev/null
expect "pushing the moved module" <<EOF
everything is in sync
EOF
commit "move the e2e module"

step "assignment groups by name"
if grep -q '^grading:' "$work/course.yml"; then
	# grading: comes last in an imported course.yml, so this extends it.
	printf '    - name: %s group\n' "$tag" >>"$work/course.yml"
else
	printf 'grading:\n  groups:\n    - name: %s group\n' "$tag" >>"$work/course.yml"
fi
sed -i "s/^published: false/published: false\ngroup: $tag group/" "$work/$assignment"
cs check >/dev/null
cs status 2>/dev/null | grep -q "^differs .*create group \"$tag group\"" || fail "status should show the new group"
cs push 2>/dev/null
expect "pushing the group" <<EOF
everything is in sync
EOF
aid=$(cs url "$assignment" | sed 's#.*/assignments/##')
gid=$(api "$base/api/v1/courses/$course/assignments/$aid" | grep -o '"assignment_group_id":[0-9]*' | cut -d: -f2)
api "$base/api/v1/courses/$course/assignment_groups/$gid" | grep -q "\"name\":\"$tag group\"" || fail "the assignment should be in the new group"
echo "assignment is in $tag group"
commit "e2e assignment group"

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

step "question files and matching, categorization and ordering"
question=$(cs new question "$tag arrange" 2>/dev/null)
question=${question#"$work"/}
created="$created $question"
cat >"$work/$question" <<EOF
1.  Match each level to its latency.
Match: L1 -> 1 ns
Match: DRAM -> 100 ns
Distractor: 1 s

2.  Classify each component.
Category: Hardware
    TLB
Category: Software
    Scheduler
Distractor: Coffee

3.  Order from fastest to slowest.
Top label: Fastest
Bottom label: Slowest
1)  L1
2)  L2
3)  DRAM
EOF
printf '\nInclude: %s\n' "$question" >>"$work/$quiz"
cs check >/dev/null 2>&1 || fail "check"
cs push 2>/dev/null
items=$(api "$base/api/quiz/v1/courses/$course/quizzes/$quiz_id/items")
for slug in matching categorization ordering; do
	printf '%s' "$items" | grep -q "\"interaction_type_slug\":\"$slug\"" || fail "the quiz should have a $slug question"
done
expect "including the questions" <<EOF
everything is in sync
EOF
sed -i 's/Match: DRAM -> 100 ns/Match: DRAM -> 80 ns/' "$work/$question"
expect "editing the question file" <<EOF
modified locally     $quiz
EOF
cs push 2>/dev/null
expect "pushing the edit" <<EOF
everything is in sync
EOF
[ "$(api "$base/api/quiz/v1/courses/$course/quizzes/$quiz_id/items" | grep -o '"entry_type"' | wc -l)" -eq $((after + 3)) ] ||
	fail "the edit should update the matching question in place"
api "$base/api/quiz/v1/courses/$course/quizzes/$quiz_id/items" | grep -q '80 ns' || fail "the edit should reach Canvas"
commit "e2e question file"

step "files: upload, link, replace, set access, move"
pdf=$mdir/$tag-notes.pdf
created="$created $pdf"
printf '%%PDF-1.4\n%% %s v1\n%%%%EOF\n' "$tag" >"$work/$pdf"
printf '\nRead [the notes](./%s).\n' "$(basename "$pdf")" >>"$work/$page"
printf '  - content: %s\n    title: Notes\n' "$(basename "$pdf")" >>"$work/$module"
echo "$pdf canvas-access=hidden" >>"$work/.gitattributes"
cs check >/dev/null
cs push 2>/dev/null
expect "uploading a file" <<EOF
everything is in sync
EOF
# file_info prints a file's ID, folder and access, and whether the page
# links to it.
file_info() {
	id=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["entries"][sys.argv[2]]["id"])' "$work/.canvas-state.json" "$1")
	f=$(api "$base/api/v1/files/$id")
	folder=$(api "$base/api/v1/folders/$(printf '%s' "$f" | python3 -c 'import json,sys;print(json.load(sys.stdin)["folder_id"])')" | python3 -c 'import json,sys;print(json.load(sys.stdin)["full_name"].replace(" ", "_"))')
	access=$(printf '%s' "$f" | python3 -c 'import json,sys;d=json.load(sys.stdin);print("hidden" if d["hidden"] else "unpublished" if d["locked"] else "published")')
	linked=$(api "$base/api/v1/courses/$course/pages/$(cs url "$page" | sed 's#.*/pages/##')" | grep -c "files/$id" || true)
	echo "$id $folder $access $linked"
}
set -- $(file_info "$pdf")
[ "$2 $3 $4" = "course_files/$mdir hidden 1" ] || fail "uploaded file: $*"
first=$1
printf '%%PDF-1.4\n%% %s v2\n%%%%EOF\n' "$tag" >"$work/$pdf"
cs push 2>/dev/null
expect "replacing the file" <<EOF
everything is in sync
EOF
set -- $(file_info "$pdf")
[ "$1" != "$first" ] && [ "$4" = 1 ] || fail "a replaced file gets a new ID, which the page links to: $*"
second=$1
sed -i "s#^$pdf canvas-access=hidden#$pdf canvas-access=unpublished#" "$work/.gitattributes"
cs push 2>/dev/null
set -- $(file_info "$pdf")
[ "$1 $3" = "$second unpublished" ] || fail "changing access must not upload the file again: $*"
moved=$mdir/docs/$(basename "$pdf")
sed -i "s#^$pdf #$moved #" "$work/.gitattributes"
cs mv "$work/$pdf" "$work/$moved" 2>/dev/null
created=$(printf '%s' "$created" | sed "s#$pdf#$moved#")
pdf=$moved
grep -q "(./docs/$(basename "$pdf"))" "$work/$page" || fail "mv should rewrite the page's link"
cs push 2>/dev/null
expect "moving the file" <<EOF
everything is in sync
EOF
set -- $(file_info "$pdf")
[ "$1 $2" = "$second course_files/$mdir/docs" ] || fail "a moved file keeps its ID: $*"
commit "files"
echo "files ok"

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
