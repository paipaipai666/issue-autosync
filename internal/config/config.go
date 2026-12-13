package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/gates"
	"github.com/paipaipai666/issue-autosync/internal/version"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

const (
	defaultWorkspaceRoot       = "/srv/issue-autosync"
	defaultLogDir              = "/var/log/issue-autosync"
	defaultLogRetentionDays    = 30
	defaultMaxIssuesPerRun     = 3
	defaultStaleRunningTimeout = 3 * time.Hour
	defaultVerifyMaxRetries    = 1
	defaultImplTimeout         = 2 * time.Hour
	defaultReviewTimeout       = 30 * time.Minute
	defaultTaskLogTimeout      = 10 * time.Minute
	defaultCIWaitTimeout       = 20 * time.Minute
	defaultCIPollInterval      = 20 * time.Second
	defaultCINoChecksGrace     = 2 * time.Minute
	defaultLeaseTTL            = 3 * time.Hour
	defaultServerListen        = "127.0.0.1:8080"
	defaultWebhookPath         = "/webhook/github"
	defaultPollInterval        = 10 * time.Minute
	defaultQueueSize           = 128
	defaultPanelSessionTTL     = 12 * time.Hour
	defaultRunRetentionDays    = 30
)

type ServerConfig struct {
	Listen        string
	WebhookPath   string
	WebhookSecret string
	PollInterval  time.Duration
	QueueSize     int
}

// PanelConfig configures the read-only web panel. Credentials live in the
// environment file, never in the JSONC config.
type PanelConfig struct {
	Enabled          bool
	User             string
	PasswordHash     string
	Secret           string
	SessionTTL       time.Duration
	RunRetentionDays int
}

// Validate refuses a panel that is enabled without the credentials it needs.
func (p PanelConfig) Validate() error {
	if !p.Enabled {
		return nil
	}
	var missing []string
	if p.User == "" {
		missing = append(missing, "AUTOSYNC_PANEL_USER")
	}
	if p.PasswordHash == "" {
		missing = append(missing, "AUTOSYNC_PANEL_PASSWORD_HASH")
	}
	if p.Secret == "" {
		missing = append(missing, "AUTOSYNC_PANEL_SECRET")
	}
	if len(missing) > 0 {
		return fmt.Errorf("panel is enabled but %s not set", strings.Join(missing, ", "))
	}
	if p.SessionTTL <= 0 {
		return errors.New("panel session_ttl must be positive")
	}
	if p.RunRetentionDays <= 0 {
		return errors.New("panel run_retention_days must be positive")
	}
	return nil
}

func buildPanelConfig(getenv func(string) string) (PanelConfig, error) {
	cfg := PanelConfig{SessionTTL: defaultPanelSessionTTL, RunRetentionDays: defaultRunRetentionDays}
	if getenv == nil {
		return cfg, nil
	}
	cfg.User = strings.TrimSpace(getenv("AUTOSYNC_PANEL_USER"))
	cfg.PasswordHash = strings.TrimSpace(getenv("AUTOSYNC_PANEL_PASSWORD_HASH"))
	cfg.Secret = strings.TrimSpace(getenv("AUTOSYNC_PANEL_SECRET"))
	if raw := strings.TrimSpace(getenv("AUTOSYNC_PANEL_ENABLED")); raw != "" {
		cfg.Enabled = raw != "0" && !strings.EqualFold(raw, "false")
	}
	if raw := strings.TrimSpace(getenv("AUTOSYNC_PANEL_SESSION_TTL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return PanelConfig{}, fmt.Errorf("AUTOSYNC_PANEL_SESSION_TTL must be a positive duration, got %q", raw)
		}
		cfg.SessionTTL = parsed
	}
	if raw := strings.TrimSpace(getenv("AUTOSYNC_PANEL_RUN_RETENTION_DAYS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return PanelConfig{}, fmt.Errorf("AUTOSYNC_PANEL_RUN_RETENTION_DAYS must be a positive integer, got %q", raw)
		}
		cfg.RunRetentionDays = parsed
	}
	return cfg, nil
}

type NotifyTarget struct {
	Type   string
	URL    string
	Secret string
	ChatID string
}

type NotifyConfig struct {
	Events  []string
	Targets []NotifyTarget
}

// SandboxConfig configures optional Linux bubblewrap isolation for coding agents and shell hooks.
type SandboxConfig struct {
	Mode         string // "off", "auto", or "bwrap"
	BwrapCommand string
	ExtraROBind  []string
	ExtraRWBind  []string
	UnshareNet   bool
}

func DetectNotifyType(rawURL string) string {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(lower, "open.feishu.cn") || strings.Contains(lower, "open.larksuite.com"):
		return "feishu"
	case strings.Contains(lower, "hooks.slack.com"):
		return "slack"
	case strings.Contains(lower, "discord.com/api/webhooks") || strings.Contains(lower, "discordapp.com/api/webhooks"):
		return "discord"
	case strings.Contains(lower, "api.telegram.org"):
		return "telegram"
	default:
		return "generic"
	}
}

type Labels struct {
	Pending    string
	Running    string
	Done       string
	Failed     string
	NeedsHuman string
}

type RouteConfig struct {
	Label   string
	Profile string
}

// AutomergeConfig controls the separate pull-request review and merge pipeline.
// The zero value is disabled, so an existing deployment never starts merging
// pull requests after an upgrade.
type AutomergeConfig struct {
	Mode               string // "off", "observe", or "enforce"
	MaxRisk            string // "patch" or "minor"
	RequireLabel       string
	MergeMethod        string // "squash", "merge", or "rebase"
	MaxFiles           int
	MaxLines           int
	ForbiddenPaths     []string
	AllowedChannels    []string
	AllowChannelChange bool
	Recheck            bool
	Review             bool
	ReviewAgent        string
	MaxPerRun          int
}

func (c AutomergeConfig) Enabled() bool {
	return c.Mode == "observe" || c.Mode == "enforce"
}

func (c AutomergeConfig) Enforcing() bool {
	return c.Mode == "enforce"
}

type RepoTarget struct {
	Repo              string
	RepoOwner         string
	RepoName          string
	BaseBranch        string
	CloneURL          string
	Workspace         string
	WorktreeDir       string
	AllowInRepoConfig bool
	RiskPolicy        string
	Labels            Labels
	Routes            []RouteConfig
	Automerge         AutomergeConfig
}

type Config struct {
	ConfigPath          string
	Repo                string
	RepoOwner           string
	RepoName            string
	BaseBranch          string
	Workspace           string
	WorkspaceRoot       string
	LogDir              string
	LogRetentionDays    int
	MaxIssuesPerRun     int
	MaxConcurrency      int
	StaleRunningTimeout time.Duration
	VerifyMaxRetries    int
	ProgressComment     *bool
	GHCommand           string
	GitCommand          string
	Agent               string
	DSHCommand          string
	DSHProfile          string
	DSHArgs             []string
	DSHTimeout          time.Duration
	ImplTimeout         time.Duration
	ReviewTimeout       time.Duration
	TaskLogTimeout      time.Duration
	CIWaitTimeout       time.Duration
	CIPollInterval      time.Duration
	CINoChecksGrace     time.Duration
	LeaseTTL            time.Duration
	WorkerID            string
	PiCommand           string
	PiArgs              []string
	BranchPrefix        string
	DecisionFile        string
	EnvStrip            []string
	Labels              Labels
	Profiles            map[string]ProfileConfig
	Repos               []RepoTarget
	Server              ServerConfig
	Panel               PanelConfig
	Notify              NotifyConfig
	Sandbox             SandboxConfig
	GateMode            gates.Mode
	DryRun              bool
}

func gateModeFrom(getenv func(string) string) (gates.Mode, error) {
	if getenv == nil {
		return gates.ModeEnforce, nil
	}
	return gates.Parse(getenv("AUTOSYNC_GATES"))
}

// EffectiveGateMode is the mode new engine gates run in; an unset mode enforces.
func (c Config) EffectiveGateMode() gates.Mode {
	if c.GateMode == "" {
		return gates.ModeEnforce
	}
	return c.GateMode
}

// defaultWorkerID names this process in a lease so an operator reading the ref
// can tell which host and process claimed the issue.
func defaultWorkerID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown-host"
	}
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}

func (c Config) EffectiveMaxConcurrency() int {
	if c.MaxConcurrency <= 0 {
		return 1
	}
	return c.MaxConcurrency
}

func (c Config) ShouldPostProgress() bool {
	if c.ProgressComment == nil {
		return true
	}
	return *c.ProgressComment
}

func Load() (Config, error) {
	return LoadWithPath("")
}

func LoadWithPath(configPath string) (Config, error) {
	path := strings.TrimSpace(configPath)
	if path == "" {
		path = strings.TrimSpace(os.Getenv("AUTOSYNC_CONFIG"))
	}
	if path != "" {
		return LoadFile(path, os.Getenv)
	}
	return LoadFromEnv(os.Getenv)
}

func LoadFromEnv(getenv func(string) string) (Config, error) {
	repo := value(getenv, "AUTOSYNC_REPO", "paipaipai666/dsh-pstack")
	owner, name, err := splitRepo(repo)
	if err != nil {
		return Config{}, fmt.Errorf("AUTOSYNC_REPO %w", err)
	}

	agent := value(getenv, "AUTOSYNC_AGENT", "dsh")
	if err := validateAgent(agent); err != nil {
		return Config{}, fmt.Errorf("AUTOSYNC_AGENT %w", err)
	}

	timeout := defaultImplTimeout
	if raw := strings.TrimSpace(getenv("AUTOSYNC_DSH_TIMEOUT")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			if parseErr == nil {
				parseErr = fmt.Errorf("must be positive")
			}
			return Config{}, fmt.Errorf("AUTOSYNC_DSH_TIMEOUT: %w", parseErr)
		}
		timeout = parsed
	}

	reviewTimeout := defaultReviewTimeout
	if raw := strings.TrimSpace(getenv("AUTOSYNC_REVIEW_TIMEOUT")); raw != "" {
		parsed, parseErr := time.ParseDuration(raw)
		if parseErr != nil || parsed <= 0 {
			if parseErr == nil {
				parseErr = fmt.Errorf("must be positive")
			}
			return Config{}, fmt.Errorf("AUTOSYNC_REVIEW_TIMEOUT: %w", parseErr)
		}
		reviewTimeout = parsed
	}

	dshArgs, err := SplitArgs(getenv("AUTOSYNC_DSH_ARGS"))
	if err != nil {
		return Config{}, fmt.Errorf("AUTOSYNC_DSH_ARGS: %w", err)
	}
	piArgs, err := SplitArgs(getenv("AUTOSYNC_PI_ARGS"))
	if err != nil {
		return Config{}, fmt.Errorf("AUTOSYNC_PI_ARGS: %w", err)
	}

	ciWaitTimeout, err := parseDurationEnv(getenv, "AUTOSYNC_CI_WAIT_TIMEOUT", defaultCIWaitTimeout)
	if err != nil {
		return Config{}, err
	}
	ciPollInterval, err := parseDurationEnv(getenv, "AUTOSYNC_CI_POLL_INTERVAL", defaultCIPollInterval)
	if err != nil {
		return Config{}, err
	}
	ciNoChecksGrace, err := parseDurationEnv(getenv, "AUTOSYNC_CI_NO_CHECKS_GRACE", defaultCINoChecksGrace)
	if err != nil {
		return Config{}, err
	}
	leaseTTL, err := parseDurationEnv(getenv, "AUTOSYNC_LEASE_TTL", defaultLeaseTTL)
	if err != nil {
		return Config{}, err
	}

	baseBranch := value(getenv, "AUTOSYNC_BASE_BRANCH", "fork/main")
	workspace := value(getenv, "AUTOSYNC_WORKSPACE", "/srv/issue-autosync/dsh-pstack")
	branchPrefix := value(getenv, "AUTOSYNC_BRANCH_PREFIX", "auto/pstack-")
	labels := Labels{
		Pending:    value(getenv, "AUTOSYNC_LABEL_PENDING", "pstack-update"),
		Running:    value(getenv, "AUTOSYNC_LABEL_RUNNING", "auto-sync-running"),
		Done:       value(getenv, "AUTOSYNC_LABEL_DONE", "auto-sync-done"),
		Failed:     value(getenv, "AUTOSYNC_LABEL_FAILED", "auto-sync-failed"),
		NeedsHuman: value(getenv, "AUTOSYNC_LABEL_NEEDS_HUMAN", "needs-human"),
	}

	profiles := BuiltinProfiles()
	pstack := profiles["pstack-sync"]
	pstack.BranchPrefix = branchPrefix
	if setup := splitCommandList(getenv("AUTOSYNC_SETUP_COMMANDS")); len(setup) > 0 {
		pstack.SetupCommands = setup
	}
	if verify := splitCommandList(getenv("AUTOSYNC_VERIFY_COMMANDS")); len(verify) > 0 {
		pstack.VerifyCommands = verify
	}
	profiles["pstack-sync"] = pstack

	repoTarget := RepoTarget{
		Repo:              repo,
		RepoOwner:         owner,
		RepoName:          name,
		BaseBranch:        baseBranch,
		CloneURL:          fmt.Sprintf("git@github.com:%s.git", repo),
		Workspace:         workspace,
		AllowInRepoConfig: true,
		Labels:            labels,
		Routes: []RouteConfig{
			{Label: labels.Pending, Profile: "pstack-sync"},
		},
	}

	serverCfg, serverStrip, err := buildServerConfig(rawServerConfig{}, getenv)
	if err != nil {
		return Config{}, err
	}
	notifyCfg, notifyStrip, err := buildNotifyConfigFromEnv(getenv)
	if err != nil {
		return Config{}, err
	}
	var envStrip []string
	envStrip = append(envStrip, serverStrip...)
	envStrip = append(envStrip, notifyStrip...)

	maxConcurrency := 1
	if raw := strings.TrimSpace(getenv("AUTOSYNC_MAX_CONCURRENCY")); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil || parsed < 0 {
			return Config{}, fmt.Errorf("AUTOSYNC_MAX_CONCURRENCY must be a non-negative integer, got %q", raw)
		}
		if parsed > 0 {
			maxConcurrency = parsed
		}
	}

	var progressComment *bool
	if raw := strings.TrimSpace(getenv("AUTOSYNC_PROGRESS_COMMENT")); raw != "" {
		enabled := raw != "0" && !strings.EqualFold(raw, "false")
		progressComment = &enabled
	}

	sandboxCfg, err := buildSandboxConfig(rawSandboxConfig{}, getenv)
	if err != nil {
		return Config{}, err
	}
	gateMode, err := gateModeFrom(getenv)
	if err != nil {
		return Config{}, err
	}
	panelCfg, err := buildPanelConfig(getenv)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Repo:                repo,
		RepoOwner:           owner,
		RepoName:            name,
		BaseBranch:          baseBranch,
		Workspace:           workspace,
		WorkspaceRoot:       value(getenv, "AUTOSYNC_WORKSPACE_ROOT", ""),
		LogDir:              value(getenv, "AUTOSYNC_LOG_DIR", defaultLogDir),
		LogRetentionDays:    defaultLogRetentionDays,
		MaxIssuesPerRun:     defaultMaxIssuesPerRun,
		MaxConcurrency:      maxConcurrency,
		StaleRunningTimeout: defaultStaleRunningTimeout,
		VerifyMaxRetries:    defaultVerifyMaxRetries,
		ProgressComment:     progressComment,
		GHCommand:           value(getenv, "AUTOSYNC_GH_COMMAND", "gh"),
		GitCommand:          value(getenv, "AUTOSYNC_GIT_COMMAND", "git"),
		Agent:               agent,
		DSHCommand:          value(getenv, "AUTOSYNC_DSH_COMMAND", "dsh"),
		DSHProfile:          value(getenv, "AUTOSYNC_DSH_PROFILE", "headless"),
		DSHArgs:             dshArgs,
		DSHTimeout:          timeout,
		ImplTimeout:         timeout,
		ReviewTimeout:       reviewTimeout,
		TaskLogTimeout:      defaultTaskLogTimeout,
		CIWaitTimeout:       ciWaitTimeout,
		CIPollInterval:      ciPollInterval,
		CINoChecksGrace:     ciNoChecksGrace,
		LeaseTTL:            leaseTTL,
		WorkerID:            value(getenv, "AUTOSYNC_WORKER_ID", defaultWorkerID()),
		PiCommand:           value(getenv, "AUTOSYNC_PI_COMMAND", "pi"),
		PiArgs:              piArgs,
		BranchPrefix:        branchPrefix,
		DecisionFile:        value(getenv, "AUTOSYNC_DECISION_FILE", ".dsh-decision.json"),
		EnvStrip:            envStrip,
		Labels:              labels,
		Profiles:            profiles,
		Repos:               []RepoTarget{repoTarget},
		Server:              serverCfg,
		Panel:               panelCfg,
		Notify:              notifyCfg,
		Sandbox:             sandboxCfg,
		GateMode:            gateMode,
		DryRun:              getenv("AUTOSYNC_DRY_RUN") == "1",
	}, nil
}

func (c Config) EffectiveRepos() []RepoTarget {
	if len(c.Repos) > 0 {
		return c.Repos
	}
	if strings.TrimSpace(c.Repo) == "" {
		return nil
	}
	owner, name := c.RepoOwner, c.RepoName
	if owner == "" || name == "" {
		if parsedOwner, parsedName, err := splitRepo(c.Repo); err == nil {
			owner, name = parsedOwner, parsedName
		}
	}
	pending := c.Labels.Pending
	if pending == "" {
		pending = "pstack-update"
	}
	labels := defaultLabels(c.Labels, pending)
	base := c.BaseBranch
	if base == "" {
		base = "main"
	}
	return []RepoTarget{
		{
			Repo:              c.Repo,
			RepoOwner:         owner,
			RepoName:          name,
			BaseBranch:        base,
			CloneURL:          fmt.Sprintf("git@github.com:%s.git", c.Repo),
			Workspace:         c.Workspace,
			AllowInRepoConfig: true,
			Labels:            labels,
			Routes: []RouteConfig{
				{Label: labels.Pending, Profile: "pstack-sync"},
			},
		},
	}
}

func (c Config) ResolveProfile(name string) (ProfileConfig, error) {
	key := strings.TrimSpace(name)
	if key == "" {
		key = "general"
	}
	if prof, ok := c.Profiles[key]; ok {
		return normalizeProfile(key, cloneProfile(prof))
	}
	builtins := BuiltinProfiles()
	if prof, ok := builtins[key]; ok {
		if key == "pstack-sync" && strings.TrimSpace(c.BranchPrefix) != "" {
			prof.BranchPrefix = c.BranchPrefix
		}
		return normalizeProfile(key, prof)
	}
	return ProfileConfig{}, fmt.Errorf("unknown profile %q", name)
}

type rawFileConfig struct {
	WorkspaceRoot       string                      `json:"workspace_root"`
	LogDir              string                      `json:"log_dir"`
	LogRetentionDays    *int                        `json:"log_retention_days"`
	MaxIssuesPerRun     *int                        `json:"max_issues_per_run"`
	MaxConcurrency      *int                        `json:"max_concurrency"`
	StaleRunningTimeout string                      `json:"stale_running_timeout"`
	VerifyMaxRetries    *int                        `json:"verify_max_retries"`
	ProgressComment     *bool                       `json:"progress_comment"`
	GHCommand           string                      `json:"gh_command"`
	GitCommand          string                      `json:"git_command"`
	Agent               string                      `json:"agent"`
	DSHCommand          string                      `json:"dsh_command"`
	DSHProfile          string                      `json:"dsh_profile"`
	DSHArgs             []string                    `json:"dsh_args"`
	DSHTimeout          string                      `json:"dsh_timeout"`
	ImplTimeout         string                      `json:"impl_timeout"`
	ReviewTimeout       string                      `json:"review_timeout"`
	TaskLogTimeout      string                      `json:"task_log_timeout"`
	CIWaitTimeout       string                      `json:"ci_wait_timeout"`
	CIPollInterval      string                      `json:"ci_poll_interval"`
	CINoChecksGrace     string                      `json:"ci_no_checks_grace"`
	LeaseTTL            string                      `json:"lease_ttl"`
	WorkerID            string                      `json:"worker_id"`
	PiCommand           string                      `json:"pi_command"`
	PiArgs              []string                    `json:"pi_args"`
	DecisionFile        string                      `json:"decision_file"`
	EnvStrip            []string                    `json:"env_strip"`
	DryRun              bool                        `json:"dry_run"`
	Profiles            map[string]rawProfileConfig `json:"profiles"`
	Repos               []rawRepoTarget             `json:"repos"`
	Server              rawServerConfig             `json:"server"`
	Panel               rawPanelConfig              `json:"panel"`
	Notify              rawNotifyConfig             `json:"notify"`
	Sandbox             rawSandboxConfig            `json:"sandbox"`
}

type rawSandboxConfig struct {
	Mode         string   `json:"mode"`
	BwrapCommand string   `json:"bwrap_command"`
	ExtraROBind  []string `json:"extra_ro_bind"`
	ExtraRWBind  []string `json:"extra_rw_bind"`
	UnshareNet   bool     `json:"unshare_net"`
}

type rawServerConfig struct {
	Listen            string `json:"listen"`
	WebhookPath       string `json:"webhook_path"`
	WebhookSecret     string `json:"webhook_secret"`
	WebhookSecretEnv  string `json:"webhook_secret_env"`
	WebhookSecretFile string `json:"webhook_secret_file"`
	PollInterval      string `json:"poll_interval"`
	QueueSize         *int   `json:"queue_size"`
}

type rawPanelConfig struct {
	Enabled          *bool  `json:"enabled"`
	SessionTTL       string `json:"session_ttl"`
	RunRetentionDays *int   `json:"run_retention_days"`
}

type rawNotifyTarget struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	URLEnv    string `json:"url_env"`
	Secret    string `json:"secret"`
	SecretEnv string `json:"secret_env"`
	ChatID    string `json:"chat_id"`
}

type rawNotifyConfig struct {
	Events  []string          `json:"events"`
	Targets []rawNotifyTarget `json:"targets"`
}

type rawProfileConfig struct {
	Mode                     string          `json:"mode"`
	BranchPrefix             string          `json:"branch_prefix"`
	UpstreamSubmodule        string          `json:"upstream_submodule"`
	RequireAuthorAssociation []string        `json:"require_author_association"`
	AllowedAuthors           []string        `json:"allowed_authors"`
	ReadFiles                []string        `json:"read_files"`
	Instructions             []string        `json:"instructions"`
	ReviewInstructions       []string        `json:"review_instructions"`
	SetupCommands            []string        `json:"setup_commands"`
	VerifyCommands           []string        `json:"verify_commands"`
	ForbiddenPaths           []string        `json:"forbidden_paths"`
	MaxFileSizeBytes         int64           `json:"max_file_size_bytes"`
	RunReview                *bool           `json:"run_review"`
	RunTaskLog               *bool           `json:"run_task_log"`
	PollCI                   *bool           `json:"poll_ci"`
	AllowMajor               *bool           `json:"allow_major"`
	Outcome                  string          `json:"outcome"`
	Nodes                    json.RawMessage `json:"nodes"`
	CloseIssueOnMerge        *bool           `json:"close_issue_on_merge"`
	AllowPRFeedback          *bool           `json:"allow_pr_feedback"`
	Agent                    string          `json:"agent"`
	ImplTimeout              string          `json:"impl_timeout"`
	ReviewTimeout            string          `json:"review_timeout"`
}

type rawLabels struct {
	Pending    string `json:"pending"`
	Running    string `json:"running"`
	Done       string `json:"done"`
	Failed     string `json:"failed"`
	NeedsHuman string `json:"needs_human"`
}

type rawRouteConfig struct {
	Label   string `json:"label"`
	Profile string `json:"profile"`
}

type rawRepoTarget struct {
	Repo              string              `json:"repo"`
	BaseBranch        string              `json:"base_branch"`
	CloneURL          string              `json:"clone_url"`
	Workspace         string              `json:"workspace"`
	WorktreeDir       string              `json:"worktree_dir"`
	AllowInRepoConfig *bool               `json:"allow_in_repo_config"`
	RiskPolicy        string              `json:"risk_policy"`
	Labels            rawLabels           `json:"labels"`
	Routes            []rawRouteConfig    `json:"routes"`
	Automerge         *rawAutomergeConfig `json:"automerge"`
}

type rawAutomergeConfig struct {
	Mode               string   `json:"mode"`
	MaxRisk            string   `json:"max_risk"`
	RequireLabel       string   `json:"require_label"`
	MergeMethod        string   `json:"merge_method"`
	MaxFiles           *int     `json:"max_files"`
	MaxLines           *int     `json:"max_lines"`
	ForbiddenPaths     []string `json:"forbidden_paths"`
	AllowedChannels    []string `json:"allowed_channels"`
	AllowChannelChange *bool    `json:"allow_channel_change"`
	Recheck            *bool    `json:"recheck"`
	Review             *bool    `json:"review"`
	ReviewAgent        string   `json:"review_agent"`
	MaxPerRun          *int     `json:"max_per_run"`
}

func LoadFile(path string, getenv func(string) string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	clean := StripJSONC(data)
	if len(bytes.TrimSpace(clean)) == 0 {
		return Config{}, fmt.Errorf("config %s is empty", path)
	}

	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.DisallowUnknownFields()

	var raw rawFileConfig
	if err := dec.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("decode config %s: %w", path, err)
	}
	if err := ensureEOF(dec); err != nil {
		return Config{}, fmt.Errorf("decode config %s: %w", path, err)
	}

	agentName := fallbackString(raw.Agent, "dsh")
	if err := validateAgent(agentName); err != nil {
		return Config{}, fmt.Errorf("agent %w", err)
	}

	dshTimeout, err := parsePositiveDuration("dsh_timeout", raw.DSHTimeout, defaultImplTimeout)
	if err != nil {
		return Config{}, err
	}
	implTimeout, err := parsePositiveDuration("impl_timeout", raw.ImplTimeout, dshTimeout)
	if err != nil {
		return Config{}, err
	}
	reviewTimeout, err := parsePositiveDuration("review_timeout", raw.ReviewTimeout, defaultReviewTimeout)
	if err != nil {
		return Config{}, err
	}
	taskLogTimeout, err := parsePositiveDuration("task_log_timeout", raw.TaskLogTimeout, defaultTaskLogTimeout)
	if err != nil {
		return Config{}, err
	}
	ciWaitTimeout, err := parsePositiveDuration("ci_wait_timeout", raw.CIWaitTimeout, defaultCIWaitTimeout)
	if err != nil {
		return Config{}, err
	}
	leaseTTL, err := parsePositiveDuration("lease_ttl", raw.LeaseTTL, defaultLeaseTTL)
	if err != nil {
		return Config{}, err
	}
	ciPollInterval, err := parsePositiveDuration("ci_poll_interval", raw.CIPollInterval, defaultCIPollInterval)
	if err != nil {
		return Config{}, err
	}
	ciNoChecksGrace, err := parsePositiveDuration("ci_no_checks_grace", raw.CINoChecksGrace, defaultCINoChecksGrace)
	if err != nil {
		return Config{}, err
	}
	staleTimeout, err := parsePositiveDuration("stale_running_timeout", raw.StaleRunningTimeout, defaultStaleRunningTimeout)
	if err != nil {
		return Config{}, err
	}

	retentionDays := defaultLogRetentionDays
	if raw.LogRetentionDays != nil {
		if *raw.LogRetentionDays < 0 {
			return Config{}, fmt.Errorf("log_retention_days must be >= 0")
		}
		retentionDays = *raw.LogRetentionDays
	}

	maxIssues := defaultMaxIssuesPerRun
	if raw.MaxIssuesPerRun != nil {
		if *raw.MaxIssuesPerRun < 0 {
			return Config{}, fmt.Errorf("max_issues_per_run must be >= 0")
		}
		maxIssues = *raw.MaxIssuesPerRun
	}

	verifyRetries := defaultVerifyMaxRetries
	if raw.VerifyMaxRetries != nil {
		if *raw.VerifyMaxRetries < 0 {
			return Config{}, fmt.Errorf("verify_max_retries must be >= 0")
		}
		verifyRetries = *raw.VerifyMaxRetries
	}

	maxConcurrency := 1
	if raw.MaxConcurrency != nil {
		if *raw.MaxConcurrency < 0 {
			return Config{}, fmt.Errorf("max_concurrency must be >= 0")
		}
		if *raw.MaxConcurrency > 0 {
			maxConcurrency = *raw.MaxConcurrency
		}
	}
	if getenv != nil {
		if rawEnv := strings.TrimSpace(getenv("AUTOSYNC_MAX_CONCURRENCY")); rawEnv != "" {
			parsed, convErr := strconv.Atoi(rawEnv)
			if convErr != nil || parsed < 0 {
				return Config{}, fmt.Errorf("AUTOSYNC_MAX_CONCURRENCY must be a non-negative integer, got %q", rawEnv)
			}
			if parsed > 0 {
				maxConcurrency = parsed
			}
		}
	}

	progressComment := raw.ProgressComment
	if getenv != nil {
		if rawEnv := strings.TrimSpace(getenv("AUTOSYNC_PROGRESS_COMMENT")); rawEnv != "" {
			enabled := rawEnv != "0" && !strings.EqualFold(rawEnv, "false")
			progressComment = &enabled
		}
	}

	sandboxCfg, err := buildSandboxConfig(raw.Sandbox, getenv)
	if err != nil {
		return Config{}, err
	}
	gateMode, err := gateModeFrom(getenv)
	if err != nil {
		return Config{}, err
	}
	panelCfg, err := buildPanelConfig(getenv)
	if err != nil {
		return Config{}, err
	}
	if raw.Panel.Enabled != nil {
		panelCfg.Enabled = *raw.Panel.Enabled
	}
	if strings.TrimSpace(raw.Panel.SessionTTL) != "" {
		parsed, parseErr := time.ParseDuration(strings.TrimSpace(raw.Panel.SessionTTL))
		if parseErr != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("panel.session_ttl must be a positive duration, got %q", raw.Panel.SessionTTL)
		}
		panelCfg.SessionTTL = parsed
	}
	if raw.Panel.RunRetentionDays != nil {
		if *raw.Panel.RunRetentionDays <= 0 {
			return Config{}, fmt.Errorf("panel.run_retention_days must be positive")
		}
		panelCfg.RunRetentionDays = *raw.Panel.RunRetentionDays
	}

	profiles, err := buildProfiles(raw.Profiles, strings.TrimSpace(raw.Agent))
	if err != nil {
		return Config{}, err
	}

	if len(raw.Repos) == 0 {
		return Config{}, fmt.Errorf("config %s must define at least one repository in repos", path)
	}

	repos := make([]RepoTarget, 0, len(raw.Repos))
	for index, item := range raw.Repos {
		target, targetErr := buildRepoTarget(item, profiles)
		if targetErr != nil {
			return Config{}, fmt.Errorf("repos[%d]: %w", index, targetErr)
		}
		repos = append(repos, target)
	}

	dryRun := raw.DryRun
	if getenv != nil && getenv("AUTOSYNC_DRY_RUN") == "1" {
		dryRun = true
	}

	serverCfg, serverStrip, err := buildServerConfig(raw.Server, getenv)
	if err != nil {
		return Config{}, err
	}
	notifyCfg, notifyStrip, err := buildNotifyConfig(raw.Notify, getenv)
	if err != nil {
		return Config{}, err
	}

	envStrip := append([]string(nil), raw.EnvStrip...)
	envStrip = append(envStrip, serverStrip...)
	envStrip = append(envStrip, notifyStrip...)

	cfg := Config{
		ConfigPath:          path,
		Repo:                repos[0].Repo,
		RepoOwner:           repos[0].RepoOwner,
		RepoName:            repos[0].RepoName,
		BaseBranch:          repos[0].BaseBranch,
		Workspace:           repos[0].Workspace,
		WorkspaceRoot:       fallbackString(raw.WorkspaceRoot, defaultWorkspaceRoot),
		LogDir:              fallbackString(raw.LogDir, defaultLogDir),
		LogRetentionDays:    retentionDays,
		MaxIssuesPerRun:     maxIssues,
		MaxConcurrency:      maxConcurrency,
		StaleRunningTimeout: staleTimeout,
		VerifyMaxRetries:    verifyRetries,
		ProgressComment:     progressComment,
		GHCommand:           fallbackString(raw.GHCommand, "gh"),
		GitCommand:          fallbackString(raw.GitCommand, "git"),
		Agent:               agentName,
		DSHCommand:          fallbackString(raw.DSHCommand, "dsh"),
		DSHProfile:          fallbackString(raw.DSHProfile, "headless"),
		DSHArgs:             raw.DSHArgs,
		DSHTimeout:          dshTimeout,
		ImplTimeout:         implTimeout,
		ReviewTimeout:       reviewTimeout,
		TaskLogTimeout:      taskLogTimeout,
		CIWaitTimeout:       ciWaitTimeout,
		CIPollInterval:      ciPollInterval,
		CINoChecksGrace:     ciNoChecksGrace,
		LeaseTTL:            leaseTTL,
		WorkerID:            fallbackString(raw.WorkerID, defaultWorkerID()),
		PiCommand:           fallbackString(raw.PiCommand, "pi"),
		PiArgs:              raw.PiArgs,
		BranchPrefix:        profiles["pstack-sync"].BranchPrefix,
		DecisionFile:        fallbackString(raw.DecisionFile, ".dsh-decision.json"),
		EnvStrip:            envStrip,
		Labels:              repos[0].Labels,
		Profiles:            profiles,
		Repos:               repos,
		Server:              serverCfg,
		Panel:               panelCfg,
		Notify:              notifyCfg,
		Sandbox:             sandboxCfg,
		GateMode:            gateMode,
		DryRun:              dryRun,
	}
	return cfg, nil
}

func buildProfiles(rawProfiles map[string]rawProfileConfig, agent string) (map[string]ProfileConfig, error) {
	profiles := BuiltinProfiles()
	for name, raw := range rawProfiles {
		key := strings.TrimSpace(name)
		if key == "" {
			return nil, fmt.Errorf("profile name must not be empty")
		}
		base, exists := profiles[key]
		if !exists {
			base = ProfileConfig{Mode: ProfileModeGeneral}
		}
		merged, err := overlayRawProfile(key, base, raw, agent)
		if err != nil {
			return nil, err
		}
		profiles[key] = merged
	}
	return profiles, nil
}

func overlayRawProfile(name string, base ProfileConfig, raw rawProfileConfig, agent string) (ProfileConfig, error) {
	out := cloneProfile(base)
	if strings.TrimSpace(raw.Mode) != "" {
		out.Mode = strings.TrimSpace(raw.Mode)
	}
	if strings.TrimSpace(raw.BranchPrefix) != "" {
		out.BranchPrefix = strings.TrimSpace(raw.BranchPrefix)
	}
	if raw.UpstreamSubmodule != "" {
		out.UpstreamSubmodule = strings.TrimSpace(raw.UpstreamSubmodule)
	}
	if raw.RequireAuthorAssociation != nil {
		out.RequireAuthorAssociation = append([]string(nil), raw.RequireAuthorAssociation...)
	}
	if raw.AllowedAuthors != nil {
		out.AllowedAuthors = append([]string(nil), raw.AllowedAuthors...)
	}
	if raw.ReadFiles != nil {
		out.ReadFiles = append([]string(nil), raw.ReadFiles...)
	}
	if raw.Instructions != nil {
		out.Instructions = append([]string(nil), raw.Instructions...)
	}
	if raw.ReviewInstructions != nil {
		out.ReviewInstructions = append([]string(nil), raw.ReviewInstructions...)
	}
	if raw.SetupCommands != nil {
		out.SetupCommands = append([]string(nil), raw.SetupCommands...)
	}
	if raw.VerifyCommands != nil {
		out.VerifyCommands = append([]string(nil), raw.VerifyCommands...)
	}
	if raw.ForbiddenPaths != nil {
		out.ForbiddenPaths = append([]string(nil), raw.ForbiddenPaths...)
	}
	if raw.MaxFileSizeBytes > 0 {
		out.MaxFileSizeBytes = raw.MaxFileSizeBytes
	}
	if raw.RunReview != nil {
		out.RunReview = boolPtr(*raw.RunReview)
	}
	if raw.RunTaskLog != nil {
		out.RunTaskLog = boolPtr(*raw.RunTaskLog)
	}
	if raw.PollCI != nil {
		out.PollCI = boolPtr(*raw.PollCI)
	}
	if raw.AllowMajor != nil {
		out.AllowMajor = boolPtr(*raw.AllowMajor)
	}
	if len(raw.Nodes) > 0 {
		nodes, decodeErr := workflow.Decode(raw.Nodes)
		if decodeErr != nil {
			return ProfileConfig{}, fmt.Errorf("profile %q: %w", name, decodeErr)
		}
		outcome := workflow.Outcome(strings.TrimSpace(raw.Outcome))
		if outcome == "" {
			outcome = workflow.OutcomeDraftPR
		}
		if len(out.Instructions) > 0 || len(out.ReviewInstructions) > 0 {
			return ProfileConfig{}, fmt.Errorf("profile %q: nodes cannot be combined with instructions or review_instructions", name)
		}
		if validateErr := workflow.Validate(nodes, outcome, agent); validateErr != nil {
			return ProfileConfig{}, fmt.Errorf("profile %q: %w", name, validateErr)
		}
		out.Nodes = nodes
		out.Outcome = outcome
	} else if strings.TrimSpace(raw.Outcome) != "" {
		return ProfileConfig{}, fmt.Errorf("profile %q: outcome requires nodes", name)
	}
	if raw.CloseIssueOnMerge != nil {
		out.CloseIssueOnMerge = boolPtr(*raw.CloseIssueOnMerge)
	}
	if raw.AllowPRFeedback != nil {
		out.AllowPRFeedback = boolPtr(*raw.AllowPRFeedback)
	}
	if strings.TrimSpace(raw.Agent) != "" {
		out.Agent = strings.TrimSpace(raw.Agent)
	}
	if strings.TrimSpace(raw.ImplTimeout) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(raw.ImplTimeout))
		if err != nil || parsed <= 0 {
			return ProfileConfig{}, fmt.Errorf("profile %q invalid impl_timeout %q", name, raw.ImplTimeout)
		}
		out.ImplTimeout = parsed
	}
	if strings.TrimSpace(raw.ReviewTimeout) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(raw.ReviewTimeout))
		if err != nil || parsed <= 0 {
			return ProfileConfig{}, fmt.Errorf("profile %q invalid review_timeout %q", name, raw.ReviewTimeout)
		}
		out.ReviewTimeout = parsed
	}
	return normalizeProfile(name, out)
}

func buildRepoTarget(raw rawRepoTarget, profiles map[string]ProfileConfig) (RepoTarget, error) {
	repo := strings.TrimSpace(raw.Repo)
	owner, name, err := splitRepo(repo)
	if err != nil {
		return RepoTarget{}, err
	}
	if len(raw.Routes) == 0 {
		return RepoTarget{}, fmt.Errorf("repo %q must define at least one route", repo)
	}
	routes := make([]RouteConfig, 0, len(raw.Routes))
	seenLabels := make(map[string]bool, len(raw.Routes))
	for _, r := range raw.Routes {
		label := strings.TrimSpace(r.Label)
		profName := strings.TrimSpace(r.Profile)
		if label == "" {
			return RepoTarget{}, fmt.Errorf("repo %q has route with empty label", repo)
		}
		if seenLabels[label] {
			return RepoTarget{}, fmt.Errorf("repo %q has duplicate route label %q", repo, label)
		}
		seenLabels[label] = true
		if profName == "" {
			return RepoTarget{}, fmt.Errorf("repo %q route %q has empty profile", repo, label)
		}
		if _, ok := profiles[profName]; !ok {
			return RepoTarget{}, fmt.Errorf("repo %q route %q references unknown profile %q", repo, label, profName)
		}
		routes = append(routes, RouteConfig{Label: label, Profile: profName})
	}

	allowInRepo := true
	if raw.AllowInRepoConfig != nil {
		allowInRepo = *raw.AllowInRepoConfig
	}

	labels := defaultLabels(Labels{
		Pending:    strings.TrimSpace(raw.Labels.Pending),
		Running:    strings.TrimSpace(raw.Labels.Running),
		Done:       strings.TrimSpace(raw.Labels.Done),
		Failed:     strings.TrimSpace(raw.Labels.Failed),
		NeedsHuman: strings.TrimSpace(raw.Labels.NeedsHuman),
	}, routes[0].Label)

	cloneURL := strings.TrimSpace(raw.CloneURL)
	if cloneURL == "" {
		cloneURL = fmt.Sprintf("git@github.com:%s.git", repo)
	}

	automerge, err := buildAutomergeConfig(raw.Automerge)
	if err != nil {
		return RepoTarget{}, fmt.Errorf("repo %q: %w", repo, err)
	}

	return RepoTarget{
		Repo:              repo,
		RepoOwner:         owner,
		RepoName:          name,
		BaseBranch:        fallbackString(raw.BaseBranch, "main"),
		CloneURL:          cloneURL,
		Workspace:         strings.TrimSpace(raw.Workspace),
		WorktreeDir:       strings.TrimSpace(raw.WorktreeDir),
		AllowInRepoConfig: allowInRepo,
		RiskPolicy:        fallbackString(strings.TrimSpace(raw.RiskPolicy), ".github/risk-policy.json"),
		Labels:            labels,
		Routes:            routes,
		Automerge:         automerge,
	}, nil
}

const (
	defaultAutomergeLabel    = "automerge"
	defaultAutomergeMaxFiles = 40
	defaultAutomergeMaxLines = 1500
	defaultAutomergeMaxRun   = 3
)

var defaultAutomergeForbiddenPaths = []string{".github/workflows/", "CODEOWNERS"}

// buildAutomergeConfig validates the merge policy at load time. An absent block
// is off, so adding this feature never changes an existing deployment.
func buildAutomergeConfig(raw *rawAutomergeConfig) (AutomergeConfig, error) {
	out := AutomergeConfig{
		Mode:            "off",
		MaxRisk:         "patch",
		RequireLabel:    defaultAutomergeLabel,
		MergeMethod:     "squash",
		MaxFiles:        defaultAutomergeMaxFiles,
		MaxLines:        defaultAutomergeMaxLines,
		ForbiddenPaths:  append([]string(nil), defaultAutomergeForbiddenPaths...),
		AllowedChannels: []string{"stable", "rc"},
		Recheck:         true,
		Review:          true,
		MaxPerRun:       defaultAutomergeMaxRun,
	}
	if raw == nil {
		return out, nil
	}

	mode := strings.ToLower(strings.TrimSpace(raw.Mode))
	switch mode {
	case "", "off":
		out.Mode = "off"
	case "observe", "enforce":
		out.Mode = mode
	default:
		return AutomergeConfig{}, fmt.Errorf("automerge mode %q must be off, observe, or enforce", raw.Mode)
	}

	maxRisk := strings.ToLower(strings.TrimSpace(raw.MaxRisk))
	switch maxRisk {
	case "":
	case "patch", "minor":
		out.MaxRisk = maxRisk
	default:
		return AutomergeConfig{}, fmt.Errorf("automerge max_risk %q must be patch or minor; major is never merged automatically", raw.MaxRisk)
	}

	method := strings.ToLower(strings.TrimSpace(raw.MergeMethod))
	switch method {
	case "":
	case "squash", "merge", "rebase":
		out.MergeMethod = method
	default:
		return AutomergeConfig{}, fmt.Errorf("automerge merge_method %q must be squash, merge, or rebase", raw.MergeMethod)
	}

	if label := strings.TrimSpace(raw.RequireLabel); label != "" {
		out.RequireLabel = label
	}
	if raw.MaxFiles != nil {
		if *raw.MaxFiles <= 0 {
			return AutomergeConfig{}, fmt.Errorf("automerge max_files must be positive")
		}
		out.MaxFiles = *raw.MaxFiles
	}
	if raw.MaxLines != nil {
		if *raw.MaxLines <= 0 {
			return AutomergeConfig{}, fmt.Errorf("automerge max_lines must be positive")
		}
		out.MaxLines = *raw.MaxLines
	}
	if raw.MaxPerRun != nil {
		if *raw.MaxPerRun <= 0 {
			return AutomergeConfig{}, fmt.Errorf("automerge max_per_run must be positive")
		}
		out.MaxPerRun = *raw.MaxPerRun
	}
	if raw.Recheck != nil {
		out.Recheck = *raw.Recheck
	}
	if raw.Review != nil {
		out.Review = *raw.Review
	}
	if agent := strings.TrimSpace(raw.ReviewAgent); agent != "" {
		if err := validateAgent(agent); err != nil {
			return AutomergeConfig{}, fmt.Errorf("automerge review_agent %w", err)
		}
		out.ReviewAgent = agent
	}
	if len(raw.ForbiddenPaths) > 0 {
		paths := make([]string, 0, len(raw.ForbiddenPaths))
		for _, path := range raw.ForbiddenPaths {
			if trimmed := strings.TrimSpace(path); trimmed != "" {
				paths = append(paths, trimmed)
			}
		}
		if len(paths) == 0 {
			return AutomergeConfig{}, fmt.Errorf("automerge forbidden_paths has no usable path")
		}
		out.ForbiddenPaths = paths
	}
	if len(raw.AllowedChannels) > 0 {
		channels := make([]string, 0, len(raw.AllowedChannels))
		for _, rawChannel := range raw.AllowedChannels {
			channel, ok := version.ParseChannel(rawChannel)
			if !ok {
				return AutomergeConfig{}, fmt.Errorf("automerge allowed_channels has unknown channel %q", rawChannel)
			}
			if channel == version.ChannelAlpha {
				return AutomergeConfig{}, fmt.Errorf("automerge allowed_channels cannot include alpha; alpha is never merged automatically")
			}
			channels = append(channels, channel.String())
		}
		out.AllowedChannels = channels
	}
	if raw.AllowChannelChange != nil {
		out.AllowChannelChange = *raw.AllowChannelChange
	}
	return out, nil
}

func defaultLabels(in Labels, pendingFallback string) Labels {
	if in.Pending == "" {
		in.Pending = pendingFallback
	}
	if in.Running == "" {
		in.Running = "auto-sync-running"
	}
	if in.Done == "" {
		in.Done = "auto-sync-done"
	}
	if in.Failed == "" {
		in.Failed = "auto-sync-failed"
	}
	if in.NeedsHuman == "" {
		in.NeedsHuman = "needs-human"
	}
	return in
}

func splitRepo(repo string) (string, string, error) {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("must be <owner>/<repo>, got %q", repo)
	}
	return parts[0], parts[1], nil
}

func validateAgent(agent string) error {
	if agent != "dsh" && agent != "pi" {
		return fmt.Errorf("must be dsh or pi, got %q", agent)
	}
	return nil
}

func parsePositiveDuration(field, raw string, fallback time.Duration) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", field, err)
	}
	if parsed <= 0 {
		return 0, fmt.Errorf("%s must be positive", field)
	}
	return parsed, nil
}

func parseDurationEnv(getenv func(string) string, key string, fallback time.Duration) (time.Duration, error) {
	trimmed := strings.TrimSpace(getenv(key))
	if trimmed == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if parsed <= 0 {
		return 0, fmt.Errorf("%s must be positive", key)
	}
	return parsed, nil
}

func splitCommandList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, line := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == ';' }) {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func fallbackString(val, fallback string) string {
	if trimmed := strings.TrimSpace(val); trimmed != "" {
		return trimmed
	}
	return fallback
}

func value(getenv func(string) string, key string, fallback string) string {
	if current := strings.TrimSpace(getenv(key)); current != "" {
		return current
	}
	return fallback
}

func buildServerConfig(raw rawServerConfig, getenv func(string) string) (ServerConfig, []string, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	listen := fallbackString(raw.Listen, defaultServerListen)
	if envListen := strings.TrimSpace(getenv("AUTOSYNC_LISTEN")); envListen != "" {
		listen = envListen
	}
	webhookPath := fallbackString(raw.WebhookPath, defaultWebhookPath)
	if envPath := strings.TrimSpace(getenv("AUTOSYNC_WEBHOOK_PATH")); envPath != "" {
		webhookPath = envPath
	}
	if !strings.HasPrefix(webhookPath, "/") {
		return ServerConfig{}, nil, fmt.Errorf("server.webhook_path must start with '/', got %q", webhookPath)
	}

	pollInterval, err := parseNonNegativeDuration("server.poll_interval", raw.PollInterval, defaultPollInterval)
	if err != nil {
		return ServerConfig{}, nil, err
	}
	if envPoll := strings.TrimSpace(getenv("AUTOSYNC_POLL_INTERVAL")); envPoll != "" {
		pollInterval, err = parseNonNegativeDuration("AUTOSYNC_POLL_INTERVAL", envPoll, defaultPollInterval)
		if err != nil {
			return ServerConfig{}, nil, err
		}
	}

	queueSize := defaultQueueSize
	if raw.QueueSize != nil {
		if *raw.QueueSize <= 0 {
			return ServerConfig{}, nil, fmt.Errorf("server.queue_size must be positive")
		}
		queueSize = *raw.QueueSize
	}

	secretEnv := fallbackString(raw.WebhookSecretEnv, "AUTOSYNC_WEBHOOK_SECRET")
	secretFile := fallbackString(raw.WebhookSecretFile, strings.TrimSpace(getenv("AUTOSYNC_WEBHOOK_SECRET_FILE")))
	secret := strings.TrimSpace(raw.WebhookSecret)
	if secret == "" && secretFile != "" {
		data, readErr := os.ReadFile(secretFile)
		if readErr != nil {
			return ServerConfig{}, nil, fmt.Errorf("read webhook secret file %s: %w", secretFile, readErr)
		}
		secret = strings.TrimSpace(string(data))
	}
	if secret == "" {
		secret = strings.TrimSpace(getenv(secretEnv))
	}

	var strip []string
	if secretEnv != "" {
		strip = append(strip, secretEnv)
	}

	return ServerConfig{
		Listen:        listen,
		WebhookPath:   webhookPath,
		WebhookSecret: secret,
		PollInterval:  pollInterval,
		QueueSize:     queueSize,
	}, strip, nil
}

var validNotifyEvents = map[string]bool{
	"needs_human":     true,
	"failed":          true,
	"done":            true,
	"stale_recovered": true,
}

var validNotifyTypes = map[string]bool{
	"generic":  true,
	"feishu":   true,
	"slack":    true,
	"discord":  true,
	"telegram": true,
}

func buildNotifyConfig(raw rawNotifyConfig, getenv func(string) string) (NotifyConfig, []string, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	events := raw.Events
	if len(events) == 0 {
		events = []string{"needs_human", "failed", "stale_recovered"}
	}
	normalizedEvents := make([]string, 0, len(events))
	for _, ev := range events {
		name := strings.TrimSpace(ev)
		if !validNotifyEvents[name] {
			return NotifyConfig{}, nil, fmt.Errorf("notify.events contains unknown event %q", ev)
		}
		normalizedEvents = append(normalizedEvents, name)
	}

	var targets []NotifyTarget
	var strip []string
	for index, item := range raw.Targets {
		if key := strings.TrimSpace(item.URLEnv); key != "" {
			strip = append(strip, key)
		}
		if key := strings.TrimSpace(item.SecretEnv); key != "" {
			strip = append(strip, key)
		}

		targetURL := strings.TrimSpace(item.URL)
		if targetURL == "" {
			if envName := strings.TrimSpace(item.URLEnv); envName != "" {
				targetURL = strings.TrimSpace(getenv(envName))
				if targetURL == "" {
					continue
				}
			} else {
				return NotifyConfig{}, nil, fmt.Errorf("notify.targets[%d] requires url or url_env", index)
			}
		}
		if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
			return NotifyConfig{}, nil, fmt.Errorf("notify.targets[%d].url must start with http:// or https://", index)
		}

		kind := strings.ToLower(strings.TrimSpace(item.Type))
		if kind == "" {
			kind = DetectNotifyType(targetURL)
		}
		if !validNotifyTypes[kind] {
			return NotifyConfig{}, nil, fmt.Errorf("notify.targets[%d] has unsupported type %q", index, kind)
		}

		secret := strings.TrimSpace(item.Secret)
		if secret == "" && strings.TrimSpace(item.SecretEnv) != "" {
			secret = strings.TrimSpace(getenv(strings.TrimSpace(item.SecretEnv)))
		}
		chatID := strings.TrimSpace(item.ChatID)
		if kind == "telegram" && chatID == "" {
			return NotifyConfig{}, nil, fmt.Errorf("notify.targets[%d] (telegram) requires chat_id", index)
		}
		targets = append(targets, NotifyTarget{
			Type:   kind,
			URL:    targetURL,
			Secret: secret,
			ChatID: chatID,
		})
	}

	return NotifyConfig{
		Events:  normalizedEvents,
		Targets: targets,
	}, strip, nil
}

func buildNotifyConfigFromEnv(getenv func(string) string) (NotifyConfig, []string, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var events []string
	if raw := strings.TrimSpace(getenv("AUTOSYNC_NOTIFY_EVENTS")); raw != "" {
		for _, item := range strings.Split(raw, ",") {
			trimmed := strings.TrimSpace(item)
			if trimmed != "" {
				events = append(events, trimmed)
			}
		}
	}
	var targets []rawNotifyTarget
	if notifyURL := strings.TrimSpace(getenv("AUTOSYNC_NOTIFY_URL")); notifyURL != "" {
		targets = append(targets, rawNotifyTarget{
			Type:   strings.TrimSpace(getenv("AUTOSYNC_NOTIFY_TYPE")),
			URL:    notifyURL,
			Secret: strings.TrimSpace(getenv("AUTOSYNC_NOTIFY_SECRET")),
			ChatID: strings.TrimSpace(getenv("AUTOSYNC_NOTIFY_CHAT_ID")),
		})
	}
	return buildNotifyConfig(rawNotifyConfig{
		Events:  events,
		Targets: targets,
	}, getenv)
}

func parseNonNegativeDuration(field, raw string, fallback time.Duration) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", field, err)
	}
	if parsed < 0 {
		return 0, fmt.Errorf("%s must be >= 0", field)
	}
	return parsed, nil
}

func buildSandboxConfig(raw rawSandboxConfig, getenv func(string) string) (SandboxConfig, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	mode := strings.ToLower(fallbackString(raw.Mode, "off"))
	if envMode := strings.ToLower(strings.TrimSpace(getenv("AUTOSYNC_SANDBOX"))); envMode != "" {
		mode = envMode
	}
	if mode != "off" && mode != "auto" && mode != "bwrap" {
		return SandboxConfig{}, fmt.Errorf("sandbox.mode must be off, auto, or bwrap, got %q", mode)
	}

	bwrapCmd := fallbackString(raw.BwrapCommand, "bwrap")
	if envCmd := strings.TrimSpace(getenv("AUTOSYNC_BWRAP_COMMAND")); envCmd != "" {
		bwrapCmd = envCmd
	}

	return SandboxConfig{
		Mode:         mode,
		BwrapCommand: bwrapCmd,
		ExtraROBind:  append([]string(nil), raw.ExtraROBind...),
		ExtraRWBind:  append([]string(nil), raw.ExtraRWBind...),
		UnshareNet:   raw.UnshareNet,
	}, nil
}
