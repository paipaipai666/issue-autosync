package panel

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"path/filepath"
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
	BarPercent      int       `json:"-"`
	Slowest         bool      `json:"-"`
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

type overviewJSON struct {
	User         string           `json:"-"`
	Active       string           `json:"-"`
	Stats        Stats            `json:"stats"`
	Live         []runlog.LiveRun `json:"live"`
	Recent       []runJSON        `json:"recent"`
	Failures     []runJSON        `json:"failures"`
	TodayTokens  tokenJSON        `json:"today_tokens"`
	HasTokens    bool             `json:"has_tokens"`
	ChartDays    int              `json:"-"`
	TokenChart   template.HTML    `json:"-"`
	StatusShares []statusShare    `json:"-"`
	StatusTotal  int              `json:"-"`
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
	svgWidth     = 760.0
	svgBoxHeight = 62.0
	svgGap       = 22.0
	svgLoopHead  = 40.0
	svgLoopPad   = 16.0
	svgRailX     = 22.0
)

// workflowSVG draws the workflow as the product's own shape: one column of
// nodes joined by a rail, with each loop as an enclosing frame and a return
// edge. Color is limited to a kind dot per node.
func workflowSVG(nodes []workflow.Node) template.HTML {
	height := svgNodesHeight(nodes) + 8
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="flow" viewBox="0 0 %.0f %.0f" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="工作流节点">`, svgWidth, height)
	b.WriteString(`<defs><marker id="flow-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5" markerHeight="5" orient="auto"><path d="M0 0L10 5L0 10z" fill="#5b6270"/></marker></defs>`)
	y := 4.0
	svgNodes(&b, nodes, 8, svgWidth-16, &y)
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func svgNodesHeight(nodes []workflow.Node) float64 {
	height := 0.0
	for _, node := range nodes {
		if node.Type == workflow.NodeLoop {
			height += svgLoopHead + svgNodesHeight(node.Nodes) + svgLoopPad
		} else {
			height += svgBoxHeight + svgGap
		}
	}
	return height
}

func svgNodes(b *strings.Builder, nodes []workflow.Node, x, width float64, y *float64) {
	for index, node := range nodes {
		if node.Type == workflow.NodeLoop {
			start := *y
			body := svgNodesHeight(node.Nodes)
			total := svgLoopHead + body + svgLoopPad
			fmt.Fprintf(b, `<rect class="loop" x="%.0f" y="%.0f" width="%.0f" height="%.0f" rx="12"/>`, x, start, width, total)
			label := fmt.Sprintf("循环 · 最多 %d 次 · 直到 %s", node.Max, node.Until)
			svgText(b, x+16, start+23, "loop-title", label)
			childY := start + svgLoopHead
			childTop := childY
			svgNodes(b, node.Nodes, x+20, width-40, &childY)
			childBottom := childY - svgGap
			fmt.Fprintf(b, `<polyline class="edge" marker-end="url(#flow-arrow)" points="%.0f,%.0f %.0f,%.0f %.0f,%.0f"/>`,
				x+width-18, childBottom, x+width-8, childBottom, x+width-8, childTop)
			if index < len(nodes)-1 {
				svgConnector(b, x, start+total+svgGap)
			}
			*y = start + total + svgGap
			continue
		}
		svgNode(b, node, x, width, *y)
		if index < len(nodes)-1 {
			svgConnector(b, x, *y+svgBoxHeight+svgGap)
		}
		*y += svgBoxHeight + svgGap
	}
}

func svgConnector(b *strings.Builder, x, y float64) {
	fmt.Fprintf(b, `<line class="edge" x1="%.0f" y1="%.0f" x2="%.0f" y2="%.0f"/>`, x+svgRailX, y-svgGap, x+svgRailX, y+2)
}

func svgNode(b *strings.Builder, node workflow.Node, x, width, y float64) {
	fmt.Fprintf(b, `<g><rect class="node" x="%.0f" y="%.0f" width="%.0f" height="%.0f" rx="10"/>`, x, y, width, svgBoxHeight)
	fmt.Fprintf(b, `<circle class="kind kind-%s" cx="%.0f" cy="%.0f" r="3.2"/>`, template.HTMLEscapeString(string(node.Type)), x+svgRailX, y+24)
	svgText(b, x+36, y+28, "node-title", node.ID)
	svgText(b, x+width-14, y+27, "node-kind", string(node.Type))
	if meta := nodeMeta(node); meta != "" {
		svgText(b, x+36, y+47, "node-meta", meta)
	}
	b.WriteString(`</g>`)
}

func nodeMeta(node workflow.Node) string {
	var parts []string
	if len(node.Run) > 0 {
		parts = append(parts, truncateRunes(strings.Join(node.Run, " && "), 56))
	}
	if node.When != "" && node.When != workflow.GuardAlways {
		parts = append(parts, "when "+string(node.When))
	}
	if node.Focus != "" {
		parts = append(parts, "focus "+node.Focus)
	}
	if node.Question != "" {
		parts = append(parts, "「"+truncateRunes(node.Question, 40)+"」")
	}
	if node.Session != "" {
		parts = append(parts, "session "+node.Session)
	}
	if node.Preset != "" {
		parts = append(parts, "preset "+string(node.Preset))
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
			d := time.Duration(seconds * float64(time.Second)).Round(time.Second)
			hours := int(d.Hours())
			minutes := int(d.Minutes()) % 60
			secs := int(d.Seconds()) % 60
			switch {
			case hours > 0:
				return fmt.Sprintf("%dh %02dm", hours, minutes)
			case minutes > 0:
				return fmt.Sprintf("%dm %02ds", minutes, secs)
			default:
				return fmt.Sprintf("%ds", secs)
			}
		},
		"ts": func(value time.Time) string {
			if value.IsZero() {
				return "—"
			}
			return value.UTC().Format("2006-01-02 15:04")
		},
		"seconds": func(value time.Duration) string {
			return value.Round(time.Second).String()
		},
		"num": groupThousands,
		"base": func(path string) string {
			if strings.TrimSpace(path) == "" {
				return ""
			}
			return filepath.Base(path)
		},
		"statusLabel": func(status string) string {
			switch status {
			case runlog.StatusDone:
				return "完成"
			case runlog.StatusFailed:
				return "失败"
			case runlog.StatusNeedsHuman:
				return "待人工"
			case runlog.StatusInterrupted:
				return "中断"
			case runlog.StatusRunning:
				return "运行中"
			}
			return status
		},
		"exitClass": func(exit *int) string {
			if exit == nil {
				return "muted"
			}
			if *exit == 0 {
				return "done"
			}
			return "failed"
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

const panelTemplates = `{{define "styles"}}
:root{
--bg:#0b0d14;--side:#07080d;--card:#10131a;--raised:#161a23;--hover:#12161f;--field:#090b10;
--line:rgba(238,240,245,.075);--line2:rgba(238,240,245,.15);
--text:#eef0f5;--text2:#a3a9b8;--muted:#7a8296;
--accent:#e0a04a;--ok:#4cc38a;--bad:#e5484d;
--sans:"Inter","SF Pro Text","Segoe UI Variable Text",system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;
--mono:"JetBrains Mono","Geist Mono",ui-monospace,"Cascadia Mono",Consolas,monospace;
--ease:cubic-bezier(.22,1,.36,1);
--dur-fast:120ms;--dur:180ms;--dur-enter:320ms;
}
*{box-sizing:border-box;scrollbar-width:thin;scrollbar-color:#2a303c transparent}
html{-webkit-text-size-adjust:100%}
body{margin:0;background:var(--bg);color:var(--text);font:400 14px/1.5 var(--sans);-webkit-font-smoothing:antialiased;text-rendering:optimizeLegibility}
a{color:var(--text);text-decoration:none;border-bottom:1px solid transparent;transition:border-color var(--dur-fast) var(--ease),color var(--dur-fast) var(--ease)}
a:hover{border-bottom-color:var(--line2)}
a:focus-visible,button:focus-visible,select:focus-visible,input:focus-visible,summary:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.mono{font-family:var(--mono);font-variant-numeric:tabular-nums}

.app{display:grid;grid-template-columns:240px minmax(0,1fr);min-height:100vh}
.side{position:sticky;top:0;height:100vh;background:var(--side);border-right:1px solid var(--line);padding:24px 16px;display:flex;flex-direction:column}
.brand{display:flex;align-items:center;gap:10px;padding:0 8px 24px;font:500 15px/1 var(--mono);letter-spacing:-.01em;border-bottom:0}
.brand .mark{width:18px;height:18px;border:1px solid var(--line2);border-radius:5px;position:relative;flex:none}
.brand .mark::after{content:"";position:absolute;right:3px;bottom:3px;width:5px;height:5px;border-radius:50%;background:var(--accent)}
.side nav{display:flex;flex-direction:column;gap:2px;margin-top:20px}
.side nav a{display:flex;align-items:center;gap:10px;height:36px;padding:0 10px;border-radius:8px;color:var(--text2);font-size:14px;border-bottom:0;transition:background-color 140ms var(--ease),color 140ms var(--ease)}
.side nav a svg{width:16px;height:16px;flex:none;fill:none;stroke:currentColor;stroke-width:1.5;stroke-linecap:round;stroke-linejoin:round;color:var(--muted)}
.side nav a:hover{background:rgba(238,240,245,.04);color:var(--text)}
.side nav a.active{background:var(--raised);color:var(--text);box-shadow:inset 0 1px 0 rgba(255,255,255,.06)}
.side nav a.active svg{color:var(--text2)}
.side-foot{margin-top:auto;display:flex;align-items:center;gap:8px;padding:0 10px;font:400 12px/1 var(--mono);color:var(--muted)}
.side-foot form{margin-left:auto}
.linkbtn{background:none;border:0;padding:0;color:var(--muted);font:400 12px/1 var(--mono);cursor:pointer}
.linkbtn:hover{color:var(--text)}

main{padding:32px;max-width:1320px;width:100%}
.page-head{display:flex;align-items:flex-end;justify-content:space-between;gap:24px;margin-bottom:28px}
.eyebrow{font:400 12px/1.4 var(--mono);color:var(--muted);margin:0 0 8px}
h1{margin:0;font-size:24px;line-height:1.2;font-weight:500;letter-spacing:-.01em}
h1 .id{font:400 20px/1.2 var(--mono);color:var(--text)}
.sub{margin:6px 0 0;font-size:13px;color:var(--text2)}
h2{margin:40px 0 12px;font-size:13px;font-weight:500;color:var(--text2);display:flex;align-items:center;justify-content:space-between;gap:16px}
h2 .count{font:400 12px/1 var(--mono);color:var(--muted)}

.figures{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));border:1px solid var(--line);border-radius:12px;background:var(--card);overflow:hidden}
.fig{padding:20px;border-right:1px solid var(--line)}
.fig:last-child{border-right:0}
.fig .k{display:block;font-size:12px;color:var(--muted)}
.fig .v{display:block;margin-top:8px;font:500 28px/1 var(--mono);font-variant-numeric:tabular-nums;letter-spacing:-.02em}
.fig .v-sub{font:400 13px/1 var(--mono);color:var(--muted);margin-left:4px}

.table-wrap{overflow-x:auto;border-top:1px solid var(--line)}
table{width:100%;border-collapse:separate;border-spacing:0;font-size:13px}
thead th{position:sticky;top:0;z-index:2;text-align:left;font-weight:400;font-size:12px;color:var(--muted);padding:10px 12px 9px;border-bottom:1px solid var(--line);background:var(--bg);white-space:nowrap}
tbody td{padding:11px 12px;border-bottom:1px solid var(--line);vertical-align:middle;white-space:nowrap}
tbody tr:last-child td{border-bottom:0}
tbody tr{transition:background-color var(--dur-fast) var(--ease)}
tbody tr:hover{background:var(--hover)}
th.num,td.num{text-align:right;font-family:var(--mono);font-variant-numeric:tabular-nums}
td.num{color:var(--text2)}
.empty-row td{color:var(--muted);padding:20px 12px}

.status{display:inline-flex;align-items:center;gap:8px;font-size:13px}
.cell-status .status{color:var(--text2)}
.dot{width:6px;height:6px;border-radius:50%;background:var(--muted);flex:none;display:inline-block}
.status.st-done,.st-done{color:var(--ok)}
.status.st-failed,.st-failed{color:var(--bad)}
.status.st-needs-human,.st-needs-human{color:var(--accent)}
.status.st-interrupted,.st-interrupted{color:var(--muted)}
.status.st-running,.st-running{color:var(--accent)}
.status.st-done .dot,.dot.st-done{background:var(--ok)}
.status.st-failed .dot,.dot.st-failed{background:var(--bad)}
.status.st-needs-human .dot,.dot.st-needs-human,.dot.st-running,.dot.st-running-inline{background:var(--accent)}
.status.st-interrupted .dot,.dot.st-interrupted{background:var(--muted)}
.status.st-running .dot{background:var(--accent);animation:breathe 2.4s var(--ease) infinite}
.cell-status .status,.cell-status .status.st-done,.cell-status .status.st-failed,.cell-status .status.st-needs-human,.cell-status .status.st-interrupted{color:var(--text2)}
.dot.st-muted{background:var(--muted)}

.chips{display:flex;flex-wrap:wrap;gap:8px;margin-top:12px}
.chip{display:inline-flex;align-items:center;gap:6px;height:26px;padding:0 10px;border:1px solid var(--line);border-radius:6px;background:var(--card);font:400 12px/1 var(--mono);color:var(--text2)}
.chip.status{border-color:transparent;background:transparent;padding-left:0}
.chip a{color:inherit}

.filters{display:flex;flex-wrap:wrap;align-items:flex-end;gap:12px;margin:0 0 16px}
.filters label{display:flex;flex-direction:column;gap:6px;font-size:12px;color:var(--muted)}
select,input{height:34px;background:var(--field);color:var(--text);border:1px solid var(--line);border-radius:8px;padding:0 10px;font:400 13px/1 var(--sans);transition:border-color 140ms var(--ease)}
select:hover,input:hover{border-color:var(--line2)}
.btn{height:34px;padding:0 16px;border-radius:8px;border:1px solid var(--line2);background:var(--raised);color:var(--text);font:500 13px/1 var(--sans);cursor:pointer;transition:background-color 140ms var(--ease),border-color 140ms var(--ease)}
.btn:hover{background:#20252f}
.btn:active{transform:scale(.98)}

.steps{border-top:1px solid var(--line)}
.step{display:grid;grid-template-columns:24px minmax(0,1fr) auto;gap:16px;padding:16px 0;border-bottom:1px solid var(--line)}
.step:last-child{border-bottom:0}
.rail{position:relative;display:flex;justify-content:center;padding-top:6px}
.rail::before{content:"";position:absolute;top:14px;bottom:-18px;width:1px;background:var(--line2)}
.step:last-child .rail::before{display:none}
.rail .dot{margin-top:4px}
.step-head{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.step-path{font:400 13px/1.4 var(--mono)}
.kind{font:400 11px/1 var(--mono);color:var(--muted)}
.step-meta{margin-top:6px;font:400 12px/1.4 var(--mono);color:var(--muted)}
.step-bar{height:3px;max-width:240px;margin-top:8px;background:var(--raised);border-radius:2px;overflow:hidden}
.step-bar span{display:block;height:100%;background:#3a4353;border-radius:2px}
.step-bar.slowest span{background:var(--accent)}
details{display:inline-block}
summary{cursor:pointer;color:var(--text2);font-size:12px;border-bottom:1px dashed var(--line2)}
summary:hover{color:var(--text)}
details pre{margin:10px 0 0}
pre{margin:0;background:var(--field);border:1px solid var(--line);border-radius:10px;padding:16px;overflow:auto;max-height:460px;font:400 12px/1.6 var(--mono);color:var(--text2);tab-size:2}
.log{max-height:560px}
.fold{display:block;border-top:1px solid var(--line);padding:12px 0}
.fold summary{font-size:13px;border-bottom:0}
.empty{color:var(--muted);font-size:13px;padding:16px 0}

.graph{border:1px solid var(--line);border-radius:14px;background:#0d1017;padding:24px}
.flow{display:block;width:100%;height:auto}
.flow text{font-family:var(--mono)}
.flow .node{fill:#12151d;stroke:var(--line2);stroke-width:1;transition:stroke var(--dur-fast) var(--ease),fill var(--dur-fast) var(--ease)}
.flow g:hover .node{fill:#151925;stroke:var(--line2)}
.flow .node-title{fill:var(--text);font-size:13px}
.flow .node-kind{fill:var(--muted);font-size:11px;text-anchor:end}
.flow .node-meta{fill:#8b93a3;font-size:11px}
.flow .kind{fill:var(--muted)}
.flow .kind-agent{fill:var(--text2)}
.flow .kind-run{fill:var(--ok)}
.flow .kind-approval{fill:var(--accent)}
.flow .loop{fill:rgba(238,240,245,.018);stroke:var(--line2);stroke-dasharray:5 4}
.flow .loop-title{fill:var(--muted);font-size:11px}
.flow .edge{stroke:#5b6270;stroke-width:1}
.flow .edge-dot{fill:#5b6270}

.health{display:flex;align-items:center;gap:8px;font:400 12px/1 var(--mono);color:var(--muted)}

.charts{display:grid;grid-template-columns:minmax(0,2fr) minmax(240px,1fr);gap:24px;align-items:start;margin-top:24px}
.panel{border:1px solid var(--line);border-radius:12px;background:var(--card);padding:20px;min-width:0}
.panel-head{display:flex;align-items:baseline;justify-content:space-between;gap:12px;margin-bottom:12px}
.panel-title{font-size:13px;color:var(--text2)}
.panel-meta{font:400 12px/1 var(--mono);color:var(--muted)}
.chart{display:block;width:100%;height:auto}
.chart .grid{stroke:var(--line);stroke-width:1}
.chart .axis{stroke:var(--line2);stroke-width:1}
.chart .bar{fill:#2b3341;transition:fill var(--dur-fast) var(--ease)}
.chart .bar:hover{fill:#39424f}
.chart .bar.today{fill:var(--accent)}
.chart .bar.today:hover{fill:#eab55f}
.chart text{fill:var(--muted);font:400 10px var(--mono)}
.chart .today-value{fill:var(--text);font:500 10px var(--mono)}
.share-bar{display:flex;height:8px;border-radius:4px;overflow:hidden;background:var(--raised);margin:4px 0 16px}
.share-bar .seg{display:block;height:100%}
.share-bar .seg.st-done{background:var(--ok)}
.share-bar .seg.st-failed{background:var(--bad)}
.share-bar .seg.st-needs-human{background:var(--accent)}
.share-bar .seg.st-interrupted{background:#4a5261}
.share-list{display:flex;flex-direction:column;gap:10px}
.share-row{display:grid;grid-template-columns:12px 1fr auto auto;gap:10px;align-items:center;font-size:13px}
.share-row .count{font:400 12px/1 var(--mono);color:var(--text2);text-align:right;min-width:28px}
.share-row .pct{font:400 12px/1 var(--mono);color:var(--muted);text-align:right;min-width:38px}
.share-row .dot.st-done{background:var(--ok)}
.share-row .dot.st-failed{background:var(--bad)}
.share-row .dot.st-needs-human{background:var(--accent)}
.share-row .dot.st-interrupted{background:#4a5261}
.bars{display:flex;flex-direction:column;gap:12px}
.bar-row{display:grid;grid-template-columns:minmax(96px,180px) minmax(0,1fr) auto;gap:12px;align-items:center;font-size:13px}
.bar-row .label{font:400 12px/1.4 var(--mono);color:var(--text2);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.bar-track{height:6px;background:var(--raised);border-radius:3px;overflow:hidden}
.bar-fill{display:block;height:100%;background:#3a4353;border-radius:3px}
.bar-row.slowest .bar-fill{background:var(--accent)}
.bar-row .value{font:400 12px/1 var(--mono);color:var(--text2);white-space:nowrap}

.auth{min-height:100vh;display:grid;place-items:center;padding:32px}
.auth-card{width:100%;max-width:360px}
.auth .brand{padding:0 0 28px;border-bottom:1px solid var(--line);margin-bottom:28px;font-size:16px}
.auth h1{font-size:20px}
.auth p{margin:6px 0 0;font-size:13px;color:var(--text2)}
.auth form{margin-top:24px}
.auth label{display:block;font-size:12px;color:var(--muted);margin:16px 0 6px}
.auth input{width:100%;height:40px}
.auth .btn{width:100%;height:40px;margin-top:20px;background:var(--text);border-color:var(--text);color:#0b0d14}
.auth .err{margin-top:14px;font-size:13px;color:var(--bad)}
.auth .foot{margin-top:24px;font:400 12px/1.6 var(--mono);color:var(--muted)}

@keyframes breathe{0%,100%{opacity:1}50%{opacity:.45}}
@keyframes rise{from{opacity:0;transform:translateY(8px)}to{opacity:1;transform:none}}
@media (prefers-reduced-motion:no-preference){
main{animation:rise 320ms var(--ease) both}
}
@media (prefers-reduced-motion:reduce){
.status.st-running .dot{animation:none}
}
@media (max-width:900px){
.app{grid-template-columns:1fr;min-height:auto}
.side{position:static;height:auto;border-right:0;border-bottom:1px solid var(--line);padding:16px 20px}
.brand{padding-bottom:0;border-bottom:0}
.side nav{flex-direction:row;gap:6px;margin-top:12px}
.side nav a{height:32px;padding:0 8px;font-size:13px}
.side-foot{display:none}
main{padding:20px}
.page-head{flex-direction:column;align-items:flex-start;gap:12px}
.figures{grid-template-columns:repeat(2,minmax(0,1fr))}
.fig:nth-child(2){border-right:0}
.fig:nth-child(-n+2){border-bottom:1px solid var(--line)}
.fig .v{font-size:24px}
.step{grid-template-columns:20px minmax(0,1fr);gap:12px}
.step > :last-child{grid-column:2}
.graph{padding:12px}
.charts{grid-template-columns:1fr}
.bar-row{grid-template-columns:minmax(80px,120px) minmax(0,1fr) auto}
.panel{padding:16px}
}
@media (max-width:700px){
.table-wrap.cards{overflow:visible;border-top:1px solid var(--line)}
.cards table,.cards tbody,.cards tr,.cards td{display:block;width:auto}
.cards thead{display:none}
.cards tr{display:grid;grid-template-columns:1fr 1fr;gap:10px 16px;padding:14px 0;border-bottom:1px solid var(--line)}
.cards tr:last-child{border-bottom:0}
.cards td{border:0;padding:0;white-space:normal;display:flex;flex-direction:column;gap:3px}
.cards td::before{content:attr(data-label);font:400 11px/1.3 var(--sans);color:var(--muted)}
.cards td.repo{grid-column:1/-1;font-size:13px}
.cards td.num{text-align:left}
.cards td.num::before{font-family:var(--sans)}
.cards .empty-row{display:block;padding:16px 0;border-bottom:0}
.cards .empty-row td{display:block;padding:0}
.cards .empty-row td::before{content:""}
h1{font-size:22px}
.side nav{gap:4px;overflow-x:auto}
}
{{end}}

{{define "head"}}<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>issue-autosync</title><style>{{template "styles" .}}</style></head><body>
<div class="app"><aside class="side">
<a class="brand" href="/panel/"><span class="mark"></span><span>issue-autosync</span></a>
<nav>
<a class="{{if eq .Active "overview"}}active{{end}}" href="/panel/"><svg viewBox="0 0 24 24"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></svg>概览</a>
<a class="{{if eq .Active "runs"}}active{{end}}" href="/panel/runs"><svg viewBox="0 0 24 24"><path d="M4 6h16M4 12h16M4 18h10"/></svg>运行</a>
<a class="{{if eq .Active "workflows"}}active{{end}}" href="/panel/workflows"><svg viewBox="0 0 24 24"><circle cx="5" cy="6" r="2"/><circle cx="19" cy="6" r="2"/><circle cx="12" cy="18" r="2"/><path d="M7 6h10M6 8l5 8M18 8l-5 8"/></svg>工作流</a>
</nav>
<div class="side-foot"><span class="dot"></span><span id="side-meta">只读面板</span><form method="post" action="/panel/logout"><button class="linkbtn" type="submit">退出</button></form></div>
</aside><main>{{end}}
{{define "foot"}}</main></div>
<script>
(function(){var el=document.getElementById('side-meta');if(!el)return;fetch('/panel/api/overview',{headers:{'Accept':'application/json'}}).then(function(r){return r.ok?r.json():null;}).then(function(d){if(!d)return;el.textContent='队列 '+d.stats.queue_depth+' · 活跃 '+d.stats.active_workers;}).catch(function(){});})();
</script>
</body></html>{{end}}

{{define "runtable"}}<div class="table-wrap cards"><table><thead><tr><th scope="col">仓库</th><th scope="col">Issue</th><th scope="col">Profile</th><th scope="col">状态</th><th scope="col" class="num">步数</th><th scope="col" class="num">耗时</th><th scope="col" class="num">Token</th><th scope="col">开始</th></tr></thead><tbody>
{{range .}}<tr>
<td class="mono repo" data-label="仓库">{{.Repo}}</td>
<td data-label="Issue"><a class="mono" href="{{.IssueURL}}">#{{.Issue}}</a></td>
<td class="mono" data-label="Profile">{{.Profile}}</td>
<td class="cell-status" data-label="状态"><span class="status st-{{.Status}}"><span class="dot"></span>{{statusLabel .Status}}</span></td>
<td class="num" data-label="步数">{{.StepCount}}</td>
<td class="num" data-label="耗时">{{dur .DurationSeconds}}</td>
<td class="num" data-label="Token">{{if .HasTokens}}{{num .Tokens.Total}}{{else}}—{{end}}</td>
<td data-label="开始"><a class="mono" href="/panel/runs/{{.ID}}">{{ts .Started}}</a></td>
</tr>{{end}}</tbody></table></div>{{end}}

{{define "login"}}<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>登录 · issue-autosync</title><style>{{template "styles" .}}</style></head><body>
<div class="auth"><div class="auth-card">
<div class="brand"><span class="mark"></span><span>issue-autosync</span></div>
<h1>登录</h1>
<p>只读运行面板</p>
<form method="post" action="/panel/login">
<label for="user">用户名</label><input id="user" name="user" autocomplete="username" required>
<label for="password">密码</label><input id="password" name="password" type="password" autocomplete="current-password" required>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
<button class="btn" type="submit">进入面板</button>
</form>
<div class="foot">会话有效期 {{.TTL}}<br>日志内容不脱敏</div>
</div></div></body></html>{{end}}

{{define "overview"}}{{template "head" .}}
<div class="page-head"><div><h1>概览</h1><p class="sub">serve 进程的实时状态与最近的运行记录</p></div>
<div class="health"><span class="dot st-running"></span><span id="stat-health">实时</span><span class="panel-meta" id="stat-updated"></span></div></div>
<section class="figures">
<div class="fig"><span class="k">队列</span><span class="v" id="stat-queue">{{.Stats.QueueDepth}}</span></div>
<div class="fig"><span class="k">活跃 worker</span><span class="v"><span id="stat-workers">{{.Stats.ActiveWorkers}}</span><span class="v-sub">/ {{.Stats.MaxConcurrency}}</span></span></div>
<div class="fig"><span class="k">运行时长</span><span class="v" id="stat-uptime">{{seconds .Stats.Uptime}}</span></div>
<div class="fig"><span class="k">今日 token</span><span class="v" id="stat-tokens">{{if .HasTokens}}{{num .TodayTokens.Total}}{{else}}—{{end}}</span></div>
</section>
<div class="charts">
<section class="panel">
<div class="panel-head"><span class="panel-title">每日 token</span><span class="panel-meta">近 {{.ChartDays}} 天</span></div>
{{.TokenChart}}
</section>
<section class="panel">
<div class="panel-head"><span class="panel-title">状态分布</span><span class="panel-meta">{{.StatusTotal}} 次运行</span></div>
{{if .StatusShares}}<div class="share-bar">{{range .StatusShares}}<span class="seg st-{{.Status}}" style="width:{{.Percent}}%"></span>{{end}}</div>
<div class="share-list">{{range .StatusShares}}<div class="share-row"><span class="dot st-{{.Status}}"></span><span>{{statusLabel .Status}}</span><span class="count">{{.Count}}</span><span class="pct">{{.Percent}}%</span></div>{{end}}</div>
{{else}}<p class="empty">没有运行记录</p>{{end}}
</section>
</div>
<h2>正在运行<span class="count" id="live-count">{{len .Live}}</span></h2>
<div class="table-wrap cards"><table><thead><tr><th scope="col">仓库</th><th scope="col">Issue</th><th scope="col">Profile</th><th scope="col">当前步骤</th><th scope="col" class="num">步数</th><th scope="col">开始</th></tr></thead>
<tbody id="live-runs">{{if .Live}}{{range .Live}}<tr><td class="mono repo" data-label="仓库">{{.Repo}}</td><td class="mono" data-label="Issue">#{{.Issue}}</td><td class="mono" data-label="Profile">{{.Profile}}</td><td class="mono" data-label="当前步骤">{{.CurrentPath}}</td><td class="num" data-label="步数">{{.Steps}}</td><td class="mono" data-label="开始">{{ts .Started}}</td></tr>{{end}}{{else}}<tr class="empty-row"><td colspan="6">当前没有运行中的任务</td></tr>{{end}}</tbody></table></div>
<h2>最近运行<span class="count">{{len .Recent}}</span></h2>
{{if .Recent}}{{template "runtable" .Recent}}{{else}}<p class="empty">还没有运行记录</p>{{end}}
<h2>最近失败<span class="count">{{len .Failures}}</span></h2>
{{if .Failures}}{{template "runtable" .Failures}}{{else}}<p class="empty">没有失败记录</p>{{end}}
<script>
(function(){
  var body=document.getElementById('live-runs');if(!body)return;
  var timer=null;
  function text(id,v){var el=document.getElementById(id);if(el)el.textContent=v;}
  function fmtNum(v){return String(v).replace(/\B(?=(\d{3})+(?!\d))/g,' ');}
  function fmtUptime(ns){var s=Math.max(0,Math.round(ns/1e9));var h=Math.floor(s/3600),m=Math.floor(s/60)%60;if(h>0)return h+'h '+String(m).padStart(2,'0')+'m';if(m>0)return m+'m';return s+'s';}
  function fmtTime(iso){var d=new Date(iso);if(isNaN(d))return '—';var p=function(n){return String(n).padStart(2,'0');};return d.getFullYear()+'-'+p(d.getMonth()+1)+'-'+p(d.getDate())+' '+p(d.getHours())+':'+p(d.getMinutes());}
  function cell(text,cls,label){var td=document.createElement('td');if(cls)td.className=cls;if(label)td.setAttribute('data-label',label);td.textContent=text;return td;}
  function render(live){
    body.replaceChildren();
    if(!live||!live.length){var tr=document.createElement('tr');tr.className='empty-row';var td=cell('当前没有运行中的任务');td.colSpan=6;tr.appendChild(td);body.appendChild(tr);return;}
    live.forEach(function(run){var tr=document.createElement('tr');tr.appendChild(cell(run.repo,'mono repo','仓库'));tr.appendChild(cell('#'+run.issue,'mono','Issue'));tr.appendChild(cell(run.profile,'mono','Profile'));tr.appendChild(cell(run.current_path||'—','mono','当前步骤'));tr.appendChild(cell(String(run.steps),'num','步数'));tr.appendChild(cell(fmtTime(run.started),'mono','开始'));body.appendChild(tr);});
  }
  function tick(){
    fetch('/panel/api/overview',{headers:{'Accept':'application/json'}}).then(function(r){
      if(r.status===401){text('stat-health','会话已失效');return null;}
      if(!r.ok)throw new Error(String(r.status));
      return r.json();
    }).then(function(d){
      if(!d)return;
      text('stat-queue',String(d.stats.queue_depth));
      text('stat-workers',String(d.stats.active_workers));
      text('stat-uptime',fmtUptime(d.stats.uptime_ns));
      text('stat-tokens',d.has_tokens?fmtNum(d.today_tokens.total):'—');
      text('live-count',String((d.live||[]).length));
      text('side-meta','队列 '+d.stats.queue_depth+' · 活跃 '+d.stats.active_workers);
      text('stat-updated','更新于 '+new Date().toLocaleTimeString('zh-CN',{hour12:false}));
      render(d.live);
      text('stat-health','实时');
      timer=setTimeout(tick,3000);
    }).catch(function(){text('stat-health','刷新失败');timer=setTimeout(tick,6000);});
  }
  tick();
  document.addEventListener('visibilitychange',function(){if(document.hidden){clearTimeout(timer);}else{clearTimeout(timer);tick();}});
})();
</script>
{{template "foot" .}}{{end}}

{{define "runs"}}{{template "head" .}}
<div class="page-head"><div><h1>运行</h1><p class="sub">按仓库、状态筛选历史记录</p></div></div>
<form class="filters" method="get" action="/panel/runs">
<label>仓库<select name="repo"><option value="">全部</option>{{range .Repos}}<option value="{{.}}" {{if eq . $.Filter.Repo}}selected{{end}}>{{.}}</option>{{end}}</select></label>
<label>状态<select name="status"><option value="">全部</option>{{range .Statuses}}<option value="{{.}}" {{if eq . $.Filter.Status}}selected{{end}}>{{statusLabel .}}</option>{{end}}</select></label>
<button class="btn" type="submit">筛选</button>
</form>
{{if .Runs}}{{template "runtable" .Runs}}{{else}}<p class="empty">没有匹配的运行记录</p>{{end}}
{{template "foot" .}}{{end}}

{{define "run"}}{{template "head" .}}
<div class="page-head"><div>
<p class="eyebrow">{{.Detail.ID}}</p>
<h1>{{.Detail.Repo}} <span class="mono">#{{.Detail.Issue}}</span></h1>
<div class="chips">
<span class="chip status st-{{.Detail.Status}}"><span class="dot"></span>{{statusLabel .Detail.Status}}</span>
<span class="chip">{{.Detail.Profile}}</span>
<span class="chip">risk {{.Detail.Risk}}</span>
<span class="chip"><a href="{{.Detail.IssueURL}}">issue</a></span>
</div></div>
<div class="chips" style="margin:0">
<span class="chip">{{dur .Detail.DurationSeconds}}</span>
<span class="chip">{{len .Detail.Steps}} 步</span>
{{if .Detail.HasTokens}}<span class="chip">{{num .Detail.Tokens.Total}} token</span>{{end}}
{{if .Detail.Pending}}<span class="chip">停在 {{.Detail.Pending}}</span>{{end}}
</div></div>
<h2>步骤<span class="count">{{len .Detail.Steps}}</span></h2>
{{if .Detail.Steps}}<div class="steps">{{range .Detail.Steps}}
<div class="step">
<div class="rail"><span class="dot st-{{exitClass .Exit}}"></span></div>
<div><div class="step-head"><span class="step-path">{{.Path}}</span><span class="kind">{{.Type}}</span>{{if .Attempt}}<span class="kind">第 {{.Attempt}} 轮</span>{{end}}</div>
<div class="step-meta">{{if .Exit}}exit {{.Exit}} · {{else}}{{end}}{{dur .DurationSeconds}}{{if .HasTokens}} · {{num .Tokens.Total}} token{{end}}</div>
{{if .DurationSeconds}}<div class="step-bar {{if .Slowest}}slowest{{end}}"><span style="width:{{.BarPercent}}%"></span></div>{{end}}</div>
<div>{{if .Output}}<details><summary>输出</summary><pre>{{.Output}}</pre></details>{{else}}<span class="kind">无输出</span>{{end}}</div>
</div>{{end}}</div>{{else}}<p class="empty">没有步骤记录</p>{{end}}
<h2>运行日志<span class="count mono">{{base .Detail.LogFile}}</span></h2>
{{if .LogTail}}<pre class="log">{{.LogTail}}</pre>{{else}}<p class="empty">日志不可读</p>{{end}}
{{if .TaskLog}}<details class="fold"><summary>任务日志</summary><pre class="log">{{.TaskLog}}</pre></details>{{end}}
{{range .Findings}}<details class="fold"><summary>审查发现 · {{.Name}}</summary><pre class="log">{{.Body}}</pre></details>{{end}}
{{template "foot" .}}{{end}}

{{define "workflows"}}{{template "head" .}}
<div class="page-head"><div><h1>工作流</h1><p class="sub">每个 label 路由实际会执行的节点</p></div></div>
{{if .Problems}}<ul class="empty">{{range .Problems}}<li>{{.}}</li>{{end}}</ul>{{end}}
<div class="table-wrap"><table><thead><tr><th>仓库</th><th>路由 label</th><th>Profile</th><th>结果</th><th class="num">节点</th><th class="num">运行</th></tr></thead><tbody>
{{range .Views}}<tr><td class="mono">{{.Repo}}</td><td class="mono">{{.Label}}</td><td><a class="mono" href="/panel/workflows/{{.Repo}}/{{.Profile}}">{{.Profile}}</a></td><td class="mono">{{.Outcome}}</td><td class="num">{{len .Nodes}}</td><td class="num">{{.RunCount}}</td></tr>{{end}}
</tbody></table></div>
{{template "foot" .}}{{end}}

{{define "workflow"}}{{template "head" .}}
<div class="page-head"><div>
<p class="eyebrow">路由 {{.View.Label}} · {{.View.Outcome}}</p>
<h1>{{.View.Repo}} <span class="mono">/ {{.View.Profile}}</span></h1>
<p class="sub">仓库内的 override 在运行时生效，实际命令见运行详情</p>
</div>
<div class="chips" style="margin:0"><span class="chip">{{len .View.Nodes}} 个节点</span><span class="chip">{{.View.RunCount}} 次运行</span></div></div>
<div class="graph">{{.SVG}}</div>
<h2>节点耗时<span class="count">最近 {{len .Runs}} 次运行</span></h2>
{{if .NodeBars}}<section class="panel"><div class="bars">{{range .NodeBars}}<div class="bar-row {{if .Slowest}}slowest{{end}}"><span class="label">{{.Node}}</span><span class="bar-track"><span class="bar-fill" style="width:{{.Percent}}%"></span></span><span class="value">{{dur .AvgSeconds}} · ×{{.Count}}</span></div>{{end}}</div></section>{{else}}<p class="empty">还没有可统计的步骤耗时</p>{{end}}
<h2>最近运行<span class="count">{{len .Runs}}</span></h2>
{{if .Runs}}{{template "runtable" .Runs}}{{else}}<p class="empty">这个工作流还没有运行记录</p>{{end}}
{{template "foot" .}}{{end}}`
