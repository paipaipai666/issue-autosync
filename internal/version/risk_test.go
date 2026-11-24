package version

import "testing"

func TestDeltaNamesTheSizeOfTheChange(t *testing.T) {
	cases := []struct {
		from, to string
		want     Level
	}{
		{"0.2.2-rc.5", "0.2.2-rc.6", LevelPatch},
		{"0.2.2", "0.2.3", LevelPatch},
		{"1.0.0", "1.0.1", LevelPatch},
		{"0.2.2-rc.5", "0.2.3", LevelPatch},
		{"0.2.2-rc.5", "0.3.0-rc.1", LevelMinor},
		{"0.2.2", "0.3.0", LevelMinor},
		{"0.2.2", "1.0.0", LevelMajor},
		{"0.15.46", "1.0.0", LevelMajor},
		{"1.0.0+build.1", "1.0.1+build.2", LevelPatch},
	}
	for _, testCase := range cases {
		got, err := Delta(testCase.from, testCase.to)
		if err != nil {
			t.Fatalf("Delta(%q, %q) returned %v", testCase.from, testCase.to, err)
		}
		if got != testCase.want {
			t.Fatalf("Delta(%q, %q) = %q, want %q", testCase.from, testCase.to, got, testCase.want)
		}
	}
}

func TestDeltaRejectsAnUnparseableVersion(t *testing.T) {
	if _, err := Delta("not-a-version", "1.0.0"); err == nil {
		t.Fatal("Delta() accepted an unparseable version")
	}
	if _, err := Delta("1.0.0", ""); err == nil {
		t.Fatal("Delta() accepted an empty version")
	}
}

func TestLevelsOrderByBlastRadius(t *testing.T) {
	if !LevelPatch.Less(LevelMinor) || !LevelMinor.Less(LevelMajor) || !LevelPatch.Less(LevelMajor) {
		t.Fatal("levels do not order patch < minor < major")
	}
	if LevelMajor.Less(LevelMajor) || LevelMinor.Less(LevelPatch) {
		t.Fatal("Less() must be strict")
	}
}
