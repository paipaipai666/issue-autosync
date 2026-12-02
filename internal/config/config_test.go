package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPstackSyncProfileHasReviewInstructionsAndVerifyCommands(t *testing.T) {
	profile := BuiltinProfiles()["pstack-sync"]
	if len(profile.ReviewInstructions) == 0 {
		t.Fatal("pstack-sync ReviewInstructions is empty")
	}
	if len(profile.VerifyCommands) == 0 {
		t.Fatal("pstack-sync VerifyCommands is empty")
	}
	if !reflect.DeepEqual(profile.VerifyCommands, []string{"pnpm run vps:check"}) {
		t.Fatalf("pstack-sync VerifyCommands = %#v, want vps:check", profile.VerifyCommands)
	}
	for _, want := range []string{"runtime/", "pstack/plugin.json", "CHANGELOG.md", "README"} {
		found := false
		for _, instruction := range profile.ReviewInstructions {
			if strings.Contains(instruction, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("pstack-sync ReviewInstructions missing %q: %#v", want, profile.ReviewInstructions)
		}
	}
}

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
	if cfg.Agent != "dsh" || cfg.PiCommand != "pi" {
		t.Fatalf("unexpected agent defaults: %+v", cfg)
	}
	if len(cfg.EffectiveRepos()) != 1 || cfg.EffectiveRepos()[0].Routes[0].Profile != "pstack-sync" {
		t.Fatalf("unexpected effective repos: %+v", cfg.EffectiveRepos())
	}
}

func TestLoadFromEnvCustom(t *testing.T) {
	values := map[string]string{
		"AUTOSYNC_REPO":          "owner/repo",
		"AUTOSYNC_BASE_BRANCH":   "main",
		"AUTOSYNC_WORKSPACE":     "/tmp/ws",
		"AUTOSYNC_AGENT":         "pi",
		"AUTOSYNC_DSH_TIMEOUT":   "30m",
		"AUTOSYNC_DSH_ARGS":      "--foo bar",
		"AUTOSYNC_PI_COMMAND":    "/opt/pi",
		"AUTOSYNC_PI_ARGS":       `--model "my model"`,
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
	if cfg.Agent != "pi" || cfg.PiCommand != "/opt/pi" || !reflect.DeepEqual(cfg.PiArgs, []string{"--model", "my model"}) {
		t.Fatalf("unexpected custom agent config: %+v", cfg)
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

func TestLoadFromEnvRejectsBadAgent(t *testing.T) {
	if _, err := LoadFromEnv(func(key string) string {
		if key == "AUTOSYNC_AGENT" {
			return "other"
		}
		return ""
	}); err == nil {
		t.Fatal("LoadFromEnv() accepted an invalid agent")
	}
}

func TestSplitArgs(t *testing.T) {
	got, err := SplitArgs(`--provider magpie --system "hello \"world\" // keep" 'single quoted'`)
	if err != nil {
		t.Fatalf("SplitArgs() error = %v", err)
	}
	want := []string{"--provider", "magpie", "--system", `hello "world" // keep`, "single quoted"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SplitArgs() = %#v, want %#v", got, want)
	}
	if _, err := SplitArgs(`--model "unclosed`); err == nil {
		t.Fatal("SplitArgs() accepted unterminated quote")
	}
}

func TestLoadFileJSONCAndMultiRepo(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "autosync.jsonc")
	content := `{
		// Global settings
		"workspace_root": "/srv/work",
		"log_dir": "/var/log/autosync",
		"max_issues_per_run": 5,
		"agent": "pi",
		"pi_args": ["--provider", "magpie"],
		/* Custom profiles */
		"profiles": {
			"go-fix": {
				"mode": "general",
				"branch_prefix": "fix/issue-",
				"verify_commands": ["go test ./..."],
			},
		},
		"repos": [
			{
				"repo": "paipaipai666/dsh-pstack",
				"base_branch": "fork/main",
				"routes": [
					{ "label": "pstack-update", "profile": "pstack-sync" },
					{ "label": "agent-task", "profile": "general" }
				]
			},
			{
				"repo": "acme/backend",
				"allow_in_repo_config": false,
				"routes": [
					{ "label": "ai-fix", "profile": "go-fix" }
				]
			}
		],
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFile(cfgPath, func(key string) string {
		if key == "AUTOSYNC_DRY_RUN" {
			return "1"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	if !cfg.DryRun || cfg.MaxIssuesPerRun != 5 || len(cfg.Repos) != 2 {
		t.Fatalf("unexpected file config: %+v", cfg)
	}
	if cfg.Repos[1].AllowInRepoConfig {
		t.Fatal("expected AllowInRepoConfig=false for second repo")
	}
	prof, err := cfg.ResolveProfile("go-fix")
	if err != nil {
		t.Fatalf("ResolveProfile(go-fix) error = %v", err)
	}
	if prof.Mode != ProfileModeGeneral || prof.BranchPrefix != "fix/issue-" || !prof.ShouldCloseIssueOnMerge() {
		t.Fatalf("unexpected go-fix profile: %+v", prof)
	}
}

func TestLoadFileRejectsUnknownField(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "bad.jsonc")
	if err := os.WriteFile(cfgPath, []byte(`{"unknown_key": 1, "repos": [{"repo":"a/b","routes":[{"label":"x","profile":"general"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(cfgPath, nil); err == nil {
		t.Fatal("LoadFile() accepted unknown field")
	}
}

func TestInRepoConfigLoadAndMergeGuardrails(t *testing.T) {
	dir := t.TempDir()
	ghDir := filepath.Join(dir, ".github")
	if err := os.MkdirAll(ghDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inRepoJSONC := `{
		// Repo verification
		"verify_commands": ["go test ./..."],
		"forbidden_paths": ["secrets/"],
		"max_file_size_bytes": 10485760,
		"profiles": {
			"general": {
				"instructions": ["Keep changes minimal."]
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(ghDir, "issue-autosync.jsonc"), []byte(inRepoJSONC), 0o644); err != nil {
		t.Fatal(err)
	}

	inRepo, found, err := LoadInRepoConfig(dir)
	if err != nil || !found {
		t.Fatalf("LoadInRepoConfig() = %v, %v", found, err)
	}
	base, err := (Config{}).ResolveProfile("general")
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeInRepoProfile(base, inRepo, "general")
	if !reflect.DeepEqual(merged.VerifyCommands, []string{"go test ./..."}) {
		t.Fatalf("VerifyCommands = %#v", merged.VerifyCommands)
	}
	if !reflect.DeepEqual(merged.Instructions, []string{"Keep changes minimal."}) {
		t.Fatalf("Instructions = %#v", merged.Instructions)
	}
	// Server forbidden path ".github/workflows/" must be preserved alongside repo "secrets/".
	if !reflect.DeepEqual(merged.ForbiddenPaths, []string{".github/workflows/", "secrets/"}) {
		t.Fatalf("ForbiddenPaths = %#v", merged.ForbiddenPaths)
	}
	// In-repo config cannot raise max_file_size_bytes above server limit (5 MiB).
	if merged.MaxFileSizeBytes != defaultMaxFileSizeBytes {
		t.Fatalf("MaxFileSizeBytes = %d, want %d", merged.MaxFileSizeBytes, defaultMaxFileSizeBytes)
	}
}

func TestInRepoConfigRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".issue-autosync.json"), []byte(`{"read_files":["../../etc/passwd"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadInRepoConfig(dir); err == nil {
		t.Fatal("LoadInRepoConfig() accepted path traversal")
	}
}

func TestSanitizeAgentEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"GH_TOKEN=secret",
		"github_token=secret2",
		"SSH_AUTH_SOCK=/tmp/agent.sock",
		"AUTOSYNC_REPO=a/b",
		"HOME=/home/issue-sync",
	}
	got := SanitizeAgentEnv(base, "/tmp/empty-gh", []string{"MY_SECRET"})
	joined := strings.Join(got, "\n")
	for _, banned := range []string{"GH_TOKEN=", "github_token=", "SSH_AUTH_SOCK=", "AUTOSYNC_REPO="} {
		if strings.Contains(joined, banned) {
			t.Fatalf("SanitizeAgentEnv leaked %q:\n%s", banned, joined)
		}
	}
	for _, required := range []string{"PATH=/usr/bin", "HOME=/home/issue-sync", "GH_CONFIG_DIR=/tmp/empty-gh", "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=false"} {
		if !strings.Contains(joined, required) {
			t.Fatalf("SanitizeAgentEnv missing %q:\n%s", required, joined)
		}
	}
}

func TestDetectNotifyType(t *testing.T) {
	cases := map[string]string{
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc":  "feishu",
		"https://open.larksuite.com/open-apis/bot/v2/hook/": "feishu",
		"https://hooks.slack.com/services/T00/B00/XXX":      "slack",
		"https://discord.com/api/webhooks/123/abc":          "discord",
		"https://api.telegram.org/bot123:XYZ/sendMessage":   "telegram",
		"https://example.com/autosync-events":               "generic",
	}
	for url, want := range cases {
		if got := DetectNotifyType(url); got != want {
			t.Fatalf("DetectNotifyType(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestLoadFileServerAndNotifyConfig(t *testing.T) {
	dir := t.TempDir()
	secretFile := filepath.Join(dir, "webhook.secret")
	if err := os.WriteFile(secretFile, []byte("file-secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "serve.jsonc")
	content := `{
		"server": {
			"listen": "0.0.0.0:9090",
			"webhook_path": "/hooks/gh",
			"webhook_secret_file": "` + filepath.ToSlash(secretFile) + `",
			"webhook_secret_env": "CUSTOM_HOOK_SECRET",
			"poll_interval": "15m",
			"queue_size": 64
		},
		"notify": {
			"events": ["needs_human", "failed", "done"],
			"targets": [
				{
					"url_env": "FEISHU_BOT_URL",
					"secret_env": "FEISHU_BOT_SECRET"
				},
				{
					"url_env": "UNSET_OPTIONAL_URL"
				}
			]
		},
		"repos": [
			{
				"repo": "acme/demo",
				"routes": [{ "label": "agent-task", "profile": "general" }]
			}
		]
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"FEISHU_BOT_URL":    "https://open.feishu.cn/open-apis/bot/v2/hook/xyz",
		"FEISHU_BOT_SECRET": "feishu-sec",
	}
	cfg, err := LoadFile(cfgPath, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	if cfg.Server.Listen != "0.0.0.0:9090" || cfg.Server.WebhookPath != "/hooks/gh" || cfg.Server.WebhookSecret != "file-secret-value" || cfg.Server.PollInterval != 15*time.Minute || cfg.Server.QueueSize != 64 {
		t.Fatalf("unexpected server config: %+v", cfg.Server)
	}
	if len(cfg.Notify.Targets) != 1 || cfg.Notify.Targets[0].Type != "feishu" || cfg.Notify.Targets[0].Secret != "feishu-sec" {
		t.Fatalf("unexpected notify config: %+v", cfg.Notify)
	}
	stripJoined := strings.Join(cfg.EnvStrip, ",")
	for _, key := range []string{"CUSTOM_HOOK_SECRET", "FEISHU_BOT_URL", "FEISHU_BOT_SECRET", "UNSET_OPTIONAL_URL"} {
		if !strings.Contains(stripJoined, key) {
			t.Fatalf("expected %q in EnvStrip, got %v", key, cfg.EnvStrip)
		}
	}
}

func TestInvestigateConcurrencyAndSandboxConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "phase3.jsonc")
	content := `{
		"max_concurrency": 3,
		"progress_comment": false,
		"sandbox": {
			"mode": "auto",
			"bwrap_command": "/usr/bin/bwrap",
			"extra_ro_bind": ["/opt/tools"],
			"extra_rw_bind": ["/var/cache/pnpm"],
			"unshare_net": true
		},
		"repos": [
			{
				"repo": "acme/demo",
				"routes": [
					{ "label": "triage", "profile": "investigate" }
				]
			}
		]
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(cfgPath, nil)
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	if cfg.EffectiveMaxConcurrency() != 3 {
		t.Fatalf("EffectiveMaxConcurrency() = %d, want 3", cfg.EffectiveMaxConcurrency())
	}
	if cfg.ShouldPostProgress() {
		t.Fatal("expected ShouldPostProgress() == false")
	}
	if cfg.Sandbox.Mode != "auto" || cfg.Sandbox.BwrapCommand != "/usr/bin/bwrap" || !cfg.Sandbox.UnshareNet {
		t.Fatalf("unexpected sandbox config: %+v", cfg.Sandbox)
	}
	prof, err := cfg.ResolveProfile("investigate")
	if err != nil {
		t.Fatal(err)
	}
	if prof.Mode != ProfileModeInvestigate || prof.ShouldRunReview() || prof.ShouldAllowPRFeedback() {
		t.Fatalf("unexpected investigate profile: %+v", prof)
	}
	env := SanitizeAgentEnv([]string{"GIT_OPTIONAL_LOCKS=1"}, "/tmp/empty-gh", nil)
	if !strings.Contains(strings.Join(env, "\n"), "GIT_OPTIONAL_LOCKS=0") {
		t.Fatalf("expected GIT_OPTIONAL_LOCKS=0 in sanitized env: %v", env)
	}
}

func TestRejectsBadSandboxMode(t *testing.T) {
	_, err := LoadFromEnv(func(k string) string {
		if k == "AUTOSYNC_SANDBOX" {
			return "docker"
		}
		return ""
	})
	if err == nil {
		t.Fatal("expected invalid sandbox mode error")
	}
}

func TestPanelCredentialsComeFromEnv(t *testing.T) {
	env := func(key string) string {
		switch key {
		case "AUTOSYNC_PANEL_ENABLED":
			return "1"
		case "AUTOSYNC_PANEL_USER":
			return "ops"
		case "AUTOSYNC_PANEL_PASSWORD_HASH":
			return "pbkdf2-sha256$1$c2FsdA==$aGFzaA=="
		case "AUTOSYNC_PANEL_SECRET":
			return "cookie-secret"
		default:
			return ""
		}
	}
	cfg, err := LoadFromEnv(env)
	if err != nil {
		t.Fatalf("LoadFromEnv: %v", err)
	}
	panel := cfg.Panel
	if !panel.Enabled || panel.User != "ops" || panel.Secret != "cookie-secret" {
		t.Fatalf("panel = %+v", panel)
	}
	if panel.SessionTTL != 12*time.Hour || panel.RunRetentionDays != 30 {
		t.Fatalf("panel defaults = %v / %d", panel.SessionTTL, panel.RunRetentionDays)
	}
	if err := panel.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestPanelRefusesEnabledWithoutCredentials(t *testing.T) {
	panel := PanelConfig{Enabled: true, SessionTTL: time.Hour, RunRetentionDays: 30}
	err := panel.Validate()
	if err == nil {
		t.Fatal("Validate() accepted an enabled panel without credentials")
	}
	for _, key := range []string{"AUTOSYNC_PANEL_USER", "AUTOSYNC_PANEL_PASSWORD_HASH", "AUTOSYNC_PANEL_SECRET"} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("error %q does not name %s", err, key)
		}
	}
}

func TestPanelFileOverridesEnabledAndRetention(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "panel.jsonc")
	content := `{
		"panel": { "enabled": true, "session_ttl": "6h", "run_retention_days": 7 },
		"repos": [{ "repo": "acme/demo", "routes": [{ "label": "triage", "profile": "investigate" }] }]
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(key string) string {
		switch key {
		case "AUTOSYNC_PANEL_USER":
			return "ops"
		case "AUTOSYNC_PANEL_PASSWORD_HASH":
			return "hash"
		case "AUTOSYNC_PANEL_SECRET":
			return "secret"
		}
		return ""
	}
	cfg, err := LoadFile(cfgPath, env)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if !cfg.Panel.Enabled || cfg.Panel.SessionTTL != 6*time.Hour || cfg.Panel.RunRetentionDays != 7 {
		t.Fatalf("panel = %+v", cfg.Panel)
	}
}

func TestLoadFileAutomergePolicy(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "automerge.jsonc")
	content := `{
		"repos": [{
			"repo": "acme/backend",
			"base_branch": "main",
			"routes": [{"label": "agent-task", "profile": "general"}],
			"automerge": {
				"mode": "observe",
				"max_risk": "minor",
				"require_label": "ship-it",
				"merge_method": "merge",
				"max_files": 12,
				"max_lines": 400,
				"forbidden_paths": [".github/"],
				"recheck": false,
				"review": true,
				"review_agent": "pi",
				"allowed_channels": ["stable"],
				"allow_channel_change": true,
				"max_per_run": 2
			}
		}]
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(cfgPath, nil)
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	got := cfg.Repos[0].Automerge
	if !got.Enabled() || got.Enforcing() {
		t.Fatalf("mode = %q, want observe", got.Mode)
	}
	if got.MaxRisk != "minor" || got.RequireLabel != "ship-it" || got.MergeMethod != "merge" {
		t.Fatalf("unexpected policy: %+v", got)
	}
	if got.MaxFiles != 12 || got.MaxLines != 400 || got.MaxPerRun != 2 {
		t.Fatalf("unexpected limits: %+v", got)
	}
	if got.Recheck || !got.Review || got.ReviewAgent != "pi" || !reflect.DeepEqual(got.ForbiddenPaths, []string{".github/"}) {
		t.Fatalf("unexpected switches: %+v", got)
	}
	if !got.AllowChannelChange || !reflect.DeepEqual(got.AllowedChannels, []string{"stable"}) {
		t.Fatalf("unexpected channels: %+v", got)
	}
}

func TestLoadFileRejectsAlphaAutomerge(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "alpha.jsonc")
	content := `{"repos":[{"repo":"acme/backend","routes":[{"label":"agent-task","profile":"general"}],"automerge":{"mode":"enforce","allowed_channels":["alpha"]}}]}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(cfgPath, nil); err == nil {
		t.Fatal("LoadFile accepted alpha in allowed_channels")
	}
}

func TestLoadFileAutomergeDefaultsToOff(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "off.jsonc")
	content := `{"repos":[{"repo":"acme/backend","routes":[{"label":"agent-task","profile":"general"}]}]}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(cfgPath, nil)
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	if cfg.Repos[0].Automerge.Enabled() {
		t.Fatalf("automerge enabled without a config block: %+v", cfg.Repos[0].Automerge)
	}
	if cfg.Repos[0].Automerge.MaxRisk != "patch" || cfg.Repos[0].Automerge.MergeMethod != "squash" {
		t.Fatalf("unexpected defaults: %+v", cfg.Repos[0].Automerge)
	}
	if !reflect.DeepEqual(cfg.Repos[0].Automerge.AllowedChannels, []string{"stable", "rc"}) || cfg.Repos[0].Automerge.AllowChannelChange {
		t.Fatalf("unexpected channel defaults: %+v", cfg.Repos[0].Automerge)
	}
}

func TestLoadFileRejectsUnsafeAutomergeRisk(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "major.jsonc")
	content := `{"repos":[{"repo":"acme/backend","routes":[{"label":"agent-task","profile":"general"}],"automerge":{"mode":"enforce","max_risk":"major"}}]}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(cfgPath, nil); err == nil {
		t.Fatal("LoadFile accepted max_risk major")
	}
}
