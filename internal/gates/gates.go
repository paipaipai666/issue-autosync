package gates

import (
	"fmt"
	"strings"
)

// Mode says what a gate does when its condition is met.
type Mode string

const (
	// Off skips the gate entirely.
	ModeOff Mode = "off"
	// Observe records what the gate would have blocked and lets the task through.
	ModeObserve Mode = "observe"
	// Enforce blocks the task. It is the default, so a new gate is never silently inert.
	ModeEnforce Mode = "enforce"
)

// Parse reads a mode from configuration. An empty value means enforce, and an
// unknown value is an error rather than a silent downgrade.
func Parse(value string) (Mode, error) {
	switch mode := Mode(strings.ToLower(strings.TrimSpace(value))); mode {
	case "":
		return ModeEnforce, nil
	case ModeOff, ModeObserve, ModeEnforce:
		return mode, nil
	default:
		return "", fmt.Errorf("unknown gate mode %q; use off, observe, or enforce", value)
	}
}

// Blocks reports whether a gate in this mode stops the task.
func (mode Mode) Blocks() bool { return mode != ModeOff && mode != ModeObserve }

// Observes reports whether a gate in this mode records a hit without blocking.
func (mode Mode) Observes() bool { return mode == ModeObserve }
