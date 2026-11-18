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
		{name: "prerelease numeric order", left: "0.5.0-beta.2", right: "0.5.0-beta.10", want: -1},
		{name: "prerelease shorter below longer", left: "1.0.0-alpha", right: "1.0.0-alpha.1", want: -1},
		{name: "prerelease numeric below alpha", left: "1.0.0-1", right: "1.0.0-alpha", want: -1},
		{name: "prerelease hyphenated", left: "1.0.0-rc-1", right: "1.0.0-rc-2", want: -1},
		{name: "build metadata ignored", left: "1.2.3+build.1", right: "1.2.3+build.99", want: 0},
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

func TestValidate(t *testing.T) {
	valid := []string{"0.15.42", "v1.2.3", "0.5.0-beta.9", "1.0.0-alpha.1+exp.sha"}
	for _, item := range valid {
		if err := Validate(item); err != nil {
			t.Fatalf("Validate(%q) unexpected error: %v", item, err)
		}
	}

	invalid := []string{
		"",
		"1.0.0 ",
		"1.0.0\ninjected",
		"--upload-pack=evil",
		"v-1.0.0",
		"1.0..0",
		"1.0.0/branch",
		"1.0.0-",
		"1.0.0+",
		"1.0.0;rm -rf /",
	}
	for _, item := range invalid {
		if err := Validate(item); err == nil {
			t.Fatalf("Validate(%q) accepted invalid input", item)
		}
	}
}
