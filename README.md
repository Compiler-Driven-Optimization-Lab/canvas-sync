# canvas-sync

Keeps a Canvas course's pages, assignments, discussions, quizzes, modules,
files and outcomes in sync with a git repository, so a course is written, reviewed
and versioned like code and published from CI. Each course lives in its
own repository with a `course.yml` at its root; this repository holds the
tool, its CI templates, and an example course in `examples/cdol-infra/`.

```
course.yml                                Canvas instance, course ID, grading, rendering
modules/week-1/module.yml                 the module: settings and items, in order
modules/week-1/overview.page.md           a page (.page.md, or .page.html)
modules/week-1/lab-1.assignment.md        an assignment
modules/week-1/caches.quiz.md             a New Quiz, in text (or .quiz.yml)
modules/week-1/slides.pdf                 a file, uploaded to Canvas
unfiled/syllabus.page.md                  content in no module
bank/caches/amat.question.md              a question file, which text quizzes include
.canvas-state.json                        what was last synced; commit it
```

## Getting started

```sh
go build ./cmd/canvas-sync
export CANVAS_TOKEN=...      # Canvas: Account > Settings > New access token
canvas-sync init -C my-course --ci gitlab https://canvas.example.edu/courses/123
cd my-course && git init && git lfs install && git add -A && git commit -m "Import"
canvas-sync status           # what differs from Canvas
canvas-sync push --dry-run   # what a push would do
canvas-sync push
```

`init` pulls the course into the repository (a directory per module), and
writes a `.gitattributes` that keeps large files in Git LFS and, with
`--ci`, the CI configuration. From then on, edit files, `canvas-sync
check`, and push, or let CI publish what merges.

## Documentation

- [The course repository](docs/course-repository.md): layout,
  `course.yml`, HTML and Markdown files, links, modules, files and their
  access, assignment groups, outcomes, ignored files.
- [Quizzes](docs/quizzes.md): New Quizzes, text quizzes and question
  files, and QTI export (`quiz qti`).
- [Using canvas-sync](docs/commands.md): the workflow, syncing, `mv`,
  `status --json` and its [schema](docs/schema/status.schema.json),
  downloading submissions, uploading grades, duplicates.
- [Running in CI](docs/ci.md): the GitLab component and GitHub action.
- [Developing canvas-sync](docs/development.md): tests, releases, new
  content types.

Every command also has detailed help: `canvas-sync --help`,
`canvas-sync push --help`.
