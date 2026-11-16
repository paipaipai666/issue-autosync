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
	Agent        string
	DSHCommand   string
	DSHProfile   string
	DSHArgs      []string
	DSHTimeout   time.Duration
	PiCommand    string
	PiArgs       []string
	BranchPrefix string
	DecisionFile string
	Labels       Labels
	DryRun       bool
}

func Load() (Config, error) {
	return LoadFromEnv(os.Getenv)
}

func LoadFromEnv(getenv func(string) string) (Config, error) {
	repo := value(getenv, "AUTOSYNC_REPO", "paipaipai666/dsh-pstack")
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Config{}, fmt.Errorf("AUTOSYNC_REPO must be <owner>/<repo>, got %q", repo)
	}

	agent := value(getenv, "AUTOSYNC_AGENT", "dsh")
	if agent != "dsh" && agent != "pi" {
		return Config{}, fmt.Errorf("AUTOSYNC_AGENT must be dsh or pi, got %q", agent)
	}

	timeout := 2 * time.Hour
	if raw := getenv("AUTOSYNC_DSH_TIMEOUT"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("AUTOSYNC_DSH_TIMEOUT: %w", err)
		}
		timeout = parsed
	}

	return Config{
		Repo:         repo,
		RepoOwner:    parts[0],
		RepoName:     parts[1],
		BaseBranch:   value(getenv, "AUTOSYNC_BASE_BRANCH", "fork/main"),
		Workspace:    value(getenv, "AUTOSYNC_WORKSPACE", "/srv/issue-autosync/dsh-pstack"),
		LogDir:       value(getenv, "AUTOSYNC_LOG_DIR", "/var/log/issue-autosync"),
		GHCommand:    value(getenv, "AUTOSYNC_GH_COMMAND", "gh"),
		GitCommand:   value(getenv, "AUTOSYNC_GIT_COMMAND", "git"),
		Agent:        agent,
		DSHCommand:   value(getenv, "AUTOSYNC_DSH_COMMAND", "dsh"),
		DSHProfile:   value(getenv, "AUTOSYNC_DSH_PROFILE", "headless"),
		DSHArgs:      strings.Fields(getenv("AUTOSYNC_DSH_ARGS")),
		DSHTimeout:   timeout,
		PiCommand:    value(getenv, "AUTOSYNC_PI_COMMAND", "pi"),
		PiArgs:       strings.Fields(getenv("AUTOSYNC_PI_ARGS")),
		BranchPrefix: value(getenv, "AUTOSYNC_BRANCH_PREFIX", "auto/pstack-"),
		DecisionFile: value(getenv, "AUTOSYNC_DECISION_FILE", ".dsh-decision.json"),
		Labels: Labels{
			Pending:    value(getenv, "AUTOSYNC_LABEL_PENDING", "pstack-update"),
			Running:    value(getenv, "AUTOSYNC_LABEL_RUNNING", "auto-sync-running"),
			Done:       value(getenv, "AUTOSYNC_LABEL_DONE", "auto-sync-done"),
			Failed:     value(getenv, "AUTOSYNC_LABEL_FAILED", "auto-sync-failed"),
			NeedsHuman: value(getenv, "AUTOSYNC_LABEL_NEEDS_HUMAN", "needs-human"),
		},
		DryRun: getenv("AUTOSYNC_DRY_RUN") == "1",
	}, nil
}

func value(getenv func(string) string, key string, fallback string) string {
	if current := strings.TrimSpace(getenv(key)); current != "" {
		return current
	}
	return fallback
}
