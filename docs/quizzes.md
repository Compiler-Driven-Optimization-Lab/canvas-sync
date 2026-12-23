# Quizzes

New Quizzes as structured YAML or as text quizzes, question files, and exporting quizzes as QTI.

## New Quizzes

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

## Text quizzes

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
LaTeX (`$x^2$`). Text is Markdown, so links to files and content by path
(see [Links](course-repository.md#links)) and `page:` links work. Line
rules are text2qti's: markers start at column 0 and continuation lines are
indented to the text's start.

Write comments as HTML comments, as elsewhere in Markdown: a line that
starts with `<!--` begins one, and it runs to the first `-->`, on that line
or a later one, with nothing after it. text2qti's own comments, a line
starting with `%` and a `COMMENT` ... `END_COMMENT` block, are read too.

```text
<!-- Part 1. Flow analysis -->
<!--
1.  A question set aside for next term.
____
-->
```

Only a comment at the start of a line is left out of the quiz. One indented
into a question's text is part of that text: it is sent to Canvas with it,
unseen on the page but there in its source, so it is no place for a
grader's notes.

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

### Question files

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

## QTI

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

### QTI 2.1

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
