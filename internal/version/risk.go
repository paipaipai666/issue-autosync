package version

import "strings"

// Level is the blast radius of a version change.
type Level string

const (
	LevelPatch Level = "patch"
	LevelMinor Level = "minor"
	LevelMajor Level = "major"
)

// String returns the level as it appears in a `risk:` label and in a PR body.
func (level Level) String() string { return string(level) }

// Less orders levels by blast radius: patch < minor < major.
func (level Level) Less(other Level) bool { return rank(level) < rank(other) }

func rank(level Level) int {
	switch level {
	case LevelPatch:
		return 0
	case LevelMinor:
		return 1
	case LevelMajor:
		return 2
	default:
		return -1
	}
}

// Delta names the size of the change between two versions: a different major
// component is major, a different minor component is minor, and everything else
// -- including a prerelease step such as rc.5 to rc.6 -- is patch.
func Delta(from, to string) (Level, error) {
	if err := Validate(from); err != nil {
		return "", err
	}
	if err := Validate(to); err != nil {
		return "", err
	}
	a, err := parseCore(coreOnly(from))
	if err != nil {
		return "", err
	}
	b, err := parseCore(coreOnly(to))
	if err != nil {
		return "", err
	}
	if len(a) > 0 && len(b) > 0 && a[0] != b[0] {
		return LevelMajor, nil
	}
	if len(a) > 1 && len(b) > 1 && a[1] != b[1] {
		return LevelMinor, nil
	}
	return LevelPatch, nil
}

func coreOnly(value string) string {
	withoutBuild := strings.SplitN(Normalize(value), "+", 2)[0]
	return strings.SplitN(withoutBuild, "-", 2)[0]
}
