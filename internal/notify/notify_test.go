package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

func TestDispatcherFormatsAndFiltering(t *testing.T) {
	type captured struct {
		path string
		sig  string
		body string
	}
	var got []captured

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = append(got, captured{
			path: r.URL.Path,
			sig:  r.Header.Get("X-Autosync-Signature-256"),
			body: string(raw),
		})
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := config.NotifyConfig{
		Events: []string{EventNeedsHuman, EventFailed},
		Targets: []config.NotifyTarget{
			{Type: "generic", URL: srv.URL + "/generic", Secret: "gen-secret"},
			{Type: "feishu", URL: srv.URL + "/feishu", Secret: "feishu-secret"},
			{Type: "slack", URL: srv.URL + "/slack"},
			{Type: "discord", URL: srv.URL + "/discord"},
			{Type: "telegram", URL: srv.URL + "/telegram", ChatID: "-100123"},
		},
	}

	d := New(cfg, nil)
	ts := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

	// Filtered out event should send nothing.
	if err := d.Notify(context.Background(), Event{
		Type:        EventDone,
		Repo:        "acme/demo",
		IssueNumber: 1,
		Timestamp:   ts,
	}); err != nil {
		t.Fatalf("Notify(done) error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 requests for filtered event, got %d", len(got))
	}

	err := d.Notify(context.Background(), Event{
		Type:        EventNeedsHuman,
		Repo:        "acme/demo",
		IssueNumber: 42,
		IssueTitle:  "Pick flag name",
		IssueURL:    "https://github.com/acme/demo/issues/42",
		Profile:     "general",
		Message:     "1 question waiting",
		Timestamp:   ts,
	})
	if err != nil {
		t.Fatalf("Notify(needs_human) error = %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("expected 5 notifications, got %d", len(got))
	}

	// Generic HMAC check.
	mac := hmac.New(sha256.New, []byte("gen-secret"))
	_, _ = mac.Write([]byte(got[0].body))
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if got[0].sig != wantSig {
		t.Fatalf("generic sig = %q, want %q", got[0].sig, wantSig)
	}

	// Feishu JSON structure.
	var feishuPayload map[string]any
	if err := json.Unmarshal([]byte(got[1].body), &feishuPayload); err != nil {
		t.Fatal(err)
	}
	if feishuPayload["msg_type"] != "text" || feishuPayload["sign"] == "" || feishuPayload["timestamp"] == "" {
		t.Fatalf("unexpected feishu payload: %+v", feishuPayload)
	}

	// Slack, Discord, Telegram fields.
	if !strings.Contains(got[2].body, `"text":`) || !strings.Contains(got[2].body, "NEEDS_HUMAN") {
		t.Fatalf("unexpected slack payload: %s", got[2].body)
	}
	if !strings.Contains(got[3].body, `"content":`) {
		t.Fatalf("unexpected discord payload: %s", got[3].body)
	}
	if !strings.Contains(got[4].body, `"chat_id":"-100123"`) {
		t.Fatalf("unexpected telegram payload: %s", got[4].body)
	}
}

func TestDispatcherReportsNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("downstream error"))
	}))
	defer srv.Close()

	d := New(config.NotifyConfig{
		Events:  []string{EventFailed},
		Targets: []config.NotifyTarget{{Type: "slack", URL: srv.URL}},
	}, nil)

	err := d.Notify(context.Background(), Event{
		Type:        EventFailed,
		Repo:        "acme/demo",
		IssueNumber: 7,
		Message:     "boom",
	})
	if err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("expected status 500 error, got %v", err)
	}
}
