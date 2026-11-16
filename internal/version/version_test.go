package version

import "testing"

func TestCompare(t *testing.T) {
	tests := []struct {
		name  string
		left  string
		right string
		want  int
	}{
		{name: "equal", left: "0.15.42", right: "0.15.42", want: 0},
		{name: "v prefix", left: "v0.15.42", right: "0.15.42", want: 0},
		{name: "newer patch", left: "0.15.42", right: "0.15.41", want: 1},
		{name: "older minor", left: "0.15.0", right: "0.16.0", want: -1},
		{name: "prerelease below release", left: "0.5.0-beta.9", right: "0.5.0", want: -1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Compare(test.left, test.right)
			if err != nil {
				t.Fatalf("Compare() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("Compare(%q, %q) = %d, want %d", test.left, test.right, got, test.want)
			}
		})
	}
}

func TestCompareRejectsInvalidVersion(t *testing.T) {
	if _, err := Compare("not-a-version", "1.0.0"); err == nil {
		t.Fatal("Compare() accepted an invalid version")
	}
}
