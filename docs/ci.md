# Running in CI

Publishing a course from its repository with GitLab CI/CD or GitHub
Actions.

In CI the course repository is the source of truth: merge requests preview
what would change, and the default branch publishes, then commits
`.canvas-state.json` (and `.quiz.yml` files push rewrote with new IDs) back
with `[skip ci]`, so the next run knows what is synced. One sync runs at a
time.

`canvas-sync init --ci gitlab` (or `--ci github`) writes the course's CI
configuration; its comments list what to set up.

## GitLab

`templates/canvas-sync.yml` is a reusable CI/CD component, also usable as a
plain `include: project:`. A course's `.gitlab-ci.yml` includes it:

```yaml
stages: [test, deploy]

include:
  - component: $CI_SERVER_FQDN/cs/429/tooling/teaching-assistant/canvas-sync/canvas-sync@main
    inputs:
      tool-ref: main
```

| Job | When | Does |
|---|---|---|
| `canvas:build` | every pipeline | builds canvas-sync once, for the other jobs |
| `canvas:check` | every pipeline | `canvas-sync check`, offline; needs no token |
| `canvas:preview` | merge requests | `status` and `push --dry-run`: what merging would change |
| `canvas:publish` | the default branch | `push` (with `--force`, and `--prune` if asked), then commits the sync state back |
| `canvas:drift` | scheduled pipelines | `status`; fails when the course was edited in Canvas |
| `canvas:pull` | by hand on the default branch, or scheduled with `CANVAS_SYNC_PULL=true` | `pull --staff-only` into a new branch, pushed with a merge request |

Inputs: `tool-repository` (defaults to this project), `tool-ref` (pin a
release tag), `directory`, `force` (default true), `prune`, `image`,
`check-stage`, `publish-stage`.

Setting up a course project:

1. Under Settings > CI/CD > Variables, add masked variables:
   `CANVAS_TOKEN`, a Canvas API token of a teacher in the course, and
   `CANVAS_SYNC_PUSH_TOKEN`, a project access token (role Maintainer, scope
   `write_repository`), which commits the sync state and pushes the pull
   job's branches; the job token cannot push.
2. Under the canvas-sync project's Settings > CI/CD > Job token
   permissions, allow the course project: the jobs clone canvas-sync with
   the job token.
3. Under Build > Pipeline schedules, add a daily schedule on the default
   branch for drift reports, with `CANVAS_SYNC_PULL=true` to also open
   merge requests for edits staff made in Canvas.

The drift job fails when anything changed in Canvas since the last sync
(`modified in Canvas`, `modified in both`, `deleted in Canvas`, `only in
Canvas`); changes waiting to be published do not fail it. Publishing again
overwrites Canvas's edits, since `force` is on; to keep them, run the pull
job, which brings edits by teachers, TAs and designers back as a merge
request and leaves out students' (see `pull --staff-only`). Edits to pages
written in Markdown cannot be pulled; the job log lists them.

Files kept in Git LFS are fetched by GitLab's runner when it checks the
repository out. `scripts/ci-sync.sh` runs `git lfs pull` when git-lfs is
installed, and otherwise stops if any LFS file is still a pointer.

This repository's own `.gitlab-ci.yml` tests every change and turns
version tags (`1.2.0`) into releases, which publish the component to the
CI/CD catalog once the project is marked as a catalog resource.

## GitHub

This repository is also a composite action. `canvas-sync init --ci github`
writes `.github/workflows/canvas.yml`; point its `uses:` at where
canvas-sync is hosted, and add a `CANVAS_TOKEN` secret. The workflow checks
out with `lfs: true`. Inputs: `canvas-token`, `directory`, `dry-run`,
`force` (default true), `prune`, `commit` (default true).

## Elsewhere

Build canvas-sync and run `scripts/ci-sync.sh` (publish or preview),
`scripts/ci-drift.sh` and `scripts/ci-pull.sh` with the environment
variables documented at their tops.
