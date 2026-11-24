package metadata

import (
	"strings"
	"testing"
)

func TestIssueMetadataRoundTripsNodeCheckpoints(t *testing.T) {
	body := "issue body\n\n" + RenderIssueMetadata(IssueMetadata{
		Profile: "pstack-sync",
		Nodes:   map[string]string{"implement": "session-a", "review": "session-b"},
		Pending: "repair/2/review",
	})

	parsed, found, err := ParseOptionalTaskState(body)
	if err != nil {
		t.Fatalf("ParseOptionalTaskState: %v", err)
	}
	if !found {
		t.Fatal("metadata block not found")
	}
	if parsed.Pending != "repair/2/review" {
		t.Fatalf("Pending = %q", parsed.Pending)
	}
	if parsed.Nodes["implement"] != "session-a" || parsed.Nodes["review"] != "session-b" {
		t.Fatalf("Nodes = %#v", parsed.Nodes)
	}
	if !strings.Contains(body, `"pending":"repair/2/review"`) {
		t.Fatalf("metadata block does not carry pending: %s", body)
	}
}

func TestIssueMetadataKeepsTheLegacySession(t *testing.T) {
	body := RenderIssueMetadata(IssueMetadata{Current: "1.0.0", Latest: "1.0.1", Session: "session-old"})
	parsed, err := ParseIssueMetadata(body)
	if err != nil {
		t.Fatalf("ParseIssueMetadata: %v", err)
	}
	if parsed.Session != "session-old" {
		t.Fatalf("Session = %q", parsed.Session)
	}
	if len(parsed.Nodes) != 0 {
		t.Fatalf("Nodes = %#v, want empty", parsed.Nodes)
	}
}

func TestValidateMetadataFieldsRejectsBadCheckpoints(t *testing.T) {
	cases := []struct {
		name string
		meta IssueMetadata
		want string
	}{
		{
			name: "control character in pending",
			meta: IssueMetadata{Pending: "repair\n2"},
			want: "invalid pending",
		},
		{
			name: "node id with whitespace",
			meta: IssueMetadata{Nodes: map[string]string{"bad id": "session-a"}},
			want: "invalid node id",
		},
		{
			name: "control character in a node session",
			meta: IssueMetadata{Nodes: map[string]string{"implement": "session\x00a"}},
			want: "invalid session for node",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMetadataFields(tc.meta)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
