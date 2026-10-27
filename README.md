# canvas-sync

Keeps a Canvas course's pages, assignments, discussions, quizzes, modules
and files in sync with files in a git repository. Each course lives in its own repository with
a `course.yml` at its root; this repository holds only the tool and an
example course in `examples/cdol-infra/`.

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

`check` also warns about content in a module's directory that its
`module.yml` does not list, and about `.md`, `.html` and `.yml` files whose
names give no kind. Link `scripts/pre-commit` as `.git/hooks/pre-commit` to
run `check` before every commit; it needs no token.
`scripts/sandbox-test.sh COURSE_URL` exercises every command end to end
against a sandbox course, deleting what it creates.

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
| assignments | `title`, `published`, `points_possible`, `grading_type`, `group`, `submission_types`, `due_at`, `unlock_at`, `lock_at` |
| discussions | `title`, `published`, `discussion_type`, `pinned`, `require_initial_post`, `allow_rating`, `delayed_post_at`, `lock_at`, `points_possible`, `group`, `due_at` |

`group` is an assignment group's name; see "Assignment groups".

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

A quiz can also be written as `name.quiz.md` in the plain-text format of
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
| Front matter | `---` YAML with title, published, points_possible, group, due dates, instructions, quiz_settings |
| Fill in multiple blanks | `[[answer]]` in question text; `[[~2: answer]]` (edit distance), `[[contains: x]]`, `[[regex: p]]`, `[[select: *right \| wrong]]` (dropdown) |
| Formula questions | `Formula: 1 / (1 - F + F/n)`, `Var: F [0, 1] 2` (range, decimal places), `Answers: 10 +- 1% sci` |
| Precise numerical answers | `=   1.345 sig 4`, `=   1.35 dp 2`, exact decimals, several `=` lines |
| Upload file types | `^^^^ pdf, zip` |
| Matching | `Match: L1 -> 1 ns` per pair, `Distractor: 1 s` for a wrong answer |
| Categorization | `Category: Hardware` with its items on indented lines below, `Distractor: Coffee` for an item in no category |
| Ordering | `1)`, `2)`, ... with the choices in their correct order; `Top label:` and `Bottom label:` |
| Question settings | a `---` block of YAML before a question: `scoring:`, `answer_points:`, `shuffle:`, essay word limits, `max_files:` (see below) |
| Question files | `Include: bank/caches/amat.question.md` (see below) |
| Existing items | `Id: 1502689` before a question or text region |
| Verbatim items | a ` ```item ` block holding a New Quizzes item as YAML |

```text
1.  Match each level to its latency.
Match: L1 -> 1 ns
Match: DRAM -> 100 ns
Distractor: 1 s

2.  Classify each component.
Category: Hardware
    TLB
    L1 cache
Category: Software
    Scheduler
Distractor: Coffee

3.  Order from fastest to slowest.
Top label: Fastest
Bottom label: Slowest
1)  L1
2)  L2
3)  DRAM
```

Matching prompts and answers and categorization text are plain text, as in
Canvas; ordering choices are Markdown. Matching scores each pair
(partial credit); categorization and ordering score only a complete
answer, the only way Canvas scores them. Hot spot questions have no text
form; keep them in ` ```item ` blocks.

A `---` block of YAML just before a question (with its `Title:` and
`Points:` lines) sets the question's options, which are Canvas's:

```text
---
answer_points: {b: 1, c: 0.5}
---
Points: 2
1.  Which level is closest to the core?
*a) L1
b)  L2
c)  L3

---
scoring: all-or-nothing
---
2.  Which are caches?
[*] L1D
[ ] TLB
[*] L2

---
max_words: 300
word_count: true
---
3.  Explain write-back caching.
____
```

| Setting | Questions | Values |
|---|---|---|
| `scoring` | multiple answers, matching | `partial` (the default) or `all-or-nothing` |
| `answer_points` | multiple choice | points by choice letter (`a` for the first choice, and so on); the correct choice is worth the question's points unless listed, the others nothing |
| `shuffle` | multiple choice, multiple answers, fill-in-the-blank dropdowns, matching, categorization | `true` or `false`; unset, the quiz's `Shuffle answers:` option decides |
| `min_words`, `max_words` | essay | a word limit, either end or both |
| `word_count` | essay | `true` shows students a word count |
| `spell_check` | essay | `true` turns on spell checking |
| `rich_text` | essay | `false` gives a plain text box instead of the rich content editor |
| `max_files` | file upload | the most files students may upload (unset, no limit) |

`quiz convert` writes these settings back from Canvas. A question with an
option they cannot express, such as choices locked in place, stays a
` ```item ` block.

A quiz's front matter is the `---` block on its first line, so a block for
the first question follows the front matter. A question file has no front
matter, so there a block on the first line belongs to the first question.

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
canvas-sync quiz convert --write modules/w1/quiz-1.quiz.yml  # replace a pulled quiz with its text form
canvas-sync quiz build modules/w1/quiz-1.quiz.md         # print the structured .yml it compiles to
canvas-sync quiz check modules/*/*.quiz.md               # validate
canvas-sync quiz qti modules/w1/x.quiz.md -o x.zip       # a QTI 1.2 package Canvas imports
canvas-sync quiz qti --version 2.1 modules/w1/x.quiz.md -o x.zip  # IMS QTI 2.1, for other systems
```

#### Question files

A question file, `name.question.md`, holds questions in the same syntax and
nothing else: no front matter, quiz options or `Id:` lines. A quiz includes
it with an `Include:` line giving its path from the repository root (a
leading `/` is allowed), and its questions take the line's place:

```text
1.  A question of this quiz's own.
____

Include: bank/caches/amat.question.md
Include: bank/caches/replacement.question.md
```

So one question can be in several quizzes, written once. Question files
are not synced themselves: a quiz that includes one shows as modified when
the file changes, and the next push updates the question in every quiz
that includes it. `check` checks question files too, even ones no quiz
includes; `mv` rewrites the `Include:` lines of a file it
moves; and `canvas-sync new question "AMAT" -b bank/caches` starts a file. Question
files are a plain alternative to New Quizzes item banks, which the API
cannot create.

`convert` turns HTML into Markdown (dropping styling), questions with no
text form into ` ```item ` blocks, and Canvas's default "Question N" titles
into titles taken from the question text. Its output always compiles. The
first push after converting rewrites the items' HTML once.

### QTI

`canvas-sync quiz qti` writes any quiz, text or structured, as a QTI
package. By default it is QTI 1.2 in the form Canvas itself exports New
Quizzes in, which Canvas imports back as a New Quiz (a QTI content
migration with "import as New Quizzes"). Every question type survives the
trip; this was checked by importing packages into the sandbox and
comparing the items with the originals:

| New Quizzes | QTI 1.2 (Canvas) | After import |
|---|---|---|
| multiple choice, true/false, multiple answers | `response_lid`, all or nothing or partial as Canvas scores it | the same, points per answer included |
| numeric: exact, margin, range, precise | `varequal` with margin or precision, and the range it stands for | the same |
| fill in multiple blanks, short answer | a response per blank, `[blank id]` in the text, Canvas's scoring algorithm per answer | the same, dropdowns included |
| formula | Canvas's `calculated` extension: formula, variables, generated solutions | the same |
| matching, categorization, ordering | Canvas's question types and extensions | the same, with ordering's end labels |
| essay | `response_str` with Canvas's options; grader notes in the metadata | the same, word limits included |
| file upload | `file_upload_question` | the same, but without type or count limits (a warning) |
| stimulus | `text_only_question` | a stimulus |
| per-question shuffle | `shuffle="Yes"` on the choices | the same |
| feedback | general, correct, incorrect and per-choice `itemfeedback` | the same |
| hot spot, item bank entries | left out, with a warning | |

The quiz's title, instructions, points and its shuffle, one question at a
time, can't go back and show correct answers options travel in Canvas's
`assessment_meta.xml`. Links and images keep pointing at Canvas, made
absolute with the course's `base_url`. To copy a quiz into another course
you manage with canvas-sync, pushing the quiz file there does the same
with nothing lost; the package is for courses and people outside it.

#### QTI 2.1

`canvas-sync quiz qti --version 2.1` writes an IMS QTI 2.1 content
package (`imsmanifest.xml`, an `assessmentTest`, and an `assessmentItem`
per question) that validates against the QTI 2.1 and IMS Content Packaging
schemas, for other assessment systems. Questions keep their scoring as
response processing, each worth its points:

| New Quizzes | QTI 2.1 |
|---|---|
| multiple choice, true/false | `choiceInteraction`, matched against the correct response |
| multiple answers | `choiceInteraction` with a mapping: each correct choice adds, each wrong one takes away, never below zero |
| numeric: exact, margin, range, precise | `textEntryInteraction` with `equal` (exact, absolute or relative tolerance), `gte`/`lte`, `equalRounded` |
| fill in multiple blanks | a `textEntryInteraction` or `inlineChoiceInteraction` per blank, sharing the points; exact answers by `stringMatch`, contains and regular expressions by `patternMatch` |
| formula | template variables drawn from each variable's range, the answer computed with QTI's math operators, rounded as Canvas rounds its solutions |
| matching | `matchInteraction` pairing prompts with answers, each correct pair worth its share |
| categorization | `matchInteraction` pairing items with categories, scored when all are right |
| ordering | shuffled `orderInteraction`, scored when the order is right; the end labels become its prompt |
| essay, file upload | `extendedTextInteraction` and `uploadInteraction`, left for a grader; an essay's grader notes become a scorer-only `rubricBlock` |
| stimulus | an item with nothing to answer (QTI 2.1 has no shared stimuli) |
| feedback | `modalFeedback`: general, on correct and incorrect answers, and on particular choices |

Canvas HTML is reduced to the XHTML subset QTI allows: styles and
attributes other than `class` go, unsupported elements give way to their
content, and relative links and images become absolute under the course's
`base_url` (they are not packaged). What QTI cannot express is printed as a
warning: answers within an edit distance (exported as exact matches,
ignoring case), regular expressions XML Schema patterns cannot express
(word boundaries, lookaround, backreferences, lazy quantifiers or flags,
left for a grader), restricted upload types, and item-bank entries (left
out).

The package also carries what Canvas's own importer reads: each item's
points as the `weight` of its `assessmentItemRef`, and each item's
interactions in the manifest's `qtiMetadata`. Imported into Canvas (a
QTI content migration, tested against the sandbox), a package gives:

| Question | Imported as a New Quiz | Imported as a classic quiz |
|---|---|---|
| multiple choice, true/false, multiple answers, essay | the same | the same (true/false as multiple choice) |
| matching, ordering | the same | matching (ordering as positions 1, 2, ... matched to the choices) |
| categorization | matching, items to categories | matching |
| numeric, fill in the blank, formula | essay: New Quizzes reads text entry as an essay, even IMS's own conformance item | fill in the blank, with the exact answer (formula with none) |
| file upload | left out | an error: Canvas's importer does not support it |
| points per answer | all or nothing | all or nothing |

Canvas imports QTI 2.1 poorly, as the table shows; use QTI 1.2 to move
a quiz into Canvas.

### Modules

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

### Files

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
to one by its path, relative to the Markdown file or from the repository
root with a leading `/`:

```markdown
Read [the syllabus](syllabus.pdf), and see the diagram:

![Cache hierarchy](img/diagram.png)
```

Push uploads files first, then renders the content that links to them
with their Canvas URLs (an image's preview URL). Changing a file uploads
it over the old one; Canvas gives it a new ID and moves module items and
links to it, and push updates the pages that link to it. Moving a file
locally (with `canvas-sync mv`, which keeps its sync state) moves it in
Canvas. A relative link that names no file is an error, which `check`
reports, as it reports files in a module's directory that neither the
module nor any page refers to. Links in `.html` files are left as written.

Large files belong in Git LFS rather than in the repository's history.
`init` writes a `.gitattributes` that keeps documents, slides, video,
audio and archives in LFS (small images stay in git); run
`git lfs install` once per machine. canvas-sync refuses to upload a file
that is still an LFS pointer, and the CI templates fetch LFS files first.

### Assignment groups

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
3. Links to files in the repository (`syllabus.pdf`, `/unfiled/logo.png`)
   become their Canvas URLs (see [Files](#files)), `page:slug` links
   course page URLs, and `file:alias` links and images the URLs in
   `render.files`, for files in Canvas that the repository does not hold.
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

## Usage

Build it with `go build ./cmd/canvas-sync` (Go 1.22 or later). Every
command has detailed help: `canvas-sync --help`, `canvas-sync push --help`.
Shell completion: `canvas-sync completion bash|zsh|fish|powershell`.

```sh
export CANVAS_TOKEN=...                # Account > Settings > New access token
canvas-sync status
canvas-sync pull
canvas-sync push --dry-run             # preview
canvas-sync push
canvas-sync push --prune               # also delete what was deleted locally
canvas-sync dupes                      # find copies left by course imports
canvas-sync -C ../other-course push unfiled/home.page.md  # paths may be relative to -C
```

`status` reports each file as new locally, modified locally, modified in
Canvas, modified in both, deleted on either side, or only in Canvas.

Canvas rewrites the HTML it receives, so a pushed page never comes back
byte for byte. Changes are tracked through `.canvas-state.json` instead: a
hash of each file as last synced, and a version of the Canvas object, which
is its `updated_at` where Canvas reports one and otherwise a hash of its
synced content (for files, of their contents' time, size and place). Neither `push` nor `pull` overwrites an edit made on the
other side unless you pass `--force`. `--force` also lets `push` adopt an
existing Canvas object with the same title instead of creating a duplicate.

Deleting a file and running `push --prune` deletes the object in Canvas,
unless it was edited in Canvas since the last sync (add `--force`). Without
`--prune`, deletions are only reported. Deletions run before anything else,
modules first, since Canvas edits a module when content it lists is
deleted.

### Ignored files

Files git ignores are not synced, and neither are files matching
`.canvasignore` at the course root, which uses gitignore syntax and also
covers files git tracks (drafts, notes, a template you keep beside the
content). Ignoring a file never deletes anything in Canvas: an ignored file
that was synced is simply left alone, and Canvas objects whose file would
be ignored are not pulled. Patterns are relative to the top of the git
repository. Outside a git repository nothing is ignored.

### Submissions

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

## Running in CI

In CI the course repository is the source of truth: pull requests preview
what would change, and the default branch publishes, then commits
`.canvas-state.json` (and `.quiz.yml` files push rewrote with new IDs)
back with `[skip ci]`, so the next run knows what is synced. Both
templates run `scripts/ci-sync.sh` and allow one sync at a time. A
course repository that keeps files in Git LFS has them fetched before the
sync (the GitHub example checks out with `lfs: true`, and the GitLab
template installs git-lfs when the repository needs it).

**GitHub.** This repository is a composite action; copy
`cmd/canvas-sync/ci/github-workflow.yml` to `.github/workflows/canvas.yml` in the
course repository, point `uses:` at where canvas-sync is hosted, and add a
`CANVAS_TOKEN` secret. Inputs: `canvas-token`, `directory`, `dry-run`,
`force` (default true), `prune`, `commit` (default true).

**GitLab.** `templates/canvas-sync.yml` is a reusable CI/CD component
(also usable as a plain `include: project:`); copy
`cmd/canvas-sync/ci/gitlab-ci.yml` to the course repository's `.gitlab-ci.yml`.
It runs:

| Job | When | Does |
|---|---|---|
| `canvas:build` | every pipeline | builds canvas-sync once, for the other jobs |
| `canvas:check` | every pipeline | `canvas-sync check`, offline; needs no token |
| `canvas:preview` | merge requests | `status` and `push --dry-run`: what merging would change |
| `canvas:publish` | the default branch | `push` (with `--force`, and `--prune` if asked), then commits the sync state back |
| `canvas:drift` | scheduled pipelines | `status`; fails when the course was edited in Canvas |

Inputs: `tool-repository`, `tool-ref` (pin a release tag), `directory`,
`force` (default true), `prune`, `image`, `check-stage`, `publish-stage`.
Set `CANVAS_TOKEN` and `CANVAS_SYNC_PUSH_TOKEN` (a project access token
with `write_repository`, since the job token cannot push) as masked CI/CD
variables, and allow the course project under the canvas-sync project's
job token permissions, since the jobs clone canvas-sync with the job
token. Add a daily pipeline schedule for drift reports. This repository's
own `.gitlab-ci.yml` tests every change and turns version tags (`1.2.0`)
into releases, which publish the component to the CI/CD catalog once the
project is marked as a catalog resource.

Elsewhere, build canvas-sync and run the script with the environment
variables documented at its top.

## Adding a content type

HTML-bodied types are described as data in `internal/resource/kind.go`;
anything with the usual `/api/v1/courses/:id/<collection>` endpoints can be
added as another `resource.Kind`, with a `Suffix` naming its files. Types with other shapes implement the
`kind.Kind` interface, as `internal/newquiz` does; one that refers to other
synced content implements `kind.Linker`, and `kind.Relative` when it refers
to files by relative path, as `internal/modules` does. One whose objects'
place in Canvas follows their files' paths implements `kind.Located`, as
`internal/files` does. Register any of them in `course.Kinds`.
