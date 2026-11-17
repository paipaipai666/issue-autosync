package prompt

import (
	"fmt"
	"strings"
)

type Options struct {
	IssueNumber int
	Current     string
	Latest      string
	Commit      string
}

type ContinueOptions struct {
	Options
	Answers string
}

type TaskLogOptions struct {
	IssueNumber int
	Current     string
	Latest      string
	Commit      string
	Agent       string
}

type ReviewOptions struct {
	Options
	BaseBranch string
}

func Initial(options Options) string {
	lines := issueLines(options)
	lines = append(lines,
		"",
		"Before editing, read these files and follow them:",
		"- AGENTS.md",
		"- docs/architecture.md",
		"- docs/glossary.md",
		"- docs/decisions/AGENTS.md",
		"- port/AGENTS.md",
		"",
		"Procedure:",
		"1. Inspect the current submodule state and check out the requested upstream commit in upstream/cursor-plugins.",
		"2. Run the port audit and update port/audit.md and port/audit.lock.json for the new baseline.",
		"3. Regenerate the pstack tree with `pnpm exec vp run generate`.",
		"4. Update port/patches, port/overrides, and port/dsh.md only where the upstream changes require it.",
		"5. Refresh the compatibility tables with `pnpm exec vpx port/release-compatibility.ts`.",
		"6. Update package.json version and CHANGELOG.md when the sync warrants a release.",
		"7. Run `pnpm exec vp check`, `pnpm exec vp test`, and `pnpm exec vp run generate:check`.",
	)
	lines = append(lines, workingRules()...)
	return strings.Join(lines, "\n")
}

func Continue(options ContinueOptions) string {
	lines := issueLines(options.Options)
	lines[0] = "You are continuing an automated GitHub issue task in this repository."
	lines = append(lines,
		"",
		"The maintainer answered the previous decision request:",
		strings.TrimSpace(options.Answers),
		"",
		"Resume from the current workspace state. Keep the earlier changes and finish the task.",
		"Do not restart from scratch or discard the work already present on the branch.",
		"",
		"Before editing, read these files and follow them:",
		"- AGENTS.md",
		"- docs/architecture.md",
		"- docs/glossary.md",
		"- docs/decisions/AGENTS.md",
		"- port/AGENTS.md",
	)
	lines = append(lines, workingRules()...)
	return strings.Join(lines, "\n")
}

func Review(options ReviewOptions) string {
	base := options.BaseBranch
	if base == "" {
		base = "fork/main"
	}
	lines := issueLines(options.Options)
	lines[0] = "You are the independent reviewer for an automated GitHub issue task in this repository."
	lines = append(lines,
		"",
		fmt.Sprintf("The implementation is complete and uncommitted. Review the working tree against `origin/%s` before the worker commits it.", base),
		fmt.Sprintf("Start with `git status --short` and `git diff --stat origin/%s`.", base),
		"Review the changed files as a skeptical maintainer. Look for real defects, missing tests, generated-file drift, and stale documentation or version references that the implementation forgot.",
		"Check the user-facing surfaces specifically: README badges and compatibility tables, CHANGELOG, package.json, docs/fork status and audit counts, and both language versions of user-facing docs.",
		"Also check deleted files, import paths, and internal consistency across the generated pstack tree and the port layer.",
		"Fix concrete problems directly in the working tree. Do not expand the task goal.",
		"If you find nothing worth fixing, do not make unrelated edits.",
		"Do not modify `.dsh-task-log.md`, commit, push, force-push, merge, or change the base branch. The worker handles Git and task logging.",
	)
	lines = append(lines, workingRules()...)
	return strings.Join(lines, "\n")
}

func TaskLog(options TaskLogOptions) string {
	commit := options.Commit
	if commit == "" {
		commit = "(not provided)"
	}
	agent := options.Agent
	if agent == "" {
		agent = "dsh"
	}
	lines := []string{
		"You are writing a maintainer task log for a completed automated GitHub issue task.",
		"",
		fmt.Sprintf("Issue: #%d", options.IssueNumber),
		fmt.Sprintf("Issue goal: update the bundled pstack from %s to %s.", options.Current, options.Latest),
		fmt.Sprintf("Upstream commit: %s", commit),
		"",
		"Review what happened in this task. Write `.dsh-task-log.md` at the repository root only if there is something worth recording for maintainers.",
		"Record blockers, skills or plugins that did not work, better approaches found only after implementation, harness problems, and other issues that would help the next maintainer.",
		fmt.Sprintf("The file must include the current ISO 8601 time with timezone, operating system (`uname -a`), the agent version (`%s --version`), and the project version changed by this task (`pstack/plugin.json` for pstack tasks).", agent),
		"Use these sections: `# Task log`, `## Environment`, `## Obstacles`, `## Better approaches`, `## Harness`.",
		"If there is nothing worth recording, do not create the file.",
		"",
		"Do not modify any file other than `.dsh-task-log.md`. Do not run git commands.",
	}
	return strings.Join(lines, "\n")
}

func issueLines(options Options) []string {
	commit := options.Commit
	if commit == "" {
		commit = "(not provided)"
	}
	return []string{
		"You are running an automated GitHub issue task in this repository.",
		"",
		fmt.Sprintf("Issue: #%d", options.IssueNumber),
		fmt.Sprintf("Issue goal: update the bundled pstack from %s to %s.", options.Current, options.Latest),
		fmt.Sprintf("Upstream commit: %s", commit),
	}
}

func workingRules() []string {
	return []string{
		"",
		"Do not run the full `pnpm exec vp run ci` on this VPS. GitHub Actions runs the full gate.",
		"Do not commit, push, force-push, merge, or change the base branch. The worker handles Git.",
		"",
		"If a product decision cannot be settled by upstream history, tests, or the existing project rules,",
		"stop and write `.dsh-decision.json` at the repository root with this shape:",
		`{"questions":[{"id":"short-id","question":"...","options":[{"label":"A","description":"..."}],"recommended":"A"}]}`,
		"Do not guess on a maintainer preference. Technical questions that an experiment or the upstream record can answer are not decision requests.",
	}
}
