package worker

import (
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/version"
)

const riskLabelPrefix = "risk:"

// taskRisk is the blast radius of this task: an explicit `risk:` label wins over
// the issue's version metadata, and a task that carries neither is a patch.
func taskRisk(issue gh.Issue, meta metadata.IssueMetadata) version.Level {
	best := version.Level("")
	for _, label := range issue.Labels {
		name := strings.ToLower(strings.TrimSpace(label.Name))
		if !strings.HasPrefix(name, riskLabelPrefix) {
			continue
		}
		level := version.Level(strings.TrimPrefix(name, riskLabelPrefix))
		if !knownLevel(level) {
			continue
		}
		if best == "" || best.Less(level) {
			best = level
		}
	}
	if best != "" {
		return best
	}
	if strings.TrimSpace(meta.Current) != "" && strings.TrimSpace(meta.Latest) != "" {
		if delta, err := version.Delta(meta.Current, meta.Latest); err == nil {
			return delta
		}
	}
	return version.LevelPatch
}

func knownLevel(level version.Level) bool {
	switch level {
	case version.LevelPatch, version.LevelMinor, version.LevelMajor:
		return true
	}
	return false
}
