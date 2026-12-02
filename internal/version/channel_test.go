package version

import "testing"

func TestChannelOf(t *testing.T) {
	cases := map[string]Channel{
		"":                   ChannelStable,
		"0.2.2":              ChannelStable,
		"v0.2.2":             ChannelStable,
		"0.2.2-rc.5":         ChannelRC,
		"0.2.2-rc.5+build.1": ChannelRC,
		"0.2.2-alpha.1":      ChannelAlpha,
		"0.2.2-beta.2":       ChannelBeta,
		"0.2.2-preview.1":    ChannelUnknown,
		"0.2.2-rc.5-extra.1": ChannelRC,
	}
	for value, want := range cases {
		if got := ChannelOf(value); got != want {
			t.Fatalf("ChannelOf(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestParseChannel(t *testing.T) {
	for _, value := range []string{"stable", "RC", " alpha ", "beta"} {
		if _, ok := ParseChannel(value); !ok {
			t.Fatalf("ParseChannel(%q) rejected a known channel", value)
		}
	}
	for _, value := range []string{"", "next", "preview"} {
		if _, ok := ParseChannel(value); ok {
			t.Fatalf("ParseChannel(%q) accepted an unknown channel", value)
		}
	}
}
