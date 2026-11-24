package gates

import "testing"

func TestParseAcceptsTheThreeModes(t *testing.T) {
	cases := map[string]Mode{"": ModeEnforce, "off": ModeOff, "observe": ModeObserve, "enforce": ModeEnforce, " Observe ": ModeObserve}
	for value, want := range cases {
		got, err := Parse(value)
		if err != nil {
			t.Fatalf("Parse(%q) returned %v", value, err)
		}
		if got != want {
			t.Fatalf("Parse(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestParseRejectsATypo(t *testing.T) {
	if _, err := Parse("observ"); err == nil {
		t.Fatal("Parse() accepted a typo instead of refusing to guess")
	}
}

func TestOnlyEnforceBlocks(t *testing.T) {
	if !ModeEnforce.Blocks() {
		t.Fatal("enforce must block")
	}
	if ModeObserve.Blocks() || ModeOff.Blocks() {
		t.Fatal("observe and off must not block")
	}
	if !ModeObserve.Observes() || ModeEnforce.Observes() {
		t.Fatal("only observe records what it would have blocked")
	}
}
