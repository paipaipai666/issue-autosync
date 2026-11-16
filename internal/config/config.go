package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

type Labels struct {
	Pending    string
	Running    string
	Done       string
	Failed     string
	NeedsHuman string
}

type Config struct {
	Repo         string
	RepoOwner    string
	RepoName     string
	BaseBranch   string
	Workspace    string
	LogDir       string
	GHCommand    string
	GitCommand   string
	DSHCommand   string
	DSHProfile   string
	DSHArgs      []string
	DSHTimeout   time.Duration
	BranchPrefix string
	DecisionFile string
	Labels       Labels
	DryRun       bool
}

func Load() (Config, error) {
	return LoadFromEnv(os.Getenv)
}

func LoadFromEnv(getenv func(string) string) (Config, error) {
	repo := value(getenv, "PSTACK_REPO", "paipaipai666/dsh-pstack")
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Config{}, fmt.Errorf("PSTACK_REPO must be <owner>/<repo>, got %q", repo)
	}

	timeout := 2 * time.Hour
	if raw := getenv("PSTACK_DSH_TIMEOUT"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("PSTACK_DSH_TIMEOUT: %w", err)
		}
		timeout = parsed
	}

	return Config{
		Repo:         repo,
		RepoOwner:    parts[0],
		RepoName:     parts[1],
		BaseBranch:   value(getenv, "PSTACK_BASE_BRANCH", "fork/main"),
		Workspace:    value(getenv, "PSTACK_WORKSPACE", "/srv/dsh-sync/dsh-pstack"),
		LogDir:       value(getenv, "PSTACK_LOG_DIR", "/var/log/pstack-autosync"),
		GHCommand:    value(getenv, "PSTACK_GH_COMMAND", "gh"),
		GitCommand:   value(getenv, "PSTACK_GIT_COMMAND", "git"),
		DSHCommand:   value(getenv, "PSTACK_DSH_COMMAND", "dsh"),
		DSHProfile:   value(getenv, "PSTACK_DSH_PROFILE", "headless"),
		DSHArgs:      strings.Fields(getenv("PSTACK_DSH_ARGS")),
		DSHTimeout:   timeout,
		BranchPrefix: value(getenv, "PSTACK_BRANCH_PREFIX", "auto/pstack-"),
		DecisionFile: value(getenv, "PSTACK_DECISION_FILE", ".dsh-decision.json"),
		Labels: Labels{
			Pending:    value(getenv, "PSTACK_LABEL_PENDING", "pstack-update"),
			Running:    value(getenv, "PSTACK_LABEL_RUNNING", "auto-sync-running"),
			Done:       value(getenv, "PSTACK_LABEL_DONE", "auto-sync-done"),
			Failed:     value(getenv, "PSTACK_LABEL_FAILED", "auto-sync-failed"),
			NeedsHuman: value(getenv, "PSTACK_LABEL_NEEDS_HUMAN", "needs-human"),
		},
		DryRun: getenv("PSTACK_DRY_RUN") == "1",
	}, nil
}

func value(getenv func(string) string, key string, fallback string) string {
	if current := strings.TrimSpace(getenv(key)); current != "" {
		return current
	}
	return fallback
}
