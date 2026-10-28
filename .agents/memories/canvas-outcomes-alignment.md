# Canvas outcomes and New Quizzes alignment

What the Canvas API can and cannot do for learning outcomes and their
alignment to New Quizzes, tested against the sandbox course (18550) on
2026-10-27 while planning outcomes support in canvas-sync.

- **Outcomes from CSV work.** `POST /api/v1/courses/:id/outcome_imports?import_type=instructure_csv`
  takes Canvas's own outcomes CSV (`vendor_guid, object_type, title,
  description, display_name, calculation_method, calculation_int,
  mastery_points, parent_guids, workflow_state, ratings...`), groups
  included. Re-importing an edited file updates outcomes in place (same
  IDs), keyed by `vendor_guid`.
- **Whole-quiz alignment works through a rubric.** A rubric whose criterion
  has `learning_outcome_id`, associated with the New Quiz's assignment,
  shows as a direct (`D_...`) alignment. New Quizzes grades itself and
  ignores the rubric, so outcome results come only from scoring the rubric
  by hand.
- **Per-question alignment is UI-only.** New Quizzes keeps question
  alignments in Instructure's Outcomes service (`E_...` alignments, with
  `quizItems`), authenticated by JWTs Canvas signs with an account secret.
  The quiz API silently ignores alignment fields
  (`outcome_alignment_set_guid`, `outcome_ids`, ...) and has no alignment
  endpoints; New Quizzes' exports and QTI carry no alignments. Only the New
  Quizzes editor (or a server-side course copy or Blueprint sync) creates
  them.
- **Alignments can be read** with a personal token through GraphQL:
  `learningOutcomeGroup(id) { outcomes { nodes { ... on LearningOutcome {
  alignments(contextId, contextType: "Course") { quizItems { _id title } } } } } }`.
  A question is identified by its entry ID (`entry.id` in the quiz API),
  not the item ID.
- **canvas-sync keeps them.** A question aligned in the editor (CO2 on
  question 1 of `unfiled/text-quiz-test.quiz.md`) stayed aligned after
  canvas-sync pushed an edit to its text and then reverted it: pushes update
  items in place, keeping their entry IDs. Aligning does not change the
  quiz's items, so status does not report it.

- **Rubric API quirk.** `skip_updating_points_possible` must be sent as
  the string `"true"`: the rubrics controller matches it against a
  pattern, and a JSON boolean makes Canvas answer HTTP 500.

canvas-sync now builds on these findings (2026-10-28): `outcomes:` in
course.yml syncs the CSV through the import API, `outcome:guid` links and
the `outcome`/`outcomes` template functions refer to outcomes, the
`outcomes:` header aligns assignments and quizzes through a rubric titled
`Outcomes: <title>`, and `canvas-sync outcomes` reports alignments,
questions included, from GraphQL.

Sandbox test objects left in place: outcomes CO1 to CO3 (2729 to 2731,
`vendor_guid` e2e-co1 to e2e-co3) in the group "e2e course outcomes"
(24502, `e2e-group`), plus CO4 (2732); CO2 aligned to that question.
