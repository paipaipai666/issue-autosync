package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/execx"
	"github.com/paipaipai666/issue-autosync/internal/notify"
	"github.com/paipaipai666/issue-autosync/internal/sandbox"
)

// Status represents the outcome severity of a preflight check.
type Status string

const (
	StatusOK   Status = "ok"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
)

// CheckResult holds the outcome of one diagnostic check.
type CheckResult struct {
	Name   string
	Status Status
	Detail string
}

// Options customizes preflight diagnostics.
type Options struct {
	SkipRemote bool
	TestNotify bool
}

// Report aggregates all preflight check results.
type Report struct {
	Checks []CheckResult
}

// HasFailures reports whether any diagnostic check failed.
func (r Report) HasFailures() bool {
	for _, c := range r.Checks {
		if c.Status == StatusFail {
			return true
		}
	}
	return false
}

// FormatReport renders Report into a human-readable multi-line summary.
func FormatReport(r Report) string {
	var b strings.Builder
	b.WriteString("issue-autosync doctor report\n")
	b.WriteString("============================\n")
	var okCount, warnCount, failCount int
	for _, c := range r.Checks {
		tag := "[OK]  "
		switch c.Status {
		case StatusWarn:
			tag = "[WARN]"
			warnCount++
		case StatusFail:
			tag = "[FAIL]"
			failCount++
		default:
			okCount++
		}
		fmt.Fprintf(&b, "%s %-22s %s\n", tag, c.Name, strings.TrimSpace(c.Detail))
	}
	fmt.Fprintf(&b, "\nSummary: %d passed, %d warning(s), %d failure(s)\n", okCount, warnCount, failCount)
	return b.String()
}

// Run executes preflight environment checks against cfg.
func Run(ctx context.Context, cfg config.Config, opts Options) Report {
	var report Report
	repos := cfg.EffectiveRepos()

	report.Checks = append(report.Checks, checkConfig(cfg, repos))
	report.Checks = append(report.Checks, checkDirectories(cfg, repos))

	gitCmd := nonEmptyOr(cfg.GitCommand, "git")
	ghCmd := nonEmptyOr(cfg.GHCommand, "gh")

	report.Checks = append(report.Checks, checkCommandVersion(ctx, "git", gitCmd, "--version"))
	report.Checks = append(report.Checks, checkCommandVersion(ctx, "gh", ghCmd, "--version"))
	report.Checks = append(report.Checks, checkAgentBinaries(cfg, repos))
	report.Checks = append(report.Checks, checkSandbox(cfg.Sandbox))
	report.Checks = append(report.Checks, checkPanel(cfg))

	if !opts.SkipRemote {
		report.Checks = append(report.Checks, checkGHAuth(ctx, ghCmd))
		for _, target := range repos {
			report.Checks = append(report.Checks, checkRemoteRepo(ctx, gitCmd, target))
		}
	}

	if opts.TestNotify {
		report.Checks = append(report.Checks, checkNotifications(ctx, cfg, repos))
	}

	return report
}

func checkConfig(cfg config.Config, repos []config.RepoTarget) CheckResult {
	if len(repos) == 0 {
		return CheckResult{
			Name:   "config",
			Status: StatusFail,
			Detail: "no target repositories configured (set AUTOSYNC_CONFIG or AUTOSYNC_REPO)",
		}
	}
	mode := strings.TrimSpace(cfg.Sandbox.Mode)
	if mode == "" {
		mode = "off"
	}
	return CheckResult{
		Name:   "config",
		Status: StatusOK,
		Detail: fmt.Sprintf("%d repo(s), max_concurrency=%d, sandbox=%s", len(repos), cfg.EffectiveMaxConcurrency(), mode),
	}
}

func checkPanel(cfg config.Config) CheckResult {
	if !cfg.Panel.Enabled {
		return CheckResult{Name: "panel", Status: StatusOK, Detail: "disabled"}
	}
	if err := cfg.Panel.Validate(); err != nil {
		return CheckResult{Name: "panel", Status: StatusFail, Detail: err.Error()}
	}
	return CheckResult{
		Name:   "panel",
		Status: StatusOK,
		Detail: fmt.Sprintf("enabled, user=%s, session_ttl=%s, run_retention_days=%d", cfg.Panel.User, cfg.Panel.SessionTTL, cfg.Panel.RunRetentionDays),
	}
}

func checkDirectories(cfg config.Config, repos []config.RepoTarget) CheckResult {
	dirs := collectCheckDirs(cfg, repos)
	if len(dirs) == 0 {
		return CheckResult{
			Name:   "directories",
			Status: StatusWarn,
			Detail: "no workspace or log directories configured",
		}
	}
	for _, dir := range dirs {
		if err := probeWritableDir(dir); err != nil {
			return CheckResult{
				Name:   "directories",
				Status: StatusFail,
				Detail: fmt.Sprintf("%s is not writable: %v", dir, err),
			}
		}
	}
	return CheckResult{
		Name:   "directories",
		Status: StatusOK,
		Detail: fmt.Sprintf("writable (%s)", strings.Join(dirs, ", ")),
	}
}

func collectCheckDirs(cfg config.Config, repos []config.RepoTarget) []string {
	seen := make(map[string]bool)
	var dirs []string
	add := func(dir string) {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" {
			return
		}
		cleaned := filepath.Clean(trimmed)
		if seen[cleaned] {
			return
		}
		seen[cleaned] = true
		dirs = append(dirs, cleaned)
	}
	add(cfg.LogDir)
	add(cfg.WorkspaceRoot)
	add(cfg.Workspace)
	for _, repo := range repos {
		add(repo.Workspace)
	}
	return dirs
}

func probeWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".issue-autosync-doctor-*")
	if err != nil {
		return err
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}

func checkCommandVersion(ctx context.Context, checkName, cmd string, versionArg string) CheckResult {
	res, err := execx.RunOK(ctx, cmd, []string{versionArg}, execx.Options{Timeout: 10 * time.Second})
	if err != nil {
		return CheckResult{
			Name:   checkName,
			Status: StatusFail,
			Detail: err.Error(),
		}
	}
	line := firstLine(res.Stdout)
	if line == "" {
		line = cmd + " available"
	}
	return CheckResult{
		Name:   checkName,
		Status: StatusOK,
		Detail: line,
	}
}

func checkAgentBinaries(cfg config.Config, repos []config.RepoTarget) CheckResult {
	backends := make(map[string]bool)
	defaultAgent := strings.ToLower(strings.TrimSpace(cfg.Agent))
	if defaultAgent == "" {
		defaultAgent = "dsh"
	}
	backends[defaultAgent] = true

	for _, target := range repos {
		for _, route := range target.Routes {
			if prof, err := cfg.ResolveProfile(route.Profile); err == nil {
				agentName := strings.ToLower(strings.TrimSpace(prof.Agent))
				if agentName != "" {
					backends[agentName] = true
				}
			}
		}
	}

	keys := make([]string, 0, len(backends))
	for k := range backends {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var found []string
	var missing []string
	for _, backend := range keys {
		var bin string
		switch backend {
		case "pi":
			bin = nonEmptyOr(cfg.PiCommand, "pi")
		case "dsh":
			bin = nonEmptyOr(cfg.DSHCommand, "dsh")
		default:
			missing = append(missing, fmt.Sprintf("%s (unsupported backend)", backend))
			continue
		}
		resolved, err := exec.LookPath(bin)
		if err != nil {
			missing = append(missing, fmt.Sprintf("%s (%q not in PATH)", backend, bin))
			continue
		}
		found = append(found, fmt.Sprintf("%s=%s", backend, resolved))
	}

	if len(missing) > 0 {
		return CheckResult{
			Name:   "agent",
			Status: StatusFail,
			Detail: strings.Join(missing, "; "),
		}
	}
	return CheckResult{
		Name:   "agent",
		Status: StatusOK,
		Detail: strings.Join(found, ", "),
	}
}

func checkSandbox(sbCfg config.SandboxConfig) CheckResult {
	active, detail, err := sandbox.CheckAvailability(sbCfg)
	if err != nil {
		return CheckResult{
			Name:   "sandbox",
			Status: StatusFail,
			Detail: err.Error(),
		}
	}
	if active {
		return CheckResult{
			Name:   "sandbox",
			Status: StatusOK,
			Detail: detail,
		}
	}
	if strings.EqualFold(strings.TrimSpace(sbCfg.Mode), "auto") {
		return CheckResult{
			Name:   "sandbox",
			Status: StatusWarn,
			Detail: detail,
		}
	}
	return CheckResult{
		Name:   "sandbox",
		Status: StatusOK,
		Detail: detail,
	}
}

func checkGHAuth(ctx context.Context, ghCmd string) CheckResult {
	_, err := execx.RunOK(ctx, ghCmd, []string{"auth", "status"}, execx.Options{Timeout: 15 * time.Second})
	if err != nil {
		return CheckResult{
			Name:   "gh-auth",
			Status: StatusFail,
			Detail: err.Error(),
		}
	}
	return CheckResult{
		Name:   "gh-auth",
		Status: StatusOK,
		Detail: "authenticated",
	}
}

func checkRemoteRepo(ctx context.Context, gitCmd string, target config.RepoTarget) CheckResult {
	cloneURL := strings.TrimSpace(target.CloneURL)
	if cloneURL == "" {
		cloneURL = fmt.Sprintf("https://github.com/%s.git", target.Repo)
	}
	baseBranch := nonEmptyOr(target.BaseBranch, "main")
	res, err := execx.RunOK(ctx, gitCmd, []string{"ls-remote", "--heads", cloneURL, baseBranch}, execx.Options{Timeout: 20 * time.Second})
	name := "repo:" + target.Repo
	if err != nil {
		return CheckResult{
			Name:   name,
			Status: StatusFail,
			Detail: fmt.Sprintf("ls-remote %s failed: %v", cloneURL, err),
		}
	}
	if strings.TrimSpace(res.Stdout) == "" {
		return CheckResult{
			Name:   name,
			Status: StatusWarn,
			Detail: fmt.Sprintf("remote reachable, but base branch %q was not listed", baseBranch),
		}
	}
	return CheckResult{
		Name:   name,
		Status: StatusOK,
		Detail: fmt.Sprintf("reachable (base branch %s)", baseBranch),
	}
}

func checkNotifications(ctx context.Context, cfg config.Config, repos []config.RepoTarget) CheckResult {
	if len(cfg.Notify.Targets) == 0 {
		return CheckResult{
			Name:   "notify",
			Status: StatusWarn,
			Detail: "no notification targets configured",
		}
	}
	testCfg := cfg.Notify
	testCfg.Events = []string{notify.EventDone}
	repoName := "issue-autosync/doctor"
	if len(repos) > 0 && repos[0].Repo != "" {
		repoName = repos[0].Repo
	}
	dispatcher := notify.New(testCfg, nil)
	err := dispatcher.Notify(ctx, notify.Event{
		Type:        notify.EventDone,
		Repo:        repoName,
		IssueNumber: 0,
		IssueTitle:  "issue-autosync doctor test",
		Message:     "Preflight notification connectivity test from issue-autosync doctor.",
		Timestamp:   time.Now().UTC(),
	})
	if err != nil {
		return CheckResult{
			Name:   "notify",
			Status: StatusFail,
			Detail: err.Error(),
		}
	}
	return CheckResult{
		Name:   "notify",
		Status: StatusOK,
		Detail: fmt.Sprintf("delivered test notification to %d target(s)", len(cfg.Notify.Targets)),
	}
}

func nonEmptyOr(val, fallback string) string {
	if trimmed := strings.TrimSpace(val); trimmed != "" {
		return trimmed
	}
	return fallback
}

func firstLine(s string) string {
	trimmed := strings.TrimSpace(s)
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		return strings.TrimSpace(trimmed[:idx])
	}
	return trimmed
}
