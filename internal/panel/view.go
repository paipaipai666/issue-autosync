package panel

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/effective"
	"github.com/paipaipai666/issue-autosync/internal/runlog"
	"github.com/paipaipai666/issue-autosync/internal/workflow"
)

type tokenJSON struct {
	Input      int     `json:"input"`
	Output     int     `json:"output"`
	CacheRead  int     `json:"cache_read,omitempty"`
	CacheWrite int     `json:"cache_write,omitempty"`
	Total      int     `json:"total"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
}

func (p *Panel) tokenJSON(usage runlog.Usage) tokenJSON {
	return tokenJSON{
		Input: usage.Input, Output: usage.Output,
		CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite,
		Total: usage.Total, CostUSD: usage.CostUSD,
	}
}

func addToken(total *tokenJSON, usage tokenJSON) {
	total.Input += usage.Input
	total.Output += usage.Output
	total.CacheRead += usage.CacheRead
	total.CacheWrite += usage.CacheWrite
	total.Total += usage.Total
	total.CostUSD += usage.CostUSD
}

type liveJSON struct {
	CurrentPath     string    `json:"current_path"`
	StepStarted     time.Time `json:"step_started"`
	StepSeconds     float64   `json:"step_seconds"`
	Steps           int       `json:"steps"`
	StepElapsedText string    `json:"-"`
}

type runJSON struct {
	ID              string    `json:"id"`
	Repo            string    `json:"repo"`
	Issue           int       `json:"issue"`
	Profile         string    `json:"profile"`
	Risk            string    `json:"risk"`
	Branch          string    `json:"branch"`
	Status          string    `json:"status"`
	Pending         string    `json:"pending,omitempty"`
	Started         time.Time `json:"started"`
	Finished        time.Time `json:"finished,omitempty"`
	DurationSeconds float64   `json:"duration_seconds"`
	StepCount       int       `json:"step_count"`
	Tokens          tokenJSON `json:"tokens"`
	HasTokens       bool      `json:"has_tokens"`
	Live            *liveJSON `json:"live,omitempty"`
	IssueURL        string    `json:"issue_url"`
}

type stepJSON struct {
	Path            string    `json:"path"`
	Node            string    `json:"node"`
	Type            string    `json:"type"`
	Attempt         int       `json:"attempt"`
	Started         time.Time `json:"started"`
	DurationSeconds float64   `json:"duration_seconds"`
	Exit            *int      `json:"exit,omitempty"`
	Output          string    `json:"output,omitempty"`
	Tokens          tokenJSON `json:"tokens"`
	HasTokens       bool      `json:"has_tokens"`
}

type runDetailJSON struct {
	runJSON
	Steps   []stepJSON `json:"steps"`
	LogFile string     `json:"log_file"`
}

type workflowView struct {
	Repo     string          `json:"repo"`
	Label    string          `json:"label"`
	Profile  string          `json:"profile"`
	Outcome  string          `json:"outcome"`
	Nodes    []workflow.Node `json:"nodes"`
	RunCount int             `json:"run_count"`
}

type fileText struct {
	Name string
	Body string
}

func (p *Panel) runJSON(run *runlog.Run) runJSON {
	duration := run.Finished.Sub(run.Started).Seconds()
	result := runJSON{
		ID: run.ID, Repo: run.Repo, Issue: run.Issue, Profile: run.Profile,
		Risk: run.Risk, Branch: run.Branch, Status: run.Status, Pending: run.Pending,
		Started: run.Started, Finished: run.Finished, DurationSeconds: duration,
		StepCount: len(run.Steps), Tokens: p.tokenJSON(run.Usage), HasTokens: run.HasUsage,
		IssueURL: fmt.Sprintf("https://github.com/%s/issues/%d", run.Repo, run.Issue),
	}
	if live := p.liveSnapshot(run.ID); live != nil {
		result.Status = runlog.StatusRunning
		elapsed := p.now().Sub(live.StepStarted).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		result.Live = &liveJSON{
			CurrentPath: live.CurrentPath, StepStarted: live.StepStarted,
			StepSeconds: elapsed, Steps: live.Steps,
		}
		result.DurationSeconds = p.now().Sub(run.Started).Seconds()
	}
	return result
}

func (p *Panel) liveSnapshot(id string) *runlog.LiveRun {
	if p.live == nil {
		return nil
	}
	for _, run := range p.live.Snapshot() {
		if run.ID == id {
			live := run
			return &live
		}
	}
	return nil
}

func (p *Panel) runJSONList(runs []*runlog.Run) []runJSON {
	result := make([]runJSON, 0, len(runs))
	for _, run := range runs {
		result = append(result, p.runJSON(run))
	}
	return result
}

func (p *Panel) resolveProfile(name string) (config.ProfileConfig, error) {
	resolver := config.Config{Profiles: p.profiles}
	return resolver.ResolveProfile(name)
}

func (p *Panel) workflowViews() ([]workflowView, []string) {
	views := make([]workflowView, 0)
	var problems []string
	for _, repo := range p.repos {
		for _, route := range repo.Routes {
			profileName := strings.TrimSpace(route.Profile)
			if profileName == "" {
				profileName = "general"
			}
			profile, err := p.resolveProfile(profileName)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s route %q: %v", repo.Repo, route.Label, err))
				continue
			}
			views = append(views, workflowView{
				Repo: repo.Repo, Label: route.Label, Profile: profileName,
				Outcome: string(effective.Outcome(profile)), Nodes: effective.Nodes(profile),
			})
		}
	}
	return views, problems
}

func (p *Panel) workflowView(repo, profile string) (workflowView, error) {
	views, _ := p.workflowViews()
	for _, view := range views {
		if view.Repo == repo && view.Profile == profile {
			return view, nil
		}
	}
	return workflowView{}, errRunNotFound
}

const (
	svgWidth      = 480.0
	svgBoxHeight  = 56.0
	svgGap        = 16.0
	svgLineHeight = 18.0
	svgLoopHead   = 28.0
)

type overviewJSON struct {
	User        string           `json:"-"`
	Stats       Stats            `json:"stats"`
	Live        []runlog.LiveRun `json:"live"`
	Recent      []runJSON        `json:"recent"`
	Failures    []runJSON        `json:"failures"`
	TodayTokens tokenJSON        `json:"today_tokens"`
	HasTokens   bool             `json:"has_tokens"`
}

// workflowSVG draws the node list as a layered graph: a loop becomes an
// enclosing box with a return edge, everything else is a card in order.
func workflowSVG(nodes []workflow.Node) template.HTML {
	height := svgNodesHeight(nodes) + 20
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="workflow" viewBox="0 0 %.0f %.0f" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="workflow nodes">`, svgWidth, height)
	b.WriteString(`<defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto"><path d="M 0 0 L 10 5 L 0 10 z" fill="#5b6b7c"/></marker></defs>`)
	y := 10.0
	svgNodes(&b, nodes, 10, svgWidth-20, &y)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func svgNodesHeight(nodes []workflow.Node) float64 {
	height := 0.0
	for _, node := range nodes {
		if node.Type == workflow.NodeLoop {
			height += svgLoopHead + svgNodesHeight(node.Nodes) + 16
		} else {
			height += svgBoxHeight + svgGap
		}
	}
	return height
}

func svgNodes(b *strings.Builder, nodes []workflow.Node, x, width float64, y *float64) {
	for _, node := range nodes {
		if node.Type == workflow.NodeLoop {
			start := *y
			body := svgNodesHeight(node.Nodes)
			total := svgLoopHead + body + 16
			fmt.Fprintf(b, `<rect class="loop" x="%.0f" y="%.0f" width="%.0f" height="%.0f" rx="10"/>`, x, start, width, total)
			svgText(b, x+12, start+19, "loop-title", fmt.Sprintf("loop · MAX %d · until %s", node.Max, node.Until))
			childY := start + svgLoopHead
			childTop := childY
			svgNodes(b, node.Nodes, x+16, width-32, &childY)
			childBottom := childY - svgGap
			fmt.Fprintf(b, `<polyline class="edge" marker-end="url(#arrow)" points="%.0f,%.0f %.0f,%.0f %.0f,%.0f"/>`,
				x+width-16, childBottom, x+width-7, childBottom, x+width-7, childTop)
			*y = start + total + svgGap
			continue
		}
		svgNode(b, node, x, width, *y)
		*y += svgBoxHeight + svgGap
	}
}

func svgNode(b *strings.Builder, node workflow.Node, x, width, y float64) {
	kind := template.HTMLEscapeString(string(node.Type))
	fmt.Fprintf(b, `<g><rect class="node node-%s" x="%.0f" y="%.0f" width="%.0f" height="%.0f" rx="8"/>`, kind, x, y, width, svgBoxHeight)
	svgText(b, x+12, y+21, "node-title", node.ID+" · "+string(node.Type))
	meta := nodeMeta(node)
	if meta != "" {
		svgText(b, x+12, y+39, "node-meta", meta)
	}
	b.WriteString(`</g>`)
}

func nodeMeta(node workflow.Node) string {
	var parts []string
	if node.When != "" && node.When != workflow.GuardAlways {
		parts = append(parts, "when: "+string(node.When))
	}
	if len(node.Run) > 0 {
		parts = append(parts, truncateRunes(strings.Join(node.Run, " && "), 52))
	}
	if node.Focus != "" {
		parts = append(parts, "focus: "+node.Focus)
	}
	if node.Question != "" {
		parts = append(parts, "「"+truncateRunes(node.Question, 40)+"」")
	}
	if node.Session != "" {
		parts = append(parts, "session: "+node.Session)
	}
	if node.Preset != "" {
		parts = append(parts, "preset: "+string(node.Preset))
	}
	return strings.Join(parts, " · ")
}

func svgText(b *strings.Builder, x, y float64, class, text string) {
	fmt.Fprintf(b, `<text class="%s" x="%.0f" y="%.0f">%s</text>`, class, x, y, template.HTMLEscapeString(text))
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

type templateSet struct {
	tmpl *template.Template
}

func parseTemplates() *templateSet {
	funcs := template.FuncMap{
		"dur": func(seconds float64) string {
			if seconds <= 0 {
				return "—"
			}
			return time.Duration(seconds * float64(time.Second)).Round(time.Second).String()
		},
		"ts": func(value time.Time) string {
			if value.IsZero() {
				return "—"
			}
			return value.UTC().Format("2006-01-02 15:04:05")
		},
		"seconds": func(value time.Duration) string {
			return value.Round(time.Second).String()
		},
	}
	return &templateSet{tmpl: template.Must(template.New("panel").Funcs(funcs).Parse(panelTemplates))}
}

func (p *Panel) render(w http.ResponseWriter, status int, name string, data any) {
	var buffer bytes.Buffer
	if err := p.tmpl.tmpl.ExecuteTemplate(&buffer, name, data); err != nil {
		http.Error(w, "render panel: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buffer.WriteTo(w)
}

const panelTemplates = `{{define "head"}}<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>issue-autosync panel</title>
<style>
:root{--bg:#0f1419;--panel:#161d26;--line:#263140;--text:#d8e0e9;--muted:#8b9aab;--ok:#3ecf8e;--bad:#f2637e;--warn:#e8b64c;--link:#7ab8ff}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:14px/1.5 ui-sans-serif,system-ui,"Segoe UI",sans-serif}
header.bar{display:flex;gap:18px;align-items:center;padding:10px 18px;border-bottom:1px solid var(--line);background:var(--panel)}
header.bar .brand{font-weight:600}
header.bar nav{display:flex;gap:14px}
header.bar form{margin-left:auto}
a{color:var(--link);text-decoration:none}
a:hover{text-decoration:underline}
main{padding:18px;max-width:1200px}
h1{font-size:20px;margin:0 0 14px}h2{font-size:15px;margin:22px 0 8px;color:var(--muted)}
.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:12px}
.card{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:12px}
.card .k{color:var(--muted);font-size:12px}.card .v{font-size:22px;font-weight:600;margin-top:4px}
table{width:100%;border-collapse:collapse;background:var(--panel);border:1px solid var(--line);border-radius:10px;overflow:hidden}
th,td{text-align:left;padding:8px 10px;border-bottom:1px solid var(--line);font-size:13px;vertical-align:top}
th{color:var(--muted);font-weight:500;background:#1b2430}
tr:last-child td{border-bottom:0}
.st-done{color:var(--ok)}.st-failed{color:var(--bad)}.st-interrupted{color:var(--warn)}.st-running{color:var(--link)}.st-needs-human{color:var(--warn)}
pre{background:#0b1015;border:1px solid var(--line);border-radius:10px;padding:12px;overflow:auto;max-height:520px;font-size:12px}
button{background:#22303f;color:var(--text);border:1px solid var(--line);border-radius:8px;padding:6px 12px;cursor:pointer}
input,select{background:#0b1015;color:var(--text);border:1px solid var(--line);border-radius:8px;padding:6px 8px}
.muted{color:var(--muted)}
form.inline{display:flex;gap:8px;align-items:end;margin:0 0 12px}
form.inline label{display:flex;flex-direction:column;gap:4px;color:var(--muted);font-size:12px}
.login{max-width:340px;margin:12vh auto;background:var(--panel);border:1px solid var(--line);border-radius:12px;padding:22px}
.login h1{font-size:18px}.login label{display:block;margin:12px 0 4px;color:var(--muted);font-size:12px}
.login input{width:100%}.login .err{color:var(--bad);margin-top:10px;font-size:13px}
svg.workflow{background:var(--panel);border:1px solid var(--line);border-radius:10px;width:100%;height:auto}
svg.workflow .node{fill:#1b2430;stroke:#33414f}
svg.workflow .node-agent{stroke:#4c8dd8}svg.workflow .node-run{stroke:#3ecf8e}svg.workflow .node-approval{stroke:#e8b64c}svg.workflow .loop{fill:#121923;stroke:#3b4a5b;stroke-dasharray:5 4}
svg.workflow text{fill:var(--text);font-family:ui-monospace,SFMono-Regular,monospace}
svg.workflow .node-title{font-size:12px;font-weight:600}
svg.workflow .node-meta{font-size:10.5px;fill:#8b9aab}
svg.workflow .loop-title{font-size:11px;fill:#8b9aab}
svg.workflow .edge{fill:none;stroke:#5b6b7c;stroke-width:1.4}
</style></head>
<body><header class="bar"><span class="brand">issue-autosync</span>
<nav><a href="/panel/">概览</a><a href="/panel/runs">Runs</a><a href="/panel/workflows">工作流</a></nav>
<form method="post" action="/panel/logout"><button type="submit">退出（{{.User}}）</button></form></header><main>{{end}}
{{define "foot"}}</main></body></html>{{end}}

{{define "runtable"}}<table><thead><tr><th>Repo</th><th>Issue</th><th>Profile</th><th>状态</th><th>步数</th><th>耗时</th><th>Token</th><th>开始</th></tr></thead><tbody>
{{range .}}<tr><td>{{.Repo}}</td><td><a href="{{.IssueURL}}">#{{.Issue}}</a></td><td>{{.Profile}}</td><td class="st-{{.Status}}">{{.Status}}</td><td>{{.StepCount}}</td><td>{{dur .DurationSeconds}}</td><td>{{if .HasTokens}}{{.Tokens.Total}}{{else}}—{{end}}</td><td><a href="/panel/runs/{{.ID}}">{{ts .Started}}</a></td></tr>{{end}}
</tbody></table>{{end}}

{{define "login"}}<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>issue-autosync · 登录</title>
<style>
body{margin:0;background:#0f1419;color:#d8e0e9;font:14px/1.5 ui-sans-serif,system-ui,"Segoe UI",sans-serif}
.login{max-width:340px;margin:12vh auto;background:#161d26;border:1px solid #263140;border-radius:12px;padding:22px}
h1{font-size:18px;margin:0}
label{display:block;margin:12px 0 4px;color:#8b9aab;font-size:12px}
input{width:100%;background:#0b1015;color:#d8e0e9;border:1px solid #263140;border-radius:8px;padding:8px}
button{margin-top:16px;width:100%;background:#22303f;color:#d8e0e9;border:1px solid #263140;border-radius:8px;padding:8px;cursor:pointer}
.err{color:#f2637e;margin-top:10px;font-size:13px}
</style></head><body>
<form class="login" method="post" action="/panel/login">
<h1>issue-autosync 面板</h1>
<label for="user">用户名</label><input id="user" name="user" autocomplete="username" required>
<label for="password">密码</label><input id="password" name="password" type="password" autocomplete="current-password" required>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
<button type="submit">登录</button>
</form></body></html>{{end}}

{{define "overview"}}{{template "head" .}}
<h1>概览</h1>
<section class="cards">
<div class="card"><div class="k">队列深度</div><div class="v">{{.Stats.QueueDepth}}</div></div>
<div class="card"><div class="k">活跃 Worker</div><div class="v">{{.Stats.ActiveWorkers}} / {{.Stats.MaxConcurrency}}</div></div>
<div class="card"><div class="k">运行时长</div><div class="v">{{seconds .Stats.Uptime}}</div></div>
<div class="card"><div class="k">今日 Token</div><div class="v">{{if .HasTokens}}{{.TodayTokens.Total}}{{else}}—{{end}}</div></div>
</section>
<h2>正在运行</h2>
{{if .Live}}<table><thead><tr><th>Repo</th><th>Issue</th><th>Profile</th><th>当前 Step</th><th>步数</th><th>已耗时</th></tr></thead><tbody>
{{range .Live}}<tr><td>{{.Repo}}</td><td>#{{.Issue}}</td><td>{{.Profile}}</td><td>{{.CurrentPath}}</td><td>{{.Steps}}</td><td>{{ts .Started}}</td></tr>{{end}}
</tbody></table>{{else}}<p class="muted">当前没有在跑的 Run。</p>{{end}}
<h2>最近 Runs</h2>
{{if .Recent}}{{template "runtable" .Recent}}{{else}}<p class="muted">还没有运行记录。</p>{{end}}
<h2>最近失败</h2>
{{if .Failures}}{{template "runtable" .Failures}}{{else}}<p class="muted">没有失败记录。</p>{{end}}
<script>setTimeout(function(){location.reload()},3000)</script>
{{template "foot" .}}{{end}}

{{define "runs"}}{{template "head" .}}
<h1>Runs</h1>
<form class="inline" method="get" action="/panel/runs">
<label>Repo<select name="repo"><option value="">全部</option>{{range .Repos}}<option value="{{.}}" {{if eq . $.Filter.Repo}}selected{{end}}>{{.}}</option>{{end}}</select></label>
<label>状态<select name="status"><option value="">全部</option>{{range .Statuses}}<option value="{{.}}" {{if eq . $.Filter.Status}}selected{{end}}>{{.}}</option>{{end}}</select></label>
<button type="submit">筛选</button>
</form>
{{if .Runs}}{{template "runtable" .Runs}}{{else}}<p class="muted">没有匹配的 Run。</p>{{end}}
{{template "foot" .}}{{end}}

{{define "run"}}{{template "head" .}}
<h1>Run {{.Detail.ID}}</h1>
<section class="cards">
<div class="card"><div class="k">Repo / Issue</div><div class="v"><a href="{{.Detail.IssueURL}}">{{.Detail.Repo}} #{{.Detail.Issue}}</a></div></div>
<div class="card"><div class="k">Profile</div><div class="v">{{.Detail.Profile}}</div></div>
<div class="card"><div class="k">状态</div><div class="v st-{{.Detail.Status}}">{{.Detail.Status}}</div></div>
<div class="card"><div class="k">耗时</div><div class="v">{{dur .Detail.DurationSeconds}}</div></div>
<div class="card"><div class="k">Token</div><div class="v">{{if .Detail.HasTokens}}{{.Detail.Tokens.Total}}{{else}}—{{end}}</div></div>
<div class="card"><div class="k">Branch</div><div class="v">{{.Detail.Branch}}</div></div>
</section>
{{if .Detail.Pending}}<p class="muted">Paused at: <code>{{.Detail.Pending}}</code></p>{{end}}
<h2>Steps</h2>
{{if .Detail.Steps}}<table><thead><tr><th>Path</th><th>类型</th><th>Attempt</th><th>耗时</th><th>Exit</th><th>Token</th><th>输出尾段</th></tr></thead><tbody>
{{range .Detail.Steps}}<tr><td>{{.Path}}</td><td>{{.Type}}</td><td>{{.Attempt}}</td><td>{{dur .DurationSeconds}}</td><td>{{if .Exit}}{{.Exit}}{{else}}—{{end}}</td><td>{{if .HasTokens}}{{.Tokens.Total}}{{else}}—{{end}}</td><td><pre>{{.Output}}</pre></td></tr>{{end}}
</tbody></table>{{else}}<p class="muted">没有 Step 记录。</p>{{end}}
<h2>Run log</h2>
<pre>{{.LogTail}}</pre>
{{if .TaskLog}}<h2>Task log</h2><pre>{{.TaskLog}}</pre>{{end}}
{{if .Findings}}{{range .Findings}}<h2>Findings · {{.Name}}</h2><pre>{{.Body}}</pre>{{end}}{{end}}
{{template "foot" .}}{{end}}

{{define "workflows"}}{{template "head" .}}
<h1>工作流</h1>
{{if .Problems}}<ul class="muted">{{range .Problems}}<li>{{.}}</li>{{end}}</ul>{{end}}
<table><thead><tr><th>Repo</th><th>Route label</th><th>Profile</th><th>Outcome</th><th>节点</th><th>Runs</th></tr></thead><tbody>
{{range .Views}}<tr><td>{{.Repo}}</td><td>{{.Label}}</td><td><a href="/panel/workflows/{{.Repo}}/{{.Profile}}">{{.Profile}}</a></td><td>{{.Outcome}}</td><td>{{len .Nodes}}</td><td>{{.RunCount}}</td></tr>{{end}}
</tbody></table>
{{template "foot" .}}{{end}}

{{define "workflow"}}{{template "head" .}}
<h1>{{.View.Repo}} · {{.View.Profile}}</h1>
<p class="muted">Route label <code>{{.View.Label}}</code> · outcome <code>{{.View.Outcome}}</code> · 仓库内 override 在运行时生效，实际命令见 Run 详情。</p>
{{.SVG}}
<h2>最近 Runs</h2>
{{if .Runs}}{{template "runtable" .Runs}}{{else}}<p class="muted">这个 workflow 还没有运行记录。</p>{{end}}
{{template "foot" .}}{{end}}`
