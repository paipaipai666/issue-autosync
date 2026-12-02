package worker

import (
	"strings"

	"github.com/paipaipai666/issue-autosync/internal/gh"
	"github.com/paipaipai666/issue-autosync/internal/metadata"
	"github.com/paipaipai666/issue-autosync/internal/version"
)

const riskLabelPrefix = "risk:"

// taskRisk is the blast radius of this task. A `risk:` label can raise the
// version delta but never lower it; a task that carries neither is a patch.
func taskRisk(issue gh.Issue, meta metadata.IssueMetadata) version.Level {
	risk := version.LevelPatch
	if strings.TrimSpace(meta.Current) != "" && strings.TrimSpace(meta.Latest) != "" {
		if delta, err := version.Delta(meta.Current, meta.Latest); err == nil {
			risk = delta
		}
	}
	for _, label := range issue.Labels {
		name := strings.ToLower(strings.TrimSpace(label.Name))
		if !strings.HasPrefix(name, riskLabelPrefix) {
			continue
		}
		level := version.Level(strings.TrimPrefix(name, riskLabelPrefix))
		if knownLevel(level) && risk.Less(level) {
			risk = level
		}
	}
	return risk
}

func knownLevel(level version.Level) bool {
	switch level {
	case version.LevelPatch, version.LevelMinor, version.LevelMajor:
		return true
	}
	return false
}
