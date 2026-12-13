package risk

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/paipaipai666/issue-autosync/internal/config"
)

type Config struct {
	Checks        Checks            `json:"checks"`
	ApprovalLabel string            `json:"approval_label"`
	Default       Policy            `json:"default"`
	Policies      map[string]Policy `json:"policies"`
}

type Checks struct {
	Gate string `json:"gate"`
	Risk string `json:"risk"`
}

type Policy struct {
	Profile      string     `json:"profile,omitempty"`
	BranchPrefix string     `json:"branch_prefix,omitempty"`
	Paths        Paths      `json:"paths"`
	Thresholds   Thresholds `json:"thresholds"`
	Signals      []Signal   `json:"signals"`
	Exempt       Exempt     `json:"exempt"`
}

type Paths struct {
	Vendor    []string `json:"vendor"`
	Docs      []string `json:"docs"`
	Meta      []string `json:"meta"`
	Tests     []string `json:"tests"`
	Allowed   []string `json:"allowed"`
	Protected []string `json:"protected"`
	Forbidden []string `json:"forbidden"`
	Security  []string `json:"security"`
}

type Limits struct {
	HandLoc     int `json:"hand_loc"`
	HandFiles   int `json:"hand_files"`
	Dirs        int `json:"dirs"`
	VendorLoc   int `json:"vendor_loc"`
	VendorFiles int `json:"vendor_files"`
}

type Thresholds struct {
	Green Limits `json:"green"`
	Deep  Limits `json:"deep"`
}

type Signal struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Failure string `json:"failure"`
	When    string `json:"when"`
	Output  string `json:"output"`
}

type Exempt struct {
	Profiles []string `json:"profiles"`
	Risk     []string `json:"risk"`
	Paths    []string `json:"paths"`
}

type File struct {
	Path      string
	Additions int
	Deletions int
}

type Meta struct {
	Profile         string
	Risk            string
	Channel         string
	PreviousChannel string
	Base            string
	Head            string
}

type Stats struct {
	HandLoc     int
	HandFiles   int
	VendorLoc   int
	VendorFiles int
	Dirs        []string
	TestsLoc    int
	TestsFiles  int
	TestsDelete int
	SourceFiles []string
	Preset      bool
	Protected   []string
	Forbidden   []string
	Security    []string
	Outside     []string
}

type Verdict struct {
	Check     string
	Lane      string
	Depth     string
	Pass      bool
	Fatal     []string
	HardStops []string
	Reasons   []string
	Stats     Stats
}

func (v Verdict) Summary() string {
	var lines []string
	lines = append(lines, fmt.Sprintf("lane: %s/%s", v.Lane, v.Depth))
	if len(v.Fatal) > 0 {
		lines = append(lines, "fatal: "+strings.Join(v.Fatal, "; "))
	}
	if len(v.HardStops) > 0 {
		lines = append(lines, "hard stops: "+strings.Join(v.HardStops, "; "))
	}
	if len(v.Reasons) > 0 {
		lines = append(lines, "reasons: "+strings.Join(v.Reasons, "; "))
	}
	return strings.Join(lines, "\n")
}

func Parse(data []byte) (Config, error) {
	clean := config.StripJSONC(data)
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(string(clean)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode risk policy: %w", err)
	}
	if strings.TrimSpace(cfg.Checks.Gate) == "" || strings.TrimSpace(cfg.Checks.Risk) == "" {
		return Config{}, fmt.Errorf("risk policy checks.gate and checks.risk must be set")
	}
	if strings.TrimSpace(cfg.ApprovalLabel) == "" {
		cfg.ApprovalLabel = "gate-approved"
	}
	if err := validatePolicy("default", cfg.Default); err != nil {
		return Config{}, err
	}
	for name, policy := range cfg.Policies {
		if err := validatePolicy(name, policy); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func validatePolicy(name string, policy Policy) error {
	for _, signal := range policy.Signals {
		if strings.TrimSpace(signal.Name) == "" || strings.TrimSpace(signal.Command) == "" {
			return fmt.Errorf("risk policy %q has a signal without name or command", name)
		}
		switch signal.Failure {
		case "", "fatal", "red", "deep", "ignore":
		default:
			return fmt.Errorf("risk policy %q signal %q has unknown failure %q", name, signal.Name, signal.Failure)
		}
		switch signal.When {
		case "", "always", "patch", "minor", "major":
		default:
			return fmt.Errorf("risk policy %q signal %q has unknown when %q", name, signal.When, signal.When)
		}
	}
	for _, glob := range append(append(append([]string{}, policy.Paths.Allowed...), policy.Paths.Protected...), policy.Paths.Forbidden...) {
		if _, err := compileGlob(glob); err != nil {
			return fmt.Errorf("risk policy %q: %w", name, err)
		}
	}
	return nil
}

func (cfg Config) PolicyFor(profile string) (Policy, bool) {
	policy, ok := cfg.Policies[profile]
	if !ok {
		fallback := cfg.Default
		fallback.Profile = profile
		return fallback, true
	}
	if policy.BranchPrefix == "" {
		policy.BranchPrefix = cfg.Default.BranchPrefix
	}
	if policy.Profile == "" {
		policy.Profile = profile
	}
	return policy, true
}

func (p Policy) Applies(branch string) bool {
	return p.BranchPrefix == "" || strings.HasPrefix(branch, p.BranchPrefix)
}

func (p Policy) limits() (Limits, Limits) {
	green := p.Thresholds.Green
	if green.HandLoc == 0 && green.HandFiles == 0 && green.Dirs == 0 && green.VendorLoc == 0 && green.VendorFiles == 0 {
		green = Limits{HandLoc: 300, HandFiles: 10, Dirs: 3, VendorLoc: 500, VendorFiles: 20}
	}
	deep := p.Thresholds.Deep
	if deep.HandLoc == 0 && deep.HandFiles == 0 && deep.Dirs == 0 && deep.VendorLoc == 0 && deep.VendorFiles == 0 {
		deep = Limits{HandLoc: 1000, HandFiles: 20, Dirs: 6, VendorLoc: 2000, VendorFiles: 50}
	}
	return green, deep
}

func Gate(policy Policy, files []File, labels []string, meta Meta, approvalLabel string) Verdict {
	verdict := Verdict{Check: "gate", Lane: "green", Pass: true}
	for _, file := range files {
		if MatchAny(policy.Paths.Protected, file.Path) {
			verdict.Stats.Protected = append(verdict.Stats.Protected, file.Path)
		}
	}
	if len(verdict.Stats.Protected) == 0 {
		verdict.Reasons = append(verdict.Reasons, "no protected paths changed")
		return verdict
	}
	if hasLabel(labels, approvalLabel) {
		verdict.Reasons = append(verdict.Reasons, "protected paths changed with "+approvalLabel)
		return verdict
	}
	if exempt(policy.Exempt, meta, verdict.Stats.Protected) {
		verdict.Reasons = append(verdict.Reasons, "protected DSH version files are owned by the DSH review")
		return verdict
	}
	verdict.Lane = "red"
	verdict.Pass = false
	verdict.HardStops = append(verdict.HardStops, "protected paths: "+strings.Join(verdict.Stats.Protected, ", "))
	return verdict
}

func Assess(ctx context.Context, policy Policy, meta Meta, files []File, labels []string, approvalLabel string, run func(context.Context, string) (string, error)) Verdict {
	verdict := Verdict{Check: "risk", Lane: "green", Depth: "light", Pass: true}
	verdict.Stats = stats(policy, files)
	approved := hasLabel(labels, approvalLabel)

	if policy.Profile != "" && meta.Profile == "" {
		verdict.Fatal = append(verdict.Fatal, "PR profile is missing")
	}
	if policy.Profile != "" && meta.Profile != "" && policy.Profile != meta.Profile {
		verdict.Fatal = append(verdict.Fatal, "PR profile "+meta.Profile+" does not match policy "+policy.Profile)
	}
	prior := strings.ToLower(strings.TrimSpace(meta.Risk))
	if prior != "patch" && prior != "minor" && prior != "major" {
		verdict.Fatal = append(verdict.Fatal, "missing or invalid PR risk")
	}
	if strings.EqualFold(meta.Channel, "alpha") {
		verdict.Fatal = append(verdict.Fatal, "alpha channel is not allowed")
	}
	if meta.Channel != "" && meta.PreviousChannel != "" && meta.Channel != meta.PreviousChannel {
		verdict.HardStops = append(verdict.HardStops, "release channel changed from "+meta.PreviousChannel+" to "+meta.Channel)
	}
	if len(verdict.Stats.Protected) > 0 {
		if exempt(policy.Exempt, meta, verdict.Stats.Protected) {
			verdict.Reasons = append(verdict.Reasons, "protected version files are exempt")
		} else {
			verdict.HardStops = append(verdict.HardStops, "protected paths: "+strings.Join(verdict.Stats.Protected, ", "))
		}
	}
	if len(verdict.Stats.Forbidden) > 0 {
		verdict.HardStops = append(verdict.HardStops, "forbidden paths: "+strings.Join(verdict.Stats.Forbidden, ", "))
	}
	if len(verdict.Stats.Outside) > 0 {
		verdict.HardStops = append(verdict.HardStops, "files outside the policy: "+strings.Join(verdict.Stats.Outside, ", "))
	}
	if len(verdict.Stats.Security) > 0 {
		verdict.HardStops = append(verdict.HardStops, "security surface: "+strings.Join(verdict.Stats.Security, ", "))
	}

	green, deep := policy.limits()
	if prior == "major" {
		verdict.HardStops = append(verdict.HardStops, "major version change")
	}
	if len(verdict.Fatal) == 0 && len(verdict.HardStops) == 0 {
		verdict.Lane = "yellow"
		if within(verdict.Stats, green) && len(verdict.Stats.SourceFiles) == 0 && !verdict.Stats.Preset && verdict.Stats.TestsDelete == 0 {
			verdict.Lane = "green"
		}
		if beyond(verdict.Stats, deep) || verdict.Stats.Preset || verdict.Stats.TestsDelete > 0 || len(verdict.Stats.SourceFiles) > 0 {
			verdict.Depth = "deep"
		}
	} else {
		verdict.Lane = "red"
		verdict.Depth = "deep"
	}

	for _, signal := range policy.Signals {
		if !signalApplies(signal, prior) {
			continue
		}
		command := expandSignal(signal.Command, meta, policy)
		output, err := run(ctx, command)
		if strings.TrimSpace(signal.Output) == "json" {
			var payload struct {
				Fatal     []string `json:"fatal"`
				HardStops []string `json:"hard_stops"`
				Deep      bool     `json:"deep"`
				Lane      string   `json:"lane"`
				Summary   string   `json:"summary"`
			}
			if json.Unmarshal([]byte(output), &payload) == nil {
				verdict.Fatal = append(verdict.Fatal, payload.Fatal...)
				verdict.HardStops = append(verdict.HardStops, payload.HardStops...)
				if payload.Deep {
					verdict.Depth = "deep"
				}
				if payload.Lane == "red" {
					verdict.Lane = "red"
				}
				if payload.Summary != "" {
					verdict.Reasons = append(verdict.Reasons, signal.Name+": "+payload.Summary)
				}
				if err == nil {
					continue
				}
			}
		}
		if err == nil {
			if strings.TrimSpace(output) != "" && signal.Output != "json" {
				verdict.Reasons = append(verdict.Reasons, signal.Name+": "+firstLine(output))
			}
			continue
		}
		message := fmt.Sprintf("%s: %s", signal.Name, firstLine(output))
		switch signal.Failure {
		case "fatal":
			verdict.Fatal = append(verdict.Fatal, message)
		case "deep":
			verdict.Depth = "deep"
			verdict.Reasons = append(verdict.Reasons, message)
		case "red":
			verdict.HardStops = append(verdict.HardStops, message)
		case "ignore":
			verdict.Reasons = append(verdict.Reasons, message)
		default:
			verdict.Fatal = append(verdict.Fatal, message)
		}
	}

	if len(verdict.HardStops) > 0 {
		verdict.Lane = "red"
		verdict.Depth = "deep"
	}
	if len(verdict.Fatal) > 0 {
		verdict.Lane = "red"
		verdict.Depth = "deep"
		verdict.Pass = false
	} else if verdict.Lane == "red" {
		verdict.Pass = approved
		if approved {
			verdict.Reasons = append(verdict.Reasons, "red lane cleared by gate-approved")
		}
	}
	if verdict.Lane == "green" {
		verdict.Reasons = append(verdict.Reasons, "small mechanical change")
	}
	return verdict
}

func stats(policy Policy, files []File) Stats {
	var out Stats
	dirs := map[string]bool{}
	for _, file := range files {
		switch {
		case MatchAny(policy.Paths.Vendor, file.Path):
			out.VendorLoc += file.Additions + file.Deletions
			out.VendorFiles++
		case MatchAny(policy.Paths.Tests, file.Path):
			out.TestsLoc += file.Additions + file.Deletions
			out.TestsFiles++
			out.TestsDelete += file.Deletions
			if strings.HasPrefix(file.Path, "tests/") {
				dirs["tests"] = true
			}
		case MatchAny(policy.Paths.Docs, file.Path), MatchAny(policy.Paths.Meta, file.Path):
			continue
		default:
			out.HandLoc += file.Additions + file.Deletions
			out.HandFiles++
			dir := strings.SplitN(file.Path, "/", 2)[0]
			dirs[dir] = true
			if strings.HasPrefix(file.Path, "src/") {
				out.SourceFiles = append(out.SourceFiles, file.Path)
			}
			if file.Path == "cordis.patch.yml" {
				out.Preset = true
			}
		}
		if MatchAny(policy.Paths.Protected, file.Path) {
			out.Protected = append(out.Protected, file.Path)
		}
		if MatchAny(policy.Paths.Forbidden, file.Path) {
			out.Forbidden = append(out.Forbidden, file.Path)
		}
		if MatchAny(policy.Paths.Security, file.Path) {
			out.Security = append(out.Security, file.Path)
		}
		if !isKnownPath(policy, file.Path) {
			out.Outside = append(out.Outside, file.Path)
		}
	}
	out.Dirs = make([]string, 0, len(dirs))
	for dir := range dirs {
		out.Dirs = append(out.Dirs, dir)
	}
	sort.Strings(out.Dirs)
	return out
}

func isKnownPath(policy Policy, file string) bool {
	for _, group := range [][]string{policy.Paths.Vendor, policy.Paths.Docs, policy.Paths.Meta, policy.Paths.Tests, policy.Paths.Allowed} {
		if MatchAny(group, file) {
			return true
		}
	}
	return false
}

func within(stats Stats, limit Limits) bool {
	return stats.HandLoc <= limit.HandLoc && stats.HandFiles <= limit.HandFiles && len(stats.Dirs) <= limit.Dirs && stats.VendorLoc <= limit.VendorLoc && stats.VendorFiles <= limit.VendorFiles
}

func beyond(stats Stats, limit Limits) bool {
	return stats.HandLoc > limit.HandLoc || stats.HandFiles > limit.HandFiles || len(stats.Dirs) > limit.Dirs || stats.VendorLoc > limit.VendorLoc || stats.VendorFiles > limit.VendorFiles
}

func signalApplies(signal Signal, prior string) bool {
	switch signal.When {
	case "patch":
		return prior == "patch"
	case "minor":
		return prior == "minor"
	case "major":
		return prior == "major"
	default:
		return true
	}
}

func expandSignal(command string, meta Meta, policy Policy) string {
	replacer := strings.NewReplacer(
		"{profile}", meta.Profile,
		"{risk}", meta.Risk,
		"{branch}", policy.BranchPrefix,
		"{base}", meta.Base,
		"{head}", meta.Head,
	)
	return replacer.Replace(command)
}

func exempt(exempt Exempt, meta Meta, protected []string) bool {
	if len(exempt.Profiles) > 0 && !contains(exempt.Profiles, meta.Profile) {
		return false
	}
	if len(exempt.Risk) > 0 && !contains(exempt.Risk, meta.Risk) {
		return false
	}
	for _, file := range protected {
		if !MatchAny(exempt.Paths, file) {
			return false
		}
	}
	return true
}

func MatchAny(patterns []string, value string) bool {
	clean := strings.TrimPrefix(filepathSlash(value), "./")
	for _, pattern := range patterns {
		if matched, err := path.Match(strings.TrimPrefix(pattern, "./"), clean); err == nil && matched {
			return true
		}
		re, err := compileGlob(pattern)
		if err == nil && re.MatchString(clean) {
			return true
		}
	}
	return false
}

func filepathSlash(value string) string {
	return strings.ReplaceAll(value, "\\", "/")
}

var (
	globCache = map[string]*regexp.Regexp{}
	globMu    sync.Mutex
)

func compileGlob(glob string) (*regexp.Regexp, error) {
	globMu.Lock()
	defer globMu.Unlock()
	if re, ok := globCache[glob]; ok {
		return re, nil
	}
	clean := strings.TrimPrefix(filepathSlash(glob), "./")
	var builder strings.Builder
	builder.WriteString("^")
	for i := 0; i < len(clean); i++ {
		switch clean[i] {
		case '*':
			if i+1 < len(clean) && clean[i+1] == '*' {
				builder.WriteString(".*")
				i++
			} else {
				builder.WriteString("[^/]*")
			}
		case '?':
			builder.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '[', ']', '{', '}', '^', '$', '\\':
			builder.WriteString("\\")
			builder.WriteByte(clean[i])
		default:
			builder.WriteByte(clean[i])
		}
	}
	builder.WriteString("$")
	re, err := regexp.Compile(builder.String())
	if err != nil {
		return nil, fmt.Errorf("invalid glob %q: %w", glob, err)
	}
	globCache[glob] = re
	return re, nil
}

func hasLabel(labels []string, want string) bool {
	for _, label := range labels {
		if strings.EqualFold(strings.TrimSpace(label), want) {
			return true
		}
	}
	return false
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), want) {
			return true
		}
	}
	return false
}

func firstLine(text string) string {
	if line, _, _ := strings.Cut(strings.TrimSpace(text), "\n"); line != "" {
		return line
	}
	return "failed"
}
