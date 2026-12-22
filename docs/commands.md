# Using canvas-sync

The day-to-day commands: checking, syncing, moving files, and the reports.

## Developer workflow

```sh
canvas-sync new module "Week 3"                         # modules/week-3/module.yml
canvas-sync new page "Week 3 overview" -m modules/week-3  # created and listed in the module
canvas-sync new quiz "Caches" -m modules/week-3          # or assignment, discussion
$EDITOR modules/week-3/module.yml                       # order the items
canvas-sync check                            # offline: headers, Markdown, quizzes, modules
canvas-sync status                           # what differs from Canvas
canvas-sync push --dry-run                   # what a push would do
git commit -am "Week 3"                      # CI previews on the pull request
git push                                     # and publishes when it merges
canvas-sync url modules/week-3/caches.quiz.md        # open it in Canvas
canvas-sync mv modules/week-3 modules/caches         # rename without losing links
```

`mv` moves the files' sync state with them, so the next push updates the
same Canvas objects, and rewrites what refers to them: `module.yml` items,
the `Include:` lines of text quizzes, and Markdown links (including the
`./` links of a Markdown file that moves itself).

`check` also warns about content in a module's directory that its
`module.yml` does not list, and about `.md`, `.html` and `.yml` files whose
names give no kind. Link `scripts/pre-commit` as `.git/hooks/pre-commit` to
run `check` before every commit; it needs no token.

## Syncing

Every command has detailed help: `canvas-sync --help`, `canvas-sync push
--help`. Shell completion: `canvas-sync completion bash|zsh|fish|powershell`.
`canvas-sync --version` says which build is running.

```sh
export CANVAS_TOKEN=...                # Account > Settings > New access token
canvas-sync status
canvas-sync status --json             # for scripts (see below)
canvas-sync pull
canvas-sync pull --staff-only          # leave alone what students changed
canvas-sync pull --files               # also download files from Canvas
canvas-sync push --dry-run             # preview
canvas-sync push
canvas-sync push --prune               # also delete what was deleted locally
canvas-sync dupes                      # find copies left by course imports
canvas-sync outcomes                   # what each outcome is aligned with
canvas-sync -C ../other-course push unfiled/home.page.md  # paths may be relative to -C
```

`status` reports each file as new locally, modified locally, modified in
Canvas, modified in both, deleted on either side, or only in Canvas, and
ends with a summary of what push and pull would do. It lists Canvas in
parallel, so it takes a few seconds.

Canvas rewrites the HTML it receives, so a pushed page never comes back
byte for byte. Changes are tracked through `.canvas-state.json` instead: a
hash of each file as last synced, and a version of the Canvas object, which
is its `updated_at` where Canvas reports one and otherwise a hash of its
synced content (for files, of their contents' time, size, place and
access). Neither `push` nor `pull` overwrites an edit made on the other
side unless you pass `--force`. `--force` also lets `push` adopt an
existing Canvas object with the same title instead of creating a duplicate.

Deleting a file and running `push --prune` deletes the object in Canvas,
unless it was edited in Canvas since the last sync (add `--force`). Without
`--prune`, deletions are only reported. Deletions run before anything else,
modules first, since Canvas edits a module when content it lists is
deleted.

Students can change some content in Canvas: pages whose editing roles
include them, and discussions they start. `pull --staff-only` looks up
who last edited each page (or wrote each discussion) it would write, and
leaves alone those by anyone who is not a teacher, TA or designer in the
course, saying so; CI's pull job uses it.

## Status for scripts

`canvas-sync status --json` writes the status as JSON, in the format the
JSON Schema [`docs/schema/status.schema.json`](schema/status.schema.json)
describes:

```json
{
  "format_version": 1,
  "course": {"base_url": "https://canvas.example.edu", "id": "123"},
  "items": [
    {"path": "modules/week-1/intro.page.md", "kind": "pages", "change": "local-modified", "canvas_id": "4567"}
  ],
  "groups": [],
  "counts": {"local-new": 0, "local-modified": 1, "remote-modified": 0, "conflict": 0,
             "local-deleted": 0, "remote-new": 0, "remote-deleted": 0}
}
```

Change names are stable: `local-new`, `local-modified`, `remote-modified`,
`conflict`, `local-deleted`, `remote-new` and `remote-deleted`. Fields may
be added under the same `format_version`; it changes only when a field is
removed or changes meaning. For example, to fail when Canvas was edited:

```sh
canvas-sync status --json | jq -e '.counts["remote-modified"] + .counts.conflict == 0'
```

## Submissions

```sh
canvas-sync submissions modules/week-1/lab-1.assignment.md -o ~/grading
canvas-sync submissions --all -o ~/grading --attempts
```

Downloads each student's files, text entry and link into
`<assignment>-<id>/<student>-<user id>/` (or `anonymous-<id>` under
anonymous grading), with a `submissions.csv` of attempts, submission times,
lateness and scores. An assignment is a synced assignment, graded
discussion or quiz file, or a Canvas assignment ID. Re-running downloads
only what is new. Quiz responses are not files; their scores are in the
CSV. canvas-sync warns when the output directory is in a git repository
that does not ignore it.

Each assignment's folder also gets a `marks.csv` (`user_id, name, score,
comment`) to fill in while marking. Unlike `submissions.csv` it is never
rewritten: downloading again only adds rows for students it lacks.

## Grades

```sh
canvas-sync grades ~/grading/lab-1-814923/marks.csv --dry-run
canvas-sync grades ~/grading/lab-1-814923/marks.csv
canvas-sync grades gradebook.csv --column "Lab 1"
```

Uploads grades from a CSV file. The file is compared with Canvas first and
only the cells that differ are uploaded, so running it again changes
nothing, and `--dry-run` lists what would change. Blank cells are skipped;
a blank never clears a grade. The file is one of:

- A marks file: `user_id` and `score` columns, optionally `name` and
  `comment`, for one assignment. For a `marks.csv` in a folder that
  `submissions` made, the assignment is the folder's; elsewhere name it with
  `--assignment` (a synced file or an assignment ID). A comment is added to
  the student's submission unless it is already there.
- Canvas's gradebook export (Grades > Export): the `ID` column is the
  student and each `Name (ID)` column an assignment. Every assignment
  column is compared unless `--column` chooses some, by header, name or
  assignment ID. The posting-policy and points-possible rows and the
  read-only columns are ignored.

A score is a number, a grade in the assignment's scheme (`B+`), or `EX` to
excuse the student. Canvas applies the assignment's late policy to the
score entered, and canvas-sync says so beside such a change. Grades for an
assignment set to post manually stay hidden until posted in Canvas.

## Grading outside the course repository

`submissions` and `grades` need only the course, so they take
`--course <URL>` in place of a `course.yml`, with assignments given by ID:

```sh
canvas-sync submissions 814923 -o . --course https://canvas.example.edu/courses/123
canvas-sync grades lab-1-814923/marks.csv --course https://canvas.example.edu/courses/123
```

## Cleaning up duplicates

Importing a course into one that already has the same content creates a
second copy of everything (Canvas never merges imports), with page URLs
suffixed `-2`. `canvas-sync dupes` groups tracked objects by title, marks
copies that are identical once course-specific IDs are masked, and suggests
which to keep: the only copy linked from a module, otherwise the oldest.
Copies whose contents differ are left for review. The suggested cleanup is:

```sh
canvas-sync dupes
git rm <the suggested copies>
canvas-sync push --prune --dry-run       # review
canvas-sync push --prune
```

Modules duplicated by the import show up in the report too. Deleting a
page also removes the module items that link to it, so decide which copy
of each module to keep first, then keep the content that module links to;
after `push --prune`, remove the deleted items from the affected
`module.yml` files (or `pull --force` them). Deleted pages can be restored from the course's
`/undelete` page.
