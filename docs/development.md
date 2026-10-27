# Developing canvas-sync

Extending canvas-sync, testing changes, and releasing it.

## Building and testing

```sh
go build ./cmd/canvas-sync          # Go 1.22 or later
go vet ./... && go test ./...       # offline: unit tests and fake Canvas servers
CANVAS_TOKEN=... scripts/sandbox-test.sh https://canvas.example.edu/courses/123
```

`scripts/sandbox-test.sh` exercises every command end to end against a
real course: init, push, edits on both sides, conflicts, `mv`, assignment
groups, quizzes and question files, files (upload, links, replacement,
access, moves), `.canvasignore`, the reports, and pruning. Everything it
creates is named `e2e-<time>` and deleted at the end, even when a step
fails. Run it only on a sandbox course, and not while anything else
changes that course.

The pipeline in `.gitlab-ci.yml` checks formatting, vets and tests every
change, and syntax-checks the CI scripts.

## Releasing

Tag a version without a `v` (`1.2.0`, as the CI/CD catalog wants): the
pipeline turns the tag into a release, which publishes the GitLab
component. Courses pin it with `@1.2.0` and `tool-ref: 1.2.0`, and
`canvas-sync --version` reports it, from `git describe` in CI builds.

## Adding a content type

HTML-bodied types are described as data in `internal/resource/kind.go`;
anything with the usual `/api/v1/courses/:id/<collection>` endpoints can be
added as another `resource.Kind`, with a `Suffix` naming its files and a
`Link` for Markdown links to it. Types with other shapes implement the
`kind.Kind` interface, as `internal/newquiz` does; one that refers to other
synced content implements `kind.Linker`, and `kind.Relative` when it refers
to files by relative path, as `internal/modules` does. One whose objects'
place in Canvas follows their files' paths implements `kind.Located`, as
`internal/files` does, and one whose objects people other than staff can
change implements `kind.Editor`, for `pull --staff-only`. Register any of
them in `course.Kinds`; a test keeps `docs/schema/status.schema.json`'s
list of kinds in step.
