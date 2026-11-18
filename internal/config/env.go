package config

import "strings"

var defaultStrippedEnvKeys = map[string]bool{
	"GH_TOKEN":                true,
	"GITHUB_TOKEN":            true,
	"GH_ENTERPRISE_TOKEN":     true,
	"GITHUB_ENTERPRISE_TOKEN": true,
	"GITHUB_PAT":              true,
	"SSH_AUTH_SOCK":           true,
	"SSH_AGENT_PID":           true,
	"GH_CONFIG_DIR":           true,
	"GIT_SSH_COMMAND":         true,
	"GIT_TERMINAL_PROMPT":     true,
	"GIT_ASKPASS":             true,
	"GIT_OPTIONAL_LOCKS":      true,
}

// SanitizeAgentEnv removes host GitHub/SSH credentials and AUTOSYNC_* settings from baseEnv
// and sets isolation overrides so coding agents cannot use host git/gh credentials directly.
func SanitizeAgentEnv(baseEnv []string, emptyGHConfigDir string, extraStrip []string) []string {
	strip := make(map[string]bool, len(defaultStrippedEnvKeys)+len(extraStrip))
	for k, v := range defaultStrippedEnvKeys {
		strip[k] = v
	}
	for _, raw := range extraStrip {
		key := strings.ToUpper(strings.TrimSpace(raw))
		if key != "" {
			strip[key] = true
		}
	}

	out := make([]string, 0, len(baseEnv)+4)
	for _, entry := range baseEnv {
		key, _, hasEq := strings.Cut(entry, "=")
		if !hasEq {
			continue
		}
		upper := strings.ToUpper(key)
		if strip[upper] || strings.HasPrefix(upper, "AUTOSYNC_") {
			continue
		}
		out = append(out, entry)
	}

	if emptyGHConfigDir != "" {
		out = append(out, "GH_CONFIG_DIR="+emptyGHConfigDir)
	}
	out = append(out,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=echo",
		"GIT_SSH_COMMAND=false",
		"GIT_OPTIONAL_LOCKS=0",
	)
	return out
}
