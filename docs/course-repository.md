# The course repository

How a course repository is laid out, what each kind of file holds, and how modules, files and assignment groups work.

## Course repository layout

A course is organized by module. Each module is a directory holding a
`module.yml`, which lists the module's items in order, beside the module's
content. A file's name says what it is:

```
course.yml                                Canvas instance, course ID, grading, rendering
modules/week-1/module.yml                 the module: settings and items, in order
modules/week-1/overview.page.md           a page (.page.md, or .page.html)
modules/week-1/lab-1.assignment.md        an assignment
modules/week-1/check-in.discussion.md     a discussion topic, graded or not
modules/week-1/caches.quiz.md             a New Quiz (.quiz.md text, or .quiz.yml)
modules/week-1/slides.pdf                 a file, uploaded to Canvas (any other name)
unfiled/syllabus.page.md                  content in no module
bank/caches/amat.question.md              a question file, which text quizzes include
layouts/                                  templates for Markdown files (optional)
.canvas-state.json                        written by canvas-sync; commit it
.gitattributes                            keeps large files in Git LFS (written by init)
```

The name, not the directory, decides: content can be anywhere, and moving
it between directories changes nothing in Canvas. `pull` writes new
content into the directory of the first module that lists it, or into
`unfiled/`, and new modules as directories under `modules/`.

Start a repository from any URL inside an existing course:

```sh
canvas-sync init -C my-course https://canvas.ualberta.ca/courses/37629
```

This writes `course.yml`. If `CANVAS_TOKEN` can read the course, it also
records the course name and assignment groups and pulls everything.
Without access it writes only `course.yml`; run `pull` once access works.
Run `git init` in the new directory yourself.

### `course.yml`

```yaml
canvas:
  base_url: https://canvas.ualberta.ca
  course_id: 37629

# Optional. When present, only the listed types are synced.
content:
  pages: {}
  assignments:
    defaults:                  # header values used when a file omits them
      published: false
  quizzes:
    mode: pull                 # kept up to date from Canvas, never pushed
  modules: {}

grading:                       # optional; see "Assignment groups"
  weighted: true
  groups:
    - name: Labs
      weight: 60
    - name: Quizzes
      weight: 40
      drop_lowest: 1

outcomes: outcomes.csv         # optional; see "Outcomes"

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
| `pages` | `/api/v1/.../pages` | `name.page.html` or `.page.md` |
| `assignments` | `/api/v1/.../assignments`, excluding quizzes and graded discussions | `name.assignment.html` or `.md` |
| `discussions` | `/api/v1/.../discussion_topics` (not announcements) | `name.discussion.html` or `.md` |
| `quizzes` | New Quizzes, `/api/quiz/v1/.../quizzes` and their items | `name.quiz.yml`, or `.quiz.md` text quizzes |
| `modules` | `/api/v1/.../modules` and their items | `module.yml` |
| `files` | `/api/v1/.../files` and folders | any other file under `modules/` or `unfiled/` |

Kinds are synced in this order, files first and modules last, so that
content can link to files and a module can list content created in the
same push. Classic quizzes are not synced; a module
lists one by its Canvas ID (`type: Quiz`, `content_id`).

## HTML files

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
| assignments | `title`, `published`, `points_possible`, `grading_type`, `group`, `submission_types`, `due_at`, `unlock_at`, `lock_at` |
| discussions | `title`, `published`, `discussion_type`, `pinned`, `require_initial_post`, `allow_rating`, `delayed_post_at`, `lock_at`, `points_possible`, `group`, `due_at` |

`group` is an assignment group's name; see "Assignment groups".

## Markdown pages

Any HTML type also accepts `name.page.md` in place of `name.page.html` (and
so on for the other kinds). Its header can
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
3. Links to files of the repository become their Canvas URLs (see
   [Links](#links)), `page:slug` links course page URLs, and `file:alias`
   links and images the URLs in `render.files`, for files in Canvas that
   the repository does not hold.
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
Markdown, and `push --force` replaces the Canvas edit.

`examples/cdol-infra` holds the CDOL home page as `unfiled/home-page.page.md` with
its banner, navigation and footer in `layouts/`, and the instructor's name
and Discord link in `course.yml`'s vars.

## Links

A Markdown link (or image, or raw HTML `href` and `src`) can name any file
canvas-sync syncs by its path, and becomes that object's Canvas URL:

```markdown
See [the syllabus](unfiled/syllabus.pdf) and [Lab 1](modules/week-1/lab-1.assignment.md#part-2),
![a diagram](./img/diagram.png) beside this page, and [the quiz](./caches.quiz.md).
```

A path is from the repository root, so a link stays right when the page
that holds it moves. A path starting with `./` or `../` is relative to the
Markdown file instead (in a question file, to the question file). A path
starting with `/` is from the root too, unless no file has it, in which
case it is kept as a Canvas path such as `/courses/123/pages/x`. Any other
path must name a synced file: `check` reports one that does not.

Files link to their file page (an image to its preview), pages to their
URL, assignments, quizzes and discussions to theirs, and modules to their
place on the Modules page; a `#fragment` is kept. Content created in the
same push as a page that links to it is linked once it exists: push sends
the page again. `canvas-sync mv` rewrites links to what it moves. Links in
`.html` files are left as written.

## Modules

A module is a `module.yml` in its own directory. Items refer to synced
content by the path of its file, relative to the module's directory (or
from the repository root with a leading `/`), so they survive renames in
Canvas and can point at content created in the same push. The order of
`items` is the order in Canvas; file names play no part in it.

```yaml
name: Week 1
published: true
position: 2
prerequisites: [../orientation]   # module directories, or Canvas module IDs
items:
  - header: Readings
  - overview.page.md              # a content item, by path
  - content: caches.quiz.md
    indent: 1
    completion: {type: must_view}
  - /unfiled/syllabus.page.md
  - url: https://example.com/slides
    title: Slides
    new_tab: true
  - content: slides.pdf            # a synced file, titled by its name
    title: Lecture slides         # unless given a title
  - type: ExternalTool            # tools, and files that are not synced,
    content_id: "9082184"         # are referred to by their Canvas IDs
    title: Gradescope
```

`push` makes the module's items match the file. It matches each item to an
existing Canvas item by what it links to (preferring one with the same
title and URL, so editing a header or a link updates it in place), then
adds, deletes and reorders items. `module.yml` holds no Canvas IDs and push
never rewrites it, so comments and formatting are yours; `pull` rewrites a
module changed in Canvas only with `--force`. A content item takes its
title and publication from its content; only headers, links, files and
tools have their own. Content that is linked from a module but not synced
is pulled as `type` with `content_id` or `page_url`.

Setting a module's `published` publishes or unpublishes all of its items in
Canvas, so push sends it only when it changes, and warns.

## Files

Any file under `modules/` or `unfiled/` whose name gives no content type
(`syllabus.pdf`, `img/diagram.png`, `slides.pptx`) is uploaded to Canvas.
Its folder in Canvas follows its path: `modules/week-1/syllabus.pdf` goes
in the folder `modules/week-1`, and `unfiled/` stands for the top of the
course's files, so `unfiled/logo.png` is at the top. Hidden files
(`.DS_Store`) and `.md`, `.html` and `.yml` files without a content type
are not uploaded; files elsewhere in the repository (`README.pdf`,
`bank/`) are not either.

Files are pushed, not pulled: the repository is their source. `status`
and `pull` leave out files that are only in Canvas, and `pull` does not
overwrite a file changed in Canvas, unless given `--files`; `pull --files`
downloads them, a file in a Canvas folder under `modules/` to the same
path and any other into `unfiled/` under its folder's path.

A module lists a file by its path like any other item, and Markdown links
to one by its path (see [Links](#links)):

```markdown
Read [the syllabus](./syllabus.pdf), and see the diagram:

![Cache hierarchy](./img/diagram.png)
```

Push uploads files first, then renders the content that links to them
with their Canvas URLs. Changing a file uploads it over the old one;
Canvas gives it a new ID and moves module items and links to it, and push
updates the pages that link to it. Moving a file locally (with
`canvas-sync mv`, which keeps its sync state and rewrites links to it)
moves it in Canvas. `check` reports files in a module's directory that
neither the module nor any page refers to.

Who can see a file is set with git attributes in `.gitattributes`, so a
pattern sets it for many files:

```gitattributes
modules/*/solutions/** canvas-access=hidden
modules/week-5/*.pdf   canvas-unlock-at=2026-11-02T08:00:00-07:00
```

| Attribute | Values |
|---|---|
| `canvas-access` | `published` (the default), `hidden` (only through links to it, not in the Files list), `unpublished` |
| `canvas-unlock-at`, `canvas-lock-at` | times (RFC 3339) from and until when students can see it |

Changing only a file's attributes updates it without uploading it again;
`check` reports values it does not know.

Large files belong in Git LFS rather than in the repository's history.
`init` writes a `.gitattributes` that keeps documents, slides, video,
audio and archives in LFS (small images stay in git); run
`git lfs install` once per machine. canvas-sync refuses to upload a file
that is still an LFS pointer, and the CI templates fetch LFS files first.
For an LFS file unchanged since it was staged, `status` takes its hash from
git's pointer rather than reading the file, so large files cost nothing
until they change.

## Assignment groups

`grading:` in `course.yml` lists the gradebook's assignment groups in
order, with optional `weight` (percent), `drop_lowest` and `drop_highest`,
and `weighted` sets whether the final grade weights them. Assignments,
graded discussions and New Quizzes join a group by name:
`group: Labs`. `status` shows groups that differ from Canvas; `push`
creates and updates them before pushing content, and with `--prune` deletes
groups that are not listed, unless they still hold assignments (Canvas
would delete those too). Without `grading:`, groups are left as they are in
Canvas and `group:` may name any of them. `init` writes
the course's current groups.

## Outcomes

A course's learning outcomes live in one CSV file, named by `course.yml`'s
`outcomes:`, in the format Canvas itself imports and exports outcomes in:

```csv
vendor_guid,object_type,title,description,display_name,calculation_method,calculation_int,mastery_points,parent_guids,workflow_state,ratings,,,,,
caches,group,Caches,,,,,,,,,,,,,
co1,outcome,Explain cache behaviour,<p>Explain hits and misses.</p>,CO1,decaying_average,65,3,caches,,4,Exceeds,3,Meets,0,Does not meet
```

Each row is an outcome or a group, named by a `vendor_guid` that must not
change: push imports the file with Canvas's outcomes import, which updates
outcomes in place by it. `parent_guids` names the groups an outcome or group
is in (defined on earlier rows); `ratings` are points and description pairs,
highest first. `check` reports what Canvas's import would reject, by line.
Removing a row deletes nothing; set its `workflow_state` to `deleted`. Pull
writes the course's outcomes as the file (`pull outcomes.csv` to start one
from an existing course); outcomes made in Canvas without a `vendor_guid`
get Canvas's own, `canvas_outcome:123`.

Content refers to outcomes by `vendor_guid`:

- `[CO1](outcome:co1)` in Markdown links to the outcome's page in Canvas,
  and `[](outcome:co1)` gets its name as the text: "CO1: Explain cache
  behaviour".
- Layouts and header templates have `{{ (outcome "co1").Title }}`
  (`.DisplayName`, `.Description`, `.Group`, `.URL`) and
  `{{ range outcomes }}...{{ end }}`, every outcome of the file in order, for
  a syllabus's list of outcomes.
- An assignment's `outcomes: co1, co2` header, or a quiz's `outcomes: [co1,
  co2]` in its front matter (or YAML), aligns it with those outcomes. Canvas
  aligns whole assignments through rubrics, so push gives it a rubric of
  canvas-sync's own, titled `Outcomes: <title>`, with a criterion per
  outcome; it is not used for grading, so the points stay as they are. Push
  updates the rubric in place, keeping assessments made with it, and
  deletes it when the header goes; pull reads the header back from it. An
  assignment with a rubric of someone else's cannot have an `outcomes:`
  header.

Single quiz questions can only be aligned in New Quizzes, whose alignments
the API cannot make, but canvas-sync's pushes keep them: a question keeps
its alignment when its text changes. `canvas-sync outcomes` reports what
each outcome is aligned with, questions included:

```
CO1  Explain cache behaviour
    modules/week-1/caches.quiz.md, the whole quiz (rubric)
    modules/week-1/caches.quiz.md, question 3 (Write-back)
CO2  Design a memory hierarchy
    not aligned
```

## Ignored files

Files git ignores are not synced, and neither are files matching
`.canvasignore` at the course root, which uses gitignore syntax and also
covers files git tracks (drafts, notes, a template you keep beside the
content). Ignoring a file never deletes anything in Canvas: an ignored file
that was synced is simply left alone, and Canvas objects whose file would
be ignored are not pulled. Patterns are relative to the top of the git
repository. Outside a git repository nothing is ignored.
