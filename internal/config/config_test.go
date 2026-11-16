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
		"PSTACK_REPO":          "owner/repo",
		"PSTACK_BASE_BRANCH":   "main",
		"PSTACK_WORKSPACE":     "/tmp/ws",
		"PSTACK_DSH_TIMEOUT":   "30m",
		"PSTACK_DSH_ARGS":      "--foo bar",
		"PSTACK_LABEL_PENDING": "todo",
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
		if key == "PSTACK_REPO" {
			return "not-a-repo"
		}
		return ""
	}); err == nil {
		t.Fatal("LoadFromEnv() accepted an invalid repo")
	}
}

func TestLoadFromEnvRejectsBadTimeout(t *testing.T) {
	if _, err := LoadFromEnv(func(key string) string {
		if key == "PSTACK_DSH_TIMEOUT" {
			return "tomorrow"
		}
		return ""
	}); err == nil {
		t.Fatal("LoadFromEnv() accepted an invalid timeout")
	}
}
