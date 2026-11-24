package prompt

type ReviewFocus struct {
	ID    string
	Title string
	Lines []string
}

var reviewFocuses = []ReviewFocus{
	{
		ID:    "runtime",
		Title: "dependency and runtime drift",
		Lines: []string{
			"Scope: whether the code we ship still runs against the DSH and upstream versions this change targets. Ignore code style and naming.",
			"Check removed or reshaped exports, constructor signatures, and service names against the dependency versions the change declares.",
			"Check that anything the generated tree gains is also present under `runtime/`; a fix that only lands in the generated tree never reaches a user.",
			"Check the version pins (`pnpm-workspace.yaml`, the CI install version, the audit baseline, `engines.dsh`) and the compatibility table for agreement.",
			"Report a finding only when you can point at the file and the version that breaks.",
		},
	},
	{
		ID:    "port",
		Title: "generated tree and port layer",
		Lines: []string{
			"Scope: whether the generated tree, the port layer, and the runtime overrides still agree. Ignore runtime behavior.",
			"Check that every change in the generated `pstack/` tree has a source under `port/` that would regenerate it.",
			"Check that the Find/Replace anchors in `port/patches/*.md` still match their target text exactly and in full.",
			"Check for files that exist only in the generated tree, or only under `runtime/`, and would be lost or shadowed on the next generate or pack.",
			"Report a finding only when you can name the file that would diverge.",
		},
	},
	{
		ID:    "evidence",
		Title: "evidence and gate coverage",
		Lines: []string{
			"Scope: whether the recorded verification actually proves the change. Ignore structure and naming.",
			"Check every changed behavior against the recorded gate commands; a changed file no recorded command exercises is an unverified change.",
			"Check for evidence that claims more than it ran: a command with no output, an exit code that does not match, or a test that asserts nothing.",
			"Check whether the change weakens a gate (skipped test, narrowed pattern, silent continue) and name the gate it used to protect.",
			"Report a finding only when you can name the command that should have caught it.",
		},
	},
}

func FocusNames() []string {
	names := make([]string, 0, len(reviewFocuses))
	for _, focus := range reviewFocuses {
		names = append(names, focus.ID)
	}
	return names
}

func LookupFocus(id string) (ReviewFocus, bool) {
	for _, focus := range reviewFocuses {
		if focus.ID == id {
			return focus, true
		}
	}
	return ReviewFocus{}, false
}

func reportOnlyLines() []string {
	return []string{
		"You are a reporting reviewer. Do not modify, create, or delete any file, and do not run a command that writes to the tree.",
		"Print exactly one findings block at the end of your reply, in this shape:",
		"<findings>",
		"- severity: high|medium|low",
		"  file: path:line",
		"  claim: what is wrong",
		"  proof: the command output or read that shows it",
		"</findings>",
		"Print `<findings>none</findings>` when the diff is clean for your focus. A finding without proof is noise and will be dropped.",
	}
}
