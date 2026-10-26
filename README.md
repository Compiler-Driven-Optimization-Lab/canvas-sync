# canvas-sync

Keeps a Canvas course's pages and assignment descriptions in sync with raw
HTML files in a git repository. Each course lives in its own repository
with a `.course.yml` at its root; this repository holds only the tool and an
example course in `examples/cdol-infra/`.

## Course repository layout

```
.course.yml           Canvas instance, course ID and content mappings
pages/*.html          course pages
assignments/*.html    assignment descriptions
.canvas-state.json    written by canvas-sync; commit it
```

### `.course.yml`

```yaml
canvas:
  base_url: https://canvas.ualberta.ca
  course_id: 37629

# Optional. Lists the content types to sync, keyed by Canvas collection.
# When omitted, pages and assignments are both synced from pages/ and
# assignments/.
content:
  pages:
    dir: pages                 # local directory, relative to the repo root
  assignments:
    dir: assignments
    defaults:                  # header values used when a file omits them
      published: false
```

Unknown keys, unknown content types and invalid defaults are errors.

### Content files

Each file is raw HTML with a metadata header:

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

| Kind | Keys |
|---|---|
| pages | `title`, `published`, `front_page`, `editing_roles` |
| assignments | `title`, `published`, `points_possible`, `grading_type`, `submission_types`, `due_at`, `unlock_at`, `lock_at` |

## Usage

Start a course repository from any URL inside the course:

```sh
canvas-sync init -C my-course https://canvas.ualberta.ca/courses/37629
```

This writes `.course.yml` and the content directories. If `CANVAS_TOKEN`
can read the course, it also records the course name and pulls the
existing pages and assignments. Without access it leaves an empty scaffold;
run `pull` once access works. Run `git init` in the new directory yourself.

Then run from the course repository, or point at one with `-C`:

```sh
export CANVAS_TOKEN=...          # Account > Settings > New access token
canvas-sync status
canvas-sync pull                 # bring existing Canvas content into the repo
canvas-sync push -n              # preview
canvas-sync push
canvas-sync push -C ../other-course ../other-course/pages/home.html
```

`status` reports each file as new locally, modified locally, modified in
Canvas, modified in both, deleted on either side, or only in Canvas.

Canvas rewrites the HTML it receives, so a pushed page never comes back
byte for byte. Changes are tracked through `.canvas-state.json` instead:
a hash of each file as last synced, and Canvas's `updated_at`. Neither
`push` nor `pull` overwrites an edit made on the other side unless you pass
`-force`. `-force` also lets `push` adopt an existing Canvas page or
assignment with the same title instead of creating a duplicate.

Deletions are reported but never applied in either direction.

## Running in CI

In CI the course repository is the source of truth, so run `push -force`:

```sh
go build -o canvas-sync ./cmd/canvas-sync   # from a checkout of this repo
CANVAS_TOKEN=$CANVAS_TOKEN ./canvas-sync push -force -C path/to/course
```

`push` updates `.canvas-state.json`. Commit it back if you want later runs
to skip unchanged files. If you don't, later runs still converge: files
changed since the committed state are pushed again, and new files are
matched to the Canvas objects they created by title. The exception is a
title changed before its state was committed: the old title no longer
matches, so Canvas gets a duplicate.

## Adding a content type

Content types are described as data in `internal/resource/kind.go`. Anything
with the usual `/courses/:id/<collection>` list/get/create/update endpoints
(discussions, announcements) can be added as another `Kind`, and is then
available under `content:` in `.course.yml`.
