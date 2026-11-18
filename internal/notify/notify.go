package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

const (
	EventNeedsHuman     = "needs_human"
	EventFailed         = "failed"
	EventDone           = "done"
	EventStaleRecovered = "stale_recovered"
)

// Event describes a lifecycle transition emitted by the worker.
type Event struct {
	Type        string    `json:"event"`
	Repo        string    `json:"repo"`
	IssueNumber int       `json:"issue_number"`
	IssueTitle  string    `json:"issue_title,omitempty"`
	IssueURL    string    `json:"issue_url,omitempty"`
	PRURL       string    `json:"pr_url,omitempty"`
	Profile     string    `json:"profile,omitempty"`
	Message     string    `json:"message"`
	Timestamp   time.Time `json:"timestamp"`
}

// Sender dispatches status notifications.
type Sender interface {
	Notify(ctx context.Context, event Event) error
}

// Dispatcher sends HTTP webhook notifications across configured targets.
type Dispatcher struct {
	cfg        config.NotifyConfig
	eventSet   map[string]bool
	HTTPClient *http.Client
	Logger     *log.Logger
}

// New creates a Dispatcher for cfg.
func New(cfg config.NotifyConfig, logger *log.Logger) *Dispatcher {
	if logger == nil {
		logger = log.Default()
	}
	eventSet := make(map[string]bool, len(cfg.Events))
	for _, ev := range cfg.Events {
		eventSet[strings.TrimSpace(ev)] = true
	}
	return &Dispatcher{
		cfg:        cfg,
		eventSet:   eventSet,
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		Logger:     logger,
	}
}

// Notify formats and delivers event to every matching configured target.
func (d *Dispatcher) Notify(ctx context.Context, event Event) error {
	if d == nil || len(d.cfg.Targets) == 0 || !d.eventSet[event.Type] {
		return nil
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}

	var errs []error
	for _, target := range d.cfg.Targets {
		if err := d.sendOne(ctx, target, event); err != nil {
			errs = append(errs, fmt.Errorf("notify %s: %w", target.Type, err))
		}
	}
	return errors.Join(errs...)
}

func (d *Dispatcher) sendOne(ctx context.Context, target config.NotifyTarget, event Event) error {
	payload, headers, err := buildPayload(target, event)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := d.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func buildPayload(target config.NotifyTarget, event Event) ([]byte, map[string]string, error) {
	summary := formatSummary(event)
	headers := make(map[string]string)

	switch target.Type {
	case "feishu":
		body := map[string]any{
			"msg_type": "text",
			"content": map[string]string{
				"text": summary,
			},
		}
		if target.Secret != "" {
			ts := strconv.FormatInt(event.Timestamp.Unix(), 10)
			body["timestamp"] = ts
			body["sign"] = feishuSign(target.Secret, ts)
		}
		raw, err := json.Marshal(body)
		return raw, headers, err
	case "slack":
		raw, err := json.Marshal(map[string]string{"text": summary})
		return raw, headers, err
	case "discord":
		raw, err := json.Marshal(map[string]string{"content": summary})
		return raw, headers, err
	case "telegram":
		raw, err := json.Marshal(map[string]any{
			"chat_id":                  target.ChatID,
			"text":                     summary,
			"disable_web_page_preview": true,
		})
		return raw, headers, err
	default:
		raw, err := json.Marshal(event)
		if err != nil {
			return nil, nil, err
		}
		if target.Secret != "" {
			mac := hmac.New(sha256.New, []byte(target.Secret))
			_, _ = mac.Write(raw)
			headers["X-Autosync-Signature-256"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return raw, headers, nil
	}
}

func feishuSign(secret, timestamp string) string {
	stringToSign := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func formatSummary(event Event) string {
	label := eventLabel(event.Type)
	var b strings.Builder
	fmt.Fprintf(&b, "[issue-autosync] %s %s#%d", label, event.Repo, event.IssueNumber)
	if event.Profile != "" {
		fmt.Fprintf(&b, " (%s)", event.Profile)
	}
	if strings.TrimSpace(event.IssueTitle) != "" {
		fmt.Fprintf(&b, "\nTitle: %s", strings.TrimSpace(event.IssueTitle))
	}
	if strings.TrimSpace(event.Message) != "" {
		fmt.Fprintf(&b, "\n%s", strings.TrimSpace(event.Message))
	}
	if strings.TrimSpace(event.PRURL) != "" {
		fmt.Fprintf(&b, "\nPR: %s", strings.TrimSpace(event.PRURL))
	}
	if strings.TrimSpace(event.IssueURL) != "" {
		fmt.Fprintf(&b, "\nIssue: %s", strings.TrimSpace(event.IssueURL))
	}
	return b.String()
}

func eventLabel(eventType string) string {
	switch eventType {
	case EventNeedsHuman:
		return "NEEDS_HUMAN"
	case EventFailed:
		return "FAILED"
	case EventDone:
		return "DONE"
	case EventStaleRecovered:
		return "STALE_RECOVERED"
	default:
		return strings.ToUpper(eventType)
	}
}
