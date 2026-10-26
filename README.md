# cdol-infra-canvas

Content for the CDOL Computing Infrastructure Canvas course, plus
`canvas-sync`, a small tool that keeps it in sync with Canvas.

## Layout

```
canvas.json           Canvas instance and course ID
pages/*.html          course pages
assignments/*.html    assignment descriptions
.canvas-state.json    written by canvas-sync; commit it
cmd/, internal/       the tool
```

Each content file is raw HTML with a metadata header:

```html
<!--canvas
title: Lab 1: Slurm basics
published: false
points_possible: 10
submission_types: online_upload
due_at: 2026-11-20T23:59:00-07:00
-->
<p>The HTML body, sent to Canvas as-is.</p>
```

Only the keys present in the header are sent, so anything you leave out
(for example a due date set through the Canvas UI) is left alone. An empty
value (`due_at:`) clears that field in Canvas.

| Kind | Keys |
|---|---|
| page | `title`, `published`, `front_page`, `editing_roles` |
| assignment | `title`, `published`, `points_possible`, `grading_type`, `submission_types`, `due_at`, `unlock_at`, `lock_at` |

## Usage

```sh
export CANVAS_TOKEN=...          # Account > Settings > New access token
go run ./cmd/canvas-sync status
go run ./cmd/canvas-sync pull    # bring existing Canvas content into the repo
go run ./cmd/canvas-sync push -n # preview
go run ./cmd/canvas-sync push
go run ./cmd/canvas-sync push pages/home.html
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

## Adding a content type

Content types are described as data in `internal/resource/kind.go`. Anything
with the usual `/courses/:id/<collection>` list/get/create/update endpoints
(discussions, announcements) can be added as another `Kind`.
