# canvas-sync

Keeps a Canvas course's pages, assignments, discussions, quizzes and modules
in sync with files in a git repository. Each course lives in its own repository with
a `course.yml` at its root; this repository holds only the tool and an
example course in `examples/cdol-infra/`.

## Course repository layout

```
course.yml           Canvas instance, course ID, content and rendering settings
pages/                pages (.html, or .md rendered through layouts)
assignments/          assignment descriptions
discussions/          discussion topics, graded or not
quizzes/              New Quizzes, one YAML file each, items included
classic-quizzes/      classic quiz settings and descriptions
modules/              modules, one YAML file each, listing synced files
layouts/              templates for Markdown pages (optional)
.canvas-state.json    written by canvas-sync; commit it
```

Start one from any URL inside an existing course:

```sh
canvas-sync init -C my-course https://canvas.ualberta.ca/courses/37629
```

This writes `course.yml` and the content directories. If `CANVAS_TOKEN` can
read the course, it also records the course name and pulls everything.
Without access it leaves an empty scaffold; run `pull` once access works.
Run `git init` in the new directory yourself.

### `course.yml`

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
  modules:
    dir: modules

vars:                          # optional; see "Markdown pages"
  instructor: Ayrton Chilibeck
  term_end: 2026-12-10T23:59:00-07:00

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
| `quizzes` | New Quizzes, `/api/quiz/v1/.../quizzes` and their items | `.yml`, or `.md` text quizzes |
| `classic_quizzes` | `/api/v1/.../quizzes`; settings and description, not questions | `.html` or `.md` |
| `modules` | `/api/v1/.../modules` and their items | `.yml` |

Kinds are synced in this order, modules last, so that a module can list
content created in the same push.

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

A discussion's `points_possible` and `due_at` belong to its assignment;
setting either makes the discussion graded.

Canvas ignores some invalid values without an error (a malformed date on a
graded discussion, for one). After each push, the values sent are compared
with what Canvas reports, and any it did not keep are printed as warnings.

| Key | Header keys |
|---|---|
| pages | `title`, `published`, `front_page`, `editing_roles` |
| assignments | `title`, `published`, `points_possible`, `grading_type`, `submission_types`, `due_at`, `unlock_at`, `lock_at` |
| discussions | `title`, `published`, `discussion_type`, `pinned`, `require_initial_post`, `allow_rating`, `delayed_post_at`, `lock_at`, `points_possible`, `due_at` |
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

### Text quizzes

A quiz can also be written as `quizzes/name.md` in the plain-text format of
[text2qti](https://github.com/gpoore/text2qti), so that questions are
content and canvas-sync generates the item structure, choice IDs and HTML:

```text
---
title: Assignment 1
published: false
due_at: "{{ .Vars.a1_due }}"
---
Quiz description: Answer every question.

Title: Predictors
Points: 0.5
1.  Which predictor had the fewest mispredictions?
a)  `LocalBP()`
*b) `TAGE()`
...  TAGE is the best here.

2.  What was the L1D miss rate?
=   0.028695 +- 10%

3.  Explain execute-in-execute.
____
!   Grader notes: execution happens in the execute stage.
```

Everything text2qti reads is supported except question groups and
executable code blocks: multiple choice (`*a)`), true/false, multiple
answers (`[*]`, `[ ]`), short answer (`*   answer`), numerical (`=   5`,
`=   x +- m`, `=   x +- m%`, `=   [min, max]`), essay (`____`), file upload
(`^^^^`), general, correct, incorrect and per-choice feedback (`...`, `+`,
`-`), solutions (`!`, an essay's grader notes), `Title:`, `Points:`, quiz
options (`Shuffle answers: true`, ...), comments (`%`, `COMMENT`) and inline
LaTeX (`$x^2$`). Text is Markdown, so `file:` and `page:` links work. Line
rules are text2qti's: markers start at column 0 and continuation lines are
indented to the text's start.

canvas-sync adds, as extensions text2qti does not read:

| Extension | Syntax |
|---|---|
| Front matter | `---` YAML with title, published, points_possible, due dates, instructions, quiz_settings |
| Fill in multiple blanks | `[[answer]]` in question text; `[[~2: answer]]` (edit distance), `[[contains: x]]`, `[[regex: p]]`, `[[select: *right \| wrong]]` (dropdown) |
| Formula questions | `Formula: 1 / (1 - F + F/n)`, `Var: F [0, 1] 2` (range, decimal places), `Answers: 10 +- 1% sci` |
| Precise numerical answers | `=   1.345 sig 4`, `=   1.35 dp 2`, exact decimals, several `=` lines |
| Upload file types | `^^^^ pdf, zip` |
| Existing items | `Id: 1502689` before a question or text region |
| Verbatim items | a ` ```item ` block holding a New Quizzes item as YAML |

Text regions (`Text title:`, `Text:`) are New Quizzes stimuli. The API can
neither create nor change stimuli or item banks, so a stimulus needs the
`Id:` of one made in Canvas, and push never changes it (it warns if the
text was edited). Formula solutions are generated by evaluating the formula
at values chosen deterministically from the question.

A text quiz has no item IDs. On push, its questions are matched to the
quiz's items in Canvas: unchanged questions by content, edited ones by
their place between unchanged neighbours (preferring the candidate whose
text or answers are unchanged), so inserting, editing and deleting
questions updates the quiz in place and keeps students' responses with
their questions. Like Markdown pages, text quizzes only go one way.

```sh
canvas-sync quiz convert -w quizzes/quiz-1.yml   # replace a pulled quiz with its text form
canvas-sync quiz build quizzes/quiz-1.md         # print the structured .yml it compiles to
canvas-sync quiz check quizzes/*.md              # validate
canvas-sync quiz check -text2qti quizzes/x.md    # also reject extensions
canvas-sync quiz export quizzes/x.md > x.txt     # a file text2qti reads, for QTI export
```

`convert` turns HTML into Markdown (dropping styling), questions with no
text form into ` ```item ` blocks, and Canvas's default "Question N" titles
into titles taken from the question text. Its output always compiles. The
first push after converting rewrites the items' HTML once.

### Modules

Each module is one YAML file. Items refer to synced content by the path of
its file, so they survive renames in Canvas and can point at content that
is created in the same push:

```yaml
name: Week 1
published: true
prerequisites: [modules/orientation.yml]
items:
  - header: Readings
  - content: pages/syllabus.md
    completion: {type: must_view}
  - content: quizzes/quiz-1.yml
    indent: 1
  - url: https://example.com/slides
    title: Slides
    new_tab: true
  - type: File                 # files and tools are not synced, so they
    content_id: "9082184"      # are referred to by their Canvas IDs
    title: midterm-solutions.pdf
```

Like quizzes, a module file mirrors the module: `push` matches items by
`id`, updates, adds, deletes and reorders them to match the file, and
rewrites the file with the IDs of new items. A content item takes its title
and publication from its content; only headers, links, files and tools
have their own. Content that is linked from a module but not synced is
pulled as `type` with `content_id` or `page_url`.

## Markdown pages

Any HTML type also accepts `name.md` in place of `name.html`. Its header can
be YAML front matter (or the same `<!--canvas` comment as HTML files), plus
`layout` and `vars`, which are used for rendering rather than sent:

```markdown
---
title: Home Page
front_page: true
layout: home
due_at: "{{ .Vars.term_end }}"   # header values may use templates
vars:
  heading: Computing Infrastructure
---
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
   `.Content`, `.Vars`, `.Meta` (every header key) and `.Course.URL`, and
   can call `{{ file "alias" }}`, `{{ page "slug" }}` and
   `{{ template "other.html" . }}` for partials in the same directory.

`.Vars` holds `course.yml`'s `vars`, overridden by the page's `vars` (or
`var.name` keys in a comment header). Header values containing `{{` are
executed as templates with the same data, so dates and names can live once
in `course.yml`. The Markdown body is not a template, so code samples with
braces are safe. YAML timestamps in vars keep the text they were written
as, which is the form Canvas accepts.

The rendered HTML is what is hashed and pushed, so editing a layout or a
style marks every page that uses it as modified. Markdown files only go one
way: an edit made in Canvas is reported, but `pull` never overwrites the
Markdown, and `push -force` replaces the Canvas edit.

`examples/cdol-infra` holds the CDOL home page as `pages/home-page.md` with
its banner, navigation and footer in `layouts/`, and the instructor's name
and Discord link in `course.yml`'s vars.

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

Modules duplicated by the import show up in the report too. Deleting a
page also removes the module items that link to it, so decide which copy
of each module to keep first, then keep the content that module links to;
after `push -prune`, run `pull` to update the affected module files. Deleted pages can be restored from the course's
`/undelete` page.

## Running in CI

In CI the course repository is the source of truth, so run `push -force`:

```sh
go build -o canvas-sync ./cmd/canvas-sync   # from a checkout of this repo
CANVAS_TOKEN=$CANVAS_TOKEN ./canvas-sync push -force -C path/to/course
```

`push` updates `.canvas-state.json` (and quiz and module files, with new
item IDs). Every command warns while the state file has uncommitted
changes. Commit them back so later runs skip unchanged files and quizzes do not gain
duplicate items. If the state is not committed, later runs still converge
for HTML content: files changed since the committed state are pushed again,
and new files are matched to the Canvas objects they created by title. The
exception is a title changed before its state was committed, which creates
a duplicate.

## Adding a content type

HTML-bodied types are described as data in `internal/resource/kind.go`;
anything with the usual `/api/v1/courses/:id/<collection>` endpoints can be
added as another `resource.Kind`. Types with other shapes implement the
`kind.Kind` interface, as `internal/newquiz` does; one that refers to other
synced content implements `kind.Linker`, as `internal/modules` does.
Register any of them in
`course.Kinds`.
