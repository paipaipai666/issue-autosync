// Package tasklog parses maintainer task logs and summarizes recurring signals.
package tasklog

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Finding is one actionable item recorded in a task log.
type Finding struct {
	Title      string
	Category   string
	Command    string
	Exit       string
	Workaround string
	Owner      string
	Source     string
}

// Group is one normalized signature repeated across task logs.
type Group struct {
	Signature  string
	Category   string
	Command    string
	Exit       string
	Owners     []string
	Count      int
	Latest     string
	Workaround string
}

// Report is the aggregate of a window of task logs.
type Report struct {
	Logs     int
	Findings int
	Groups   []Group
}

// Parse reads one task log. New logs use a `## Findings` section with `###`
// entries. Older logs with a `## Obstacles` bullet list are accepted as a
// best-effort fallback so the report works against historical logs.
func Parse(path string) ([]Finding, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var findings []Finding
	var current *Finding
	inFindings := false
	inObstacles := false
	source := filepath.Base(path)

	flush := func() {
		if current == nil {
			return
		}
		if strings.TrimSpace(current.Title) != "" {
			findings = append(findings, *current)
		}
		current = nil
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "## ") {
			flush()
			section := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			inFindings = section == "Findings"
			inObstacles = section == "Obstacles"
			continue
		}
		if inFindings {
			if strings.HasPrefix(line, "### ") {
				flush()
				current = &Finding{
					Title:    strings.TrimSpace(strings.TrimPrefix(line, "### ")),
					Category: "unknown",
					Owner:    "unknown",
					Source:   source,
				}
				continue
			}
			if current != nil && strings.HasPrefix(line, "- ") {
				parseField(current, strings.TrimSpace(strings.TrimPrefix(line, "- ")))
			}
			continue
		}
		if inObstacles && strings.HasPrefix(line, "- ") {
			text := strings.TrimSpace(strings.TrimPrefix(line, "- "))
			if text == "" {
				continue
			}
			findings = append(findings, Finding{
				Title:      text,
				Category:   legacyCategory(text),
				Command:    "none",
				Exit:       "none",
				Workaround: "none",
				Owner:      legacyOwner(text),
				Source:     source,
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	flush()
	return findings, nil
}

func parseField(finding *Finding, line string) {
	key, value, ok := strings.Cut(line, ":")
	if !ok {
		return
	}
	key = strings.ToLower(strings.TrimSpace(key))
	value = cleanValue(value)
	switch key {
	case "category":
		finding.Category = normalizeCategory(value)
	case "command":
		finding.Command = value
	case "exit":
		finding.Exit = value
	case "workaround":
		finding.Workaround = value
	case "owner":
		finding.Owner = normalizeOwner(value)
	}
}

func cleanValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.HasPrefix(value, "`") && strings.HasSuffix(value, "`") {
		value = value[1 : len(value)-1]
	}
	return strings.TrimSpace(value)
}

func normalizeCategory(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "environment", "tooling", "spec", "code":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "unknown"
	}
}

func normalizeOwner(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "repo", "vps", "upstream":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "unknown"
	}
}

func legacyCategory(text string) string {
	lower := strings.ToLower(text)
	for _, marker := range []string{"vp check", "oxc_allocator", "oxlint", ".git/config", "prepare", "pnpm", "path", "node_modules"} {
		if strings.Contains(lower, marker) {
			if marker == ".git/config" || marker == "prepare" || marker == "pnpm" || marker == "path" || marker == "node_modules" {
				return "tooling"
			}
			return "environment"
		}
	}
	return "unknown"
}

func legacyOwner(text string) string {
	switch legacyCategory(text) {
	case "environment", "tooling":
		return "vps"
	default:
		return "unknown"
	}
}

// Aggregate reads the most recent limit markdown files under dir. A missing
// directory is not an error; it means there are no logs yet.
func Aggregate(dir string, limit int) (Report, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return Report{}, nil
		}
		return Report{}, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	if limit > 0 && len(names) > limit {
		names = names[:limit]
	}

	report := Report{Logs: len(names)}
	groups := map[string]*Group{}
	for _, name := range names {
		findings, parseErr := Parse(filepath.Join(dir, name))
		if parseErr != nil {
			return Report{}, parseErr
		}
		report.Findings += len(findings)
		for _, finding := range findings {
			signature := signatureFor(finding)
			group := groups[signature]
			if group == nil {
				group = &Group{
					Signature:  signature,
					Category:   finding.Category,
					Command:    displayCommand(finding),
					Exit:       finding.Exit,
					Workaround: finding.Workaround,
				}
				groups[signature] = group
			}
			group.Count++
			if finding.Source != "" {
				group.Latest = finding.Source
			}
			if finding.Owner != "" && finding.Owner != "unknown" {
				group.Owners = appendUnique(group.Owners, finding.Owner)
			}
		}
	}
	for _, group := range groups {
		report.Groups = append(report.Groups, *group)
	}
	sort.Slice(report.Groups, func(i, j int) bool {
		if report.Groups[i].Count != report.Groups[j].Count {
			return report.Groups[i].Count > report.Groups[j].Count
		}
		return report.Groups[i].Signature < report.Groups[j].Signature
	})
	return report, nil
}

func signatureFor(finding Finding) string {
	command := normalizeSignaturePart(finding.Command)
	if command == "" || command == "none" {
		command = normalizeSignaturePart(finding.Title)
	}
	exit := normalizeSignaturePart(finding.Exit)
	if exit == "" {
		exit = "none"
	}
	return finding.Category + "|" + command + "|" + exit
}

func normalizeSignaturePart(value string) string {
	value = strings.ToLower(strings.TrimSpace(strings.Trim(value, "`")))
	value = strings.Join(strings.Fields(value), " ")
	return value
}

func displayCommand(finding Finding) string {
	if strings.TrimSpace(finding.Command) != "" && finding.Command != "none" {
		return finding.Command
	}
	return finding.Title
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// MaxRepeats returns the highest repeat count across signatures, so callers can
// tell a one-off hiccup from a failure that keeps coming back.
func (r Report) MaxRepeats() int {
	max := 0
	for _, group := range r.Groups {
		if group.Count > max {
			max = group.Count
		}
	}
	return max
}

// Summary renders a compact report suitable for a review prompt.
func (r Report) Summary() string {
	if len(r.Groups) == 0 {
		return fmt.Sprintf("task-log report: no findings in %d logs", r.Logs)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "task-log report: %d logs, %d findings, %d signatures\n", r.Logs, r.Findings, len(r.Groups))
	for _, group := range r.Groups {
		fmt.Fprintf(&b, "- [%s] %s (exit %s) x%d", group.Category, group.Command, group.Exit, group.Count)
		if len(group.Owners) > 0 {
			fmt.Fprintf(&b, "; owners: %s", strings.Join(group.Owners, ", "))
		}
		if group.Workaround != "" && group.Workaround != "none" {
			fmt.Fprintf(&b, "; workaround: %s", group.Workaround)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// Render renders the full report for the CLI.
func (r Report) Render() string {
	if len(r.Groups) == 0 {
		return fmt.Sprintf("task-log report: no findings in %d logs\n", r.Logs)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "task-log report: %d logs, %d findings, %d signatures\n\n", r.Logs, r.Findings, len(r.Groups))
	for _, group := range r.Groups {
		fmt.Fprintf(&b, "[%s] %s (exit %s) x%d\n", group.Category, group.Command, group.Exit, group.Count)
		if len(group.Owners) > 0 {
			fmt.Fprintf(&b, "  owners: %s\n", strings.Join(group.Owners, ", "))
		}
		if group.Latest != "" {
			fmt.Fprintf(&b, "  latest: %s\n", group.Latest)
		}
		if group.Workaround != "" && group.Workaround != "none" {
			fmt.Fprintf(&b, "  workaround: %s\n", group.Workaround)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}
