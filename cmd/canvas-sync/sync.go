package main

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/dupes"
	"cdol-infra-canvas/internal/grading"
)

const pathsHelp = `
With paths, only those files, or the files under those directories, are
considered. Paths are relative to the current directory, or to the course
repository when the current directory is outside it.`

func (a *app) statusCmd() *cobra.Command {
	var allFiles, asJSON bool
	cmd := &cobra.Command{
		Use:   "status [path...]",
		Short: "Show how local files differ from Canvas",
		Long: `Show each file that differs from Canvas since the last sync:

  new locally         not yet in Canvas; push creates it
  modified locally    changed here; push updates Canvas
  modified in Canvas  changed in Canvas; pull updates the file, push --force
                      restores the repository's version
  modified in both    a conflict; pull --force or push --force picks a side
  deleted locally     push --prune deletes it in Canvas
  only in Canvas      pull adds the file
  deleted in Canvas   push --force recreates it

Plain files (PDFs, images, slides) only in Canvas are shown only with
--files, since files are pushed and not pulled.

--json writes the same as JSON for scripts, in the format that
docs/schema/status.schema.json describes (a JSON Schema); its change
names (local-modified, remote-modified, ...) are stable.

Assignment groups listed under grading: in course.yml that differ from
Canvas are shown as "differs" (push updates Canvas), and groups only in
Canvas as "only in Canvas" (push --prune deletes them when empty).
` + pathsHelp,
		Example: `  canvas-sync status
  canvas-sync status modules/week-1 unfiled/syllabus.page.md`,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer a.warnUncommitted(cmd)
			paths, err := a.relPaths(args)
			if err != nil {
				return err
			}
			s.syncer.AllFiles = allFiles
			items, err := s.syncer.Status(cmd.Context(), paths)
			if err != nil {
				return err
			}
			changes, err := s.gradingPlan(cmd, paths)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeStatusJSON(out, s.cfg, items, changes)
			}
			if len(items) == 0 && len(changes) == 0 {
				fmt.Fprintln(out, "everything is in sync")
			}
			for _, it := range items {
				fmt.Fprintf(out, "%-20s %s\n", it.Change, it.Path)
			}
			for _, ch := range changes {
				label := "differs"
				if !ch.Local {
					label = "only in Canvas"
				}
				fmt.Fprintf(out, "%-20s %s: %s\n", label, course.File, ch.What)
			}
			if summary := statusSummary(items, changes); summary != "" {
				fmt.Fprintln(out, "\n"+summary)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&allFiles, "files", false, "also show plain files that are only in Canvas")
	cmd.Flags().BoolVar(&asJSON, "json", false, "write JSON (see docs/schema/status.schema.json)")
	return cmd
}

func (a *app) pullCmd() *cobra.Command {
	var dryRun, force, allFiles, staffOnly bool
	cmd := &cobra.Command{
		Use:   "pull [path...]",
		Short: "Write changes made in Canvas into local files",
		Long: `Write changes made in Canvas into local files, and add files for objects
that exist only in Canvas. A file edited locally since the last sync is
never overwritten unless --force is given. Markdown files are never
overwritten, since Canvas's HTML cannot be turned back into them, and
module.yml files only with --force, since they are written by hand.

New content goes in the directory of the first module that lists it, and
in unfiled/ when no module does; new modules become directories under
modules/. course.yml is never changed.

Plain files (PDFs, images, slides) are pushed, not pulled: the repository
is their source. --files also downloads them: files only in Canvas, and
files changed in Canvas (over local edits only with --force). A file in
the Canvas folder modules/week-1 goes in modules/week-1/, and any other
file in unfiled/ under its folder's path.

--staff-only leaves alone changes made in Canvas by anyone who is not a
teacher, TA or designer in the course: a page students may edit, or a
discussion a student started. It suits pulling in CI, where no one
reviews each change before it lands.
` + pathsHelp,
		Example: `  canvas-sync pull
  canvas-sync pull --dry-run modules/week-1
  canvas-sync pull --files --dry-run   # what downloading Canvas's files would add`,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer a.warnUncommitted(cmd)
			paths, err := a.relPaths(args)
			if err != nil {
				return err
			}
			s.syncer.DryRun, s.syncer.Force, s.syncer.AllFiles, s.syncer.StaffOnly = dryRun, force, allFiles, staffOnly
			return s.syncer.Pull(cmd.Context(), paths)
		},
	}
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "show what would be pulled without writing anything")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "overwrite local edits and untracked files with Canvas's version")
	cmd.Flags().BoolVar(&allFiles, "files", false, "also download plain files (PDFs, images) from Canvas")
	cmd.Flags().BoolVar(&staffOnly, "staff-only", false, "leave alone changes made in Canvas by people who are not course staff")
	return cmd
}

func (a *app) pushCmd() *cobra.Command {
	var dryRun, force, prune bool
	cmd := &cobra.Command{
		Use:   "push [path...]",
		Short: "Upload local changes to Canvas",
		Long: `Create and update Canvas objects from local files. An object edited in
Canvas since the last sync is never overwritten unless --force is given;
--force also adopts an existing Canvas object with the same title instead
of creating a duplicate. Files deleted locally are deleted in Canvas only
with --prune.

Plain files under modules/ and unfiled/ (PDFs, images, slides) are
uploaded to the Canvas folder of the same path (unfiled/ being the top
folder), before the content that links to them.

Assignment groups listed under grading: in course.yml are created and
updated first, so content can join them; --prune also deletes empty groups
that are not listed. Content types marked "mode: pull" in course.yml are
never pushed. After a push, commit .canvas-state.json and any .quiz.yml
files that push rewrote with new item IDs.
` + pathsHelp,
		Example: `  canvas-sync push --dry-run
  canvas-sync push modules/week-1
  canvas-sync push --prune --dry-run   # review deletions first`,
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer a.warnUncommitted(cmd)
			paths, err := a.relPaths(args)
			if err != nil {
				return err
			}
			s.syncer.DryRun, s.syncer.Force, s.syncer.Prune = dryRun, force, prune
			if err := s.pushGrading(cmd, paths, dryRun, prune); err != nil {
				return err
			}
			return s.syncer.Push(cmd.Context(), paths)
		},
	}
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "show what would be pushed without changing Canvas")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "overwrite Canvas edits and adopt same-titled Canvas objects")
	cmd.Flags().BoolVar(&prune, "prune", false, "delete Canvas objects whose files were deleted")
	return cmd
}

func (a *app) dupesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "dupes",
		Short: "Report Canvas objects that share a title, and which copy to keep",
		Long: `Group synced objects by title to find the copies a course import leaves
behind. Copies that are identical, once course-specific IDs are masked,
get a suggested keeper: the only copy linked from a module, otherwise the
oldest. Copies that differ are left for review.

To remove the suggested copies, delete their files and run
"canvas-sync push --prune".`,
		Args: args(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			return dupes.Report(cmd.Context(), s.client, s.cfg.Canvas.CourseID, a.dir, s.targets, s.syncer.Tracked, cmd.OutOrStdout())
		},
	}
}

// gradingPlan returns the assignment group changes push would make, when
// course.yml manages grading and paths include it.
func (s *session) gradingPlan(cmd *cobra.Command, paths []string) ([]grading.Change, error) {
	g := s.cfg.Grading
	if g.Weighted == nil && len(g.Groups) == 0 {
		return nil, nil
	}
	if len(paths) > 0 && !slices.Contains(paths, course.File) && !slices.Contains(paths, ".") {
		return nil, nil
	}
	return grading.Plan(cmd.Context(), s.client, s.cfg.Canvas.CourseID, g)
}

func (s *session) pushGrading(cmd *cobra.Command, paths []string, dryRun, prune bool) error {
	changes, err := s.gradingPlan(cmd, paths)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	prefix := ""
	if dryRun {
		prefix = "(dry run) "
	}
	for _, ch := range changes {
		if !ch.Local && !prune {
			fmt.Fprintf(out, "skip    %s: %s: not listed; push --prune to delete it\n", course.File, ch.What)
			continue
		}
		if ch.Blocked != "" {
			fmt.Fprintf(out, "skip    %s: %s: %s\n", course.File, ch.What, ch.Blocked)
			continue
		}
		fmt.Fprintf(out, "%s%-7s %s: %s\n", prefix, "update", course.File, ch.What)
		if dryRun {
			continue
		}
		if err := ch.Apply(cmd.Context()); err != nil {
			return fmt.Errorf("%s: %w", course.File, err)
		}
	}
	if len(changes) > 0 {
		s.cfg.Groups().Reset()
	}
	return nil
}
