package config

import (
	"testing"
	"time"
)

func TestLoadFromEnvDefaults(t *testing.T) {
	cfg, err := LoadFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatalf("LoadFromEnv() error = %v", err)
	}
	if cfg.Repo != "paipaipai666/dsh-pstack" || cfg.RepoOwner != "paipaipai666" || cfg.RepoName != "dsh-pstack" {
		t.Fatalf("unexpected repo: %+v", cfg)
	}
	if cfg.BaseBranch != "fork/main" || cfg.DSHProfile != "headless" || cfg.DSHTimeout != 2*time.Hour {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadFromEnvCustom(t *testing.T) {
	values := map[string]string{
		"AUTOSYNC_REPO":          "owner/repo",
		"AUTOSYNC_BASE_BRANCH":   "main",
		"AUTOSYNC_WORKSPACE":     "/tmp/ws",
		"AUTOSYNC_DSH_TIMEOUT":   "30m",
		"AUTOSYNC_DSH_ARGS":      "--foo bar",
		"AUTOSYNC_LABEL_PENDING": "todo",
	}
	cfg, err := LoadFromEnv(func(key string) string { return values[key] })
	if err != nil {
		t.Fatalf("LoadFromEnv() error = %v", err)
	}
	if cfg.RepoOwner != "owner" || cfg.RepoName != "repo" || cfg.BaseBranch != "main" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.DSHTimeout != 30*time.Minute || len(cfg.DSHArgs) != 2 || cfg.Labels.Pending != "todo" {
		t.Fatalf("unexpected custom config: %+v", cfg)
	}
}

func TestLoadFromEnvRejectsBadRepo(t *testing.T) {
	if _, err := LoadFromEnv(func(key string) string {
		if key == "AUTOSYNC_REPO" {
			return "not-a-repo"
		}
		return ""
	}); err == nil {
		t.Fatal("LoadFromEnv() accepted an invalid repo")
	}
}

func TestLoadFromEnvRejectsBadTimeout(t *testing.T) {
	if _, err := LoadFromEnv(func(key string) string {
		if key == "AUTOSYNC_DSH_TIMEOUT" {
			return "tomorrow"
		}
		return ""
	}); err == nil {
		t.Fatal("LoadFromEnv() accepted an invalid timeout")
	}
}
