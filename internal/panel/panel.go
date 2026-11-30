// Package panel serves the read-only web panel: runs, steps, logs, token usage, and workflows.
package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
)

const (
	defaultRetentionDays = 30
	logTailBytes         = 256 * 1024
	pendingPreviewChars  = 4096
)

// Stats is the live server state the overview shows.
type Stats struct {
	QueueDepth     int           `json:"queue_depth"`
	ActiveWorkers  int           `json:"active_workers"`
	MaxConcurrency int           `json:"max_concurrency"`
	Uptime         time.Duration `json:"uptime_ns"`
}

// Options wires the panel to the worker's data without handing it the whole config.
type Options struct {
	Auth             *Auth
	LogDir           string
	Repos            []config.RepoTarget
	Profiles         map[string]config.ProfileConfig
	Live             *runlog.Live
	Stats            func() Stats
	RunRetentionDays int
	Now              func() time.Time
}

// Panel holds the read-only views over run history and logs.
type Panel struct {
	auth      *Auth
	logDir    string
	runsDir   string
	repos     []config.RepoTarget
	profiles  map[string]config.ProfileConfig
	live      *runlog.Live
	stats     func() Stats
	retention int
	now       func() time.Time
	tmpl      *templateSet
}

// New returns the panel's HTTP handler. Routes live under /panel.
func New(options Options) http.Handler {
	now := options.Now
	if now == nil {
		now = time.Now
	}
	retention := options.RunRetentionDays
	if retention <= 0 {
		retention = defaultRetentionDays
	}
	panel := &Panel{
		auth: options.Auth, logDir: filepath.Clean(options.LogDir),
		runsDir: filepath.Join(options.LogDir, "runs"),
		repos:   options.Repos, profiles: options.Profiles, live: options.Live,
		stats: options.Stats, retention: retention, now: now, tmpl: parseTemplates(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /panel/login", panel.handleLoginForm)
	mux.HandleFunc("POST /panel/login", panel.handleLogin)
	mux.HandleFunc("POST /panel/logout", panel.handleLogout)
	mux.HandleFunc("GET /panel/{$}", panel.handleOverview)
	mux.HandleFunc("GET /panel/runs", panel.handleRuns)
	mux.HandleFunc("GET /panel/runs/{id}", panel.handleRun)
	mux.HandleFunc("GET /panel/workflows", panel.handleWorkflows)
	mux.HandleFunc("GET /panel/workflows/{owner}/{name}/{profile}", panel.handleWorkflow)
	mux.HandleFunc("GET /panel/api/overview", panel.apiOverview)
	mux.HandleFunc("GET /panel/api/runs", panel.apiRuns)
	mux.HandleFunc("GET /panel/api/runs/{id}", panel.apiRun)
	mux.HandleFunc("GET /panel/api/workflows", panel.apiWorkflows)
	mux.HandleFunc("GET /panel/api/log", panel.apiLog)
	return mux
}

func (p *Panel) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	if p.auth.Authenticated(r) {
		http.Redirect(w, r, "/panel/", http.StatusSeeOther)
		return
	}
	p.render(w, http.StatusOK, "login", map[string]any{"Error": "", "TTL": ttlText(p.auth)})
}

func (p *Panel) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		p.render(w, http.StatusBadRequest, "login", map[string]any{"Error": "表单无法解析", "TTL": ttlText(p.auth)})
		return
	}
	user := r.PostFormValue("user")
	password := r.PostFormValue("password")
	ok, wait := p.auth.Login(clientIP(r), user, password)
	if !ok {
		if wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			p.render(w, http.StatusTooManyRequests, "login", map[string]any{"Error": "尝试次数过多，请稍后再试", "TTL": ttlText(p.auth)})
			return
		}
		p.render(w, http.StatusUnauthorized, "login", map[string]any{"Error": "用户名或密码不正确", "TTL": ttlText(p.auth)})
		return
	}
	p.auth.SetSession(w, user)
	http.Redirect(w, r, "/panel/", http.StatusSeeOther)
}

func (p *Panel) handleLogout(w http.ResponseWriter, r *http.Request) {
	p.auth.ClearSession(w)
	http.Redirect(w, r, "/panel/login", http.StatusSeeOther)
}

func (p *Panel) handleOverview(w http.ResponseWriter, r *http.Request) {
	if !p.requirePage(w, r) {
		return
	}
	runs, err := p.loadRuns()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := p.overviewData(runs)
	data.User = p.auth.user
	data.Active = "overview"
	p.render(w, http.StatusOK, "overview", data)
}

func (p *Panel) handleRuns(w http.ResponseWriter, r *http.Request) {
	if !p.requirePage(w, r) {
		return
	}
	runs, err := p.loadRuns()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	filter := runFilter{
		Repo:   strings.TrimSpace(r.URL.Query().Get("repo")),
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
	}
	p.render(w, http.StatusOK, "runs", map[string]any{
		"User":   p.auth.user,
		"Active": "runs",
		"Runs":   p.runJSONList(filter.apply(runs)),
		"Repos":  p.repoNames(),
		"Statuses": []string{
			runlog.StatusRunning, runlog.StatusDone, runlog.StatusFailed,
			runlog.StatusNeedsHuman, runlog.StatusInterrupted,
		},
		"Filter": filter,
	})
}

func (p *Panel) handleRun(w http.ResponseWriter, r *http.Request) {
	if !p.requirePage(w, r) {
		return
	}
	detail, err := p.runDetail(r.PathValue("id"))
	if errors.Is(err, errRunNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	logTail, _ := p.readLogFile(detail.LogFile)
	p.render(w, http.StatusOK, "run", map[string]any{
		"User":     p.auth.user,
		"Active":   "runs",
		"Detail":   detail,
		"LogTail":  logTail,
		"TaskLog":  p.taskLogText(detail.Issue),
		"Findings": p.findingsTexts(detail.Issue),
	})
}

func (p *Panel) handleWorkflows(w http.ResponseWriter, r *http.Request) {
	if !p.requirePage(w, r) {
		return
	}
	views, problems := p.workflowViews()
	runs, _ := p.loadRuns()
	counts := map[string]int{}
	for _, run := range runs {
		counts[run.Repo+"|"+run.Profile]++
	}
	for index := range views {
		views[index].RunCount = counts[views[index].Repo+"|"+views[index].Profile]
	}
	p.render(w, http.StatusOK, "workflows", map[string]any{
		"User": p.auth.user, "Active": "workflows", "Views": views, "Problems": problems,
	})
}

func (p *Panel) handleWorkflow(w http.ResponseWriter, r *http.Request) {
	if !p.requirePage(w, r) {
		return
	}
	repo := r.PathValue("owner") + "/" + r.PathValue("name")
	profile := r.PathValue("profile")
	view, err := p.workflowView(repo, profile)
	if errors.Is(err, errRunNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	runs, _ := p.loadRuns()
	filter := runFilter{Repo: repo, Profile: profile, Limit: 20}
	filtered := filter.apply(runs)
	for _, run := range runs {
		if run.Repo == repo && run.Profile == profile {
			view.RunCount++
		}
	}
	p.render(w, http.StatusOK, "workflow", map[string]any{
		"User": p.auth.user, "Active": "workflows", "View": view, "SVG": workflowSVG(view.Nodes),
		"Runs": p.runJSONList(filtered), "NodeBars": nodeDurations(filtered, repo, profile),
	})
}

func (p *Panel) apiOverview(w http.ResponseWriter, r *http.Request) {
	if !p.requireAPI(w, r) {
		return
	}
	runs, err := p.loadRuns()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p.overviewData(runs))
}

func (p *Panel) apiRuns(w http.ResponseWriter, r *http.Request) {
	if !p.requireAPI(w, r) {
		return
	}
	runs, err := p.loadRuns()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	filter := runFilter{
		Repo:   strings.TrimSpace(r.URL.Query().Get("repo")),
		Status: strings.TrimSpace(r.URL.Query().Get("status")),
		Limit:  limitParam(r, 100),
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": p.runJSONList(filter.apply(runs))})
}

func (p *Panel) apiRun(w http.ResponseWriter, r *http.Request) {
	if !p.requireAPI(w, r) {
		return
	}
	detail, err := p.runDetail(r.PathValue("id"))
	if errors.Is(err, errRunNotFound) {
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (p *Panel) apiWorkflows(w http.ResponseWriter, r *http.Request) {
	if !p.requireAPI(w, r) {
		return
	}
	views, problems := p.workflowViews()
	writeJSON(w, http.StatusOK, map[string]any{"workflows": views, "problems": problems})
}

func (p *Panel) apiLog(w http.ResponseWriter, r *http.Request) {
	if !p.requireAPI(w, r) {
		return
	}
	runID := strings.TrimSpace(r.URL.Query().Get("run"))
	run, err := p.findRun(runID)
	if errors.Is(err, errRunNotFound) {
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	requested := strings.TrimSpace(r.URL.Query().Get("file"))
	path := run.LogFile
	if requested != "" {
		path, err = p.allowedFile(run, requested)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	text, err := p.readLogFile(path)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "log not readable")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(text))
}

// requirePage redirects an unauthenticated browser to the login form.
func (p *Panel) requirePage(w http.ResponseWriter, r *http.Request) bool {
	if p.auth.Authenticated(r) {
		return true
	}
	http.Redirect(w, r, "/panel/login", http.StatusFound)
	return false
}

func (p *Panel) requireAPI(w http.ResponseWriter, r *http.Request) bool {
	if p.auth.Authenticated(r) {
		return true
	}
	writeJSONError(w, http.StatusUnauthorized, "authentication required")
	return false
}

func (p *Panel) loadRuns() ([]*runlog.Run, error) {
	since := p.now().UTC().AddDate(0, 0, -p.retention)
	return runlog.Load(p.runsDir, since)
}

var errRunNotFound = errors.New("run not found")

func (p *Panel) findRun(id string) (*runlog.Run, error) {
	if id == "" {
		return nil, errRunNotFound
	}
	runs, err := p.loadRuns()
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if run.ID == id {
			return run, nil
		}
	}
	return nil, errRunNotFound
}

func (p *Panel) runDetail(id string) (runDetailJSON, error) {
	run, err := p.findRun(id)
	if err != nil {
		return runDetailJSON{}, err
	}
	detail := runDetailJSON{LogFile: run.LogFile, Steps: make([]stepJSON, 0, len(run.Steps))}
	detail.runJSON = p.runJSON(run)
	maxSeconds := 0.0
	for _, step := range run.Steps {
		if seconds := step.Duration.Seconds(); seconds > maxSeconds {
			maxSeconds = seconds
		}
	}
	for _, step := range run.Steps {
		seconds := step.Duration.Seconds()
		barPercent := 0
		slowest := false
		if maxSeconds > 0 && seconds > 0 {
			barPercent = int(seconds / maxSeconds * 100)
			if barPercent < 4 {
				barPercent = 4
			}
			slowest = seconds == maxSeconds
		}
		detail.Steps = append(detail.Steps, stepJSON{
			Path: step.Path, Node: step.Node, Type: step.Type, Attempt: step.Attempt,
			Started: step.Started, DurationSeconds: seconds,
			BarPercent: barPercent, Slowest: slowest,
			Exit: step.Exit, Output: step.Output,
			Tokens: p.tokenJSON(step.Usage), HasTokens: step.HasUsage,
		})
	}
	return detail, nil
}

// allowedFile accepts only a base name the run itself produced.
func (p *Panel) allowedFile(run *runlog.Run, requested string) (string, error) {
	if requested != filepath.Base(requested) || strings.ContainsAny(requested, `/\`) || strings.Contains(requested, "..") {
		return "", errors.New("file must be a log base name")
	}
	candidates := append([]string{filepath.Base(run.LogFile)}, p.taskLogNames(run.Issue)...)
	candidates = append(candidates, p.findingsNames(run.Issue)...)
	for _, candidate := range candidates {
		if candidate == requested {
			if strings.HasPrefix(candidate, "issue-") && strings.HasSuffix(candidate, ".log") {
				return run.LogFile, nil
			}
			for _, dir := range []string{"task-logs", "findings"} {
				path := filepath.Join(p.logDir, dir, candidate)
				if _, err := os.Stat(path); err == nil {
					return path, nil
				}
			}
		}
	}
	return "", errors.New("file does not belong to this run")
}

func (p *Panel) readLogFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", os.ErrNotExist
	}
	clean := filepath.Clean(path)
	if !strings.HasPrefix(clean, p.logDir+string(os.PathSeparator)) && clean != p.logDir {
		return "", errors.New("log path is outside the log directory")
	}
	file, err := os.Open(clean)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	offset := int64(0)
	if info.Size() > logTailBytes {
		offset = info.Size() - logTailBytes
	}
	if _, err := file.Seek(offset, 0); err != nil {
		return "", err
	}
	data := make([]byte, info.Size()-offset)
	if _, err := file.Read(data); err != nil {
		return "", err
	}
	return string(data), nil
}

func (p *Panel) taskLogNames(issue int) []string {
	matches, err := filepath.Glob(filepath.Join(p.logDir, "task-logs", fmt.Sprintf("*-issue-%d.md", issue)))
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, filepath.Base(match))
	}
	sort.Strings(names)
	return names
}

func (p *Panel) taskLogText(issue int) string {
	names := p.taskLogNames(issue)
	if len(names) == 0 {
		return ""
	}
	text, err := p.readLogFile(filepath.Join(p.logDir, "task-logs", names[len(names)-1]))
	if err != nil {
		return ""
	}
	return text
}

func (p *Panel) findingsNames(issue int) []string {
	matches, err := filepath.Glob(filepath.Join(p.logDir, "findings", fmt.Sprintf("%d-*.md", issue)))
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, filepath.Base(match))
	}
	sort.Strings(names)
	return names
}

func (p *Panel) findingsTexts(issue int) []fileText {
	var texts []fileText
	for _, name := range p.findingsNames(issue) {
		text, err := p.readLogFile(filepath.Join(p.logDir, "findings", name))
		if err != nil {
			continue
		}
		texts = append(texts, fileText{Name: name, Body: text})
	}
	return texts
}

func (p *Panel) overviewData(runs []*runlog.Run) overviewJSON {
	stats := Stats{}
	if p.stats != nil {
		stats = p.stats()
	}
	today := p.now().UTC().Truncate(24 * time.Hour)
	todayTokens := tokenJSON{}
	hasTokens := false
	var failures []runJSON
	for _, run := range runs {
		if run.Status == runlog.StatusFailed && len(failures) < 10 {
			failures = append(failures, p.runJSON(run))
		}
		if run.Started.Before(today) || !run.HasUsage {
			continue
		}
		addToken(&todayTokens, p.tokenJSON(run.Usage))
		hasTokens = true
	}
	limit := 10
	if len(runs) < limit {
		limit = len(runs)
	}
	chartDays := 14
	shares := statusShares(runs)
	totalRuns := 0
	for _, share := range shares {
		totalRuns += share.Count
	}
	return overviewJSON{
		Stats: stats, Live: p.liveRuns(), Recent: p.runJSONList(runs[:limit]),
		Failures: failures, TodayTokens: todayTokens, HasTokens: hasTokens,
		ChartDays: chartDays, TokenChart: tokenChartSVG(dailyTokens(runs, p.now().UTC(), chartDays)),
		StatusShares: shares, StatusTotal: totalRuns,
	}
}

func (p *Panel) liveRuns() []runlog.LiveRun {
	if p.live == nil {
		return nil
	}
	return p.live.Snapshot()
}

func (p *Panel) repoNames() []string {
	names := make([]string, 0, len(p.repos))
	for _, repo := range p.repos {
		names = append(names, repo.Repo)
	}
	sort.Strings(names)
	return names
}

type runFilter struct {
	Repo    string
	Status  string
	Profile string
	Limit   int
}

func (filter runFilter) apply(runs []*runlog.Run) []*runlog.Run {
	result := make([]*runlog.Run, 0, len(runs))
	for _, run := range runs {
		if filter.Repo != "" && run.Repo != filter.Repo {
			continue
		}
		if filter.Profile != "" && run.Profile != filter.Profile {
			continue
		}
		if filter.Status != "" && run.Status != filter.Status {
			continue
		}
		result = append(result, run)
		if filter.Limit > 0 && len(result) >= filter.Limit {
			break
		}
	}
	return result
}

func limitParam(r *http.Request, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	if value > 1000 {
		return 1000
	}
	return value
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func ttlText(auth *Auth) string {
	ttl := auth.SessionTTL()
	if hours := int(ttl.Hours()); hours > 0 && ttl == time.Duration(hours)*time.Hour {
		return fmt.Sprintf("%d 小时", hours)
	}
	return ttl.Round(time.Minute).String()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
