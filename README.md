# canvas-sync

Keeps a Canvas course's pages, assignments, discussions and quizzes in sync
with files in a git repository. Each course lives in its own repository with
a `.course.yml` at its root; this repository holds only the tool and an
example course in `examples/cdol-infra/`.

## Course repository layout

```
.course.yml           Canvas instance, course ID, content and rendering settings
pages/                pages (.html, or .md rendered through layouts)
assignments/          assignment descriptions
discussions/          discussion topics, graded or not
quizzes/              New Quizzes, one YAML file each, items included
classic-quizzes/      classic quiz settings and descriptions
layouts/              templates for Markdown pages (optional)
.canvas-state.json    written by canvas-sync; commit it
```

Start one from any URL inside an existing course:

```sh
canvas-sync init -C my-course https://canvas.ualberta.ca/courses/37629
```

This writes `.course.yml` and the content directories. If `CANVAS_TOKEN` can
read the course, it also records the course name and pulls everything.
Without access it leaves an empty scaffold; run `pull` once access works.
Run `git init` in the new directory yourself.

### `.course.yml`

```yaml
canvas:
  base_url: https://canvas.ualberta.ca
  course_id: 37629

# Optional. When present, only the listed types are synced.
content:
  pages:
    dir: pages
  assignments:
    dir: assignments
    defaults:                  # header values used when a file omits them
      published: false
  discussions:
    dir: discussions
  quizzes:
    dir: quizzes
    mode: pull                 # kept up to date from Canvas, never pushed
  classic_quizzes:
    dir: classic-quizzes

render:                        # optional; see "Markdown pages"
  layouts: layouts
  styles:
    p: "margin: 0 0 12px 0; line-height: 1.65;"
  files:
    banner: /courses/37629/files/9579876/preview
```

Unknown keys, unknown content types and invalid values are errors.

## Content types

| Key | Canvas API | Local file |
|---|---|---|
| `pages` | `/api/v1/.../pages` | `.html` or `.md` |
| `assignments` | `/api/v1/.../assignments`, excluding quizzes and graded discussions | `.html` or `.md` |
| `discussions` | `/api/v1/.../discussion_topics` (not announcements) | `.html` or `.md` |
| `quizzes` | New Quizzes, `/api/quiz/v1/.../quizzes` and their items | `.yml` |
| `classic_quizzes` | `/api/v1/.../quizzes`; settings and description, not questions | `.html` or `.md` |

### HTML files

Raw HTML with a metadata header:

```html
<!--canvas
title: Lab 1: Slurm basics
points_possible: 10
submission_types: online_upload
due_at: 2026-11-20T23:59:00-07:00
-->
<p>The HTML body, sent to Canvas as-is.</p>
```

Only keys in the header or in `defaults` are sent, so anything else (for
example a due date set through the Canvas UI) is left alone. Header values
override defaults. An empty value (`due_at:`) clears that field in Canvas.

| Key | Header keys |
|---|---|
| pages | `title`, `published`, `front_page`, `editing_roles` |
| assignments | `title`, `published`, `points_possible`, `grading_type`, `submission_types`, `due_at`, `unlock_at`, `lock_at` |
| discussions | `title`, `published`, `discussion_type`, `pinned`, `require_initial_post`, `allow_rating`, `delayed_post_at`, `lock_at` |
| classic_quizzes | `title`, `published`, `quiz_type`, `time_limit`, `allowed_attempts`, `shuffle_answers`, `due_at`, `unlock_at`, `lock_at` |

### New Quizzes

Each quiz is one YAML file mirroring the quiz: its settings, `instructions`
(HTML) and `items`. Items keep the structure of the New Quizzes API
(`entry.item_body`, `interaction_data`, `scoring_data`, ...); pulling a quiz
built in Canvas is the easiest way to see the shape of each question type.

`push` sends the whole file and makes Canvas's items match it: items are
matched by `id`, so editing one updates it, deleting one deletes it, and an
item without an `id` is created. Canvas then assigns IDs, so `push` rewrites
the file with them; commit the result. The API creates only questions
(`entry_type: Item`); stimuli and item-bank entries must be added in Canvas
and pulled, after which they can be reordered or removed.

New Quizzes signs file URLs with a token that expires after a few hours.
canvas-sync drops the token, which Canvas restores on its own, so files stay
stable and no credentials end up in git.

## Markdown pages

Any HTML type also accepts `name.md` in place of `name.html`. The header is
the same, plus two keys that are used for rendering rather than sent:

```markdown
<!--canvas
title: Home Page
front_page: true
layout: home
var.heading: Computing Infrastructure
-->
Welcome. This course covers:

- [the syllabus](page:syllabus)
- ![a diagram](file:banner)
```

Rendering happens on every `status` and `push`:

1. The Markdown becomes HTML (CommonMark with GitHub tables, task lists and
   strikethrough; raw HTML passes through).
2. Each element gets the inline style from `render.styles` for its tag.
   Canvas strips `<style>` blocks, so inline styles are the only way to
   style content. A `style` written in raw HTML is appended and wins.
3. `page:slug` links become course page URLs, and `file:alias` links and
   images become the URLs in `render.files`, which keeps Canvas's opaque
   file IDs in one place.
4. With `layout: home`, the result is placed in `layouts/home.html`, a Go
   [text/template](https://pkg.go.dev/text/template) that receives `.Title`,
   `.Content`, `.Vars` (the `var.*` keys), `.Meta` (every header key) and
   `.Course.URL`, and can call `{{ file "alias" }}`, `{{ page "slug" }}` and
   `{{ template "other.html" . }}` for partials in the same directory.

The rendered HTML is what is hashed and pushed, so editing a layout or a
style marks every page that uses it as modified. Markdown files only go one
way: an edit made in Canvas is reported, but `pull` never overwrites the
Markdown, and `push -force` replaces the Canvas edit.

`examples/cdol-infra` holds the CDOL home page as `pages/home-page.md` with
its banner, navigation and footer in `layouts/`.

## Usage

```sh
export CANVAS_TOKEN=...          # Account > Settings > New access token
canvas-sync status
canvas-sync pull
canvas-sync push -n              # preview
canvas-sync push
canvas-sync push -prune          # also delete what was deleted locally
canvas-sync dupes                # find copies left by course imports
canvas-sync push -C ../other-course ../other-course/pages/home.html
```

`status` reports each file as new locally, modified locally, modified in
Canvas, modified in both, deleted on either side, or only in Canvas.

Canvas rewrites the HTML it receives, so a pushed page never comes back
byte for byte. Changes are tracked through `.canvas-state.json` instead: a
hash of each file as last synced, and a version of the Canvas object, which
is its `updated_at` where Canvas reports one and otherwise a hash of its
synced content. Neither `push` nor `pull` overwrites an edit made on the
other side unless you pass `-force`. `-force` also lets `push` adopt an
existing Canvas object with the same title instead of creating a duplicate.

Deleting a file and running `push -prune` deletes the object in Canvas,
unless it was edited in Canvas since the last sync (add `-force`). Without
`-prune`, deletions are only reported.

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
canvas-sync push -prune -n       # review
canvas-sync push -prune
```

Modules duplicated by the import are not managed by canvas-sync; remove
them in Canvas. Deleted pages can be restored from the course's
`/undelete` page.

## Running in CI

In CI the course repository is the source of truth, so run `push -force`:

```sh
go build -o canvas-sync ./cmd/canvas-sync   # from a checkout of this repo
CANVAS_TOKEN=$CANVAS_TOKEN ./canvas-sync push -force -C path/to/course
```

`push` updates `.canvas-state.json` (and quiz files, with new item IDs).
Commit them back so later runs skip unchanged files and quizzes do not gain
duplicate items. If the state is not committed, later runs still converge
for HTML content: files changed since the committed state are pushed again,
and new files are matched to the Canvas objects they created by title. The
exception is a title changed before its state was committed, which creates
a duplicate.

## Adding a content type

HTML-bodied types are described as data in `internal/resource/kind.go`;
anything with the usual `/api/v1/courses/:id/<collection>` endpoints can be
added as another `resource.Kind`. Types with other shapes implement the
`kind.Kind` interface, as `internal/newquiz` does. Register either in
`course.Kinds`.
