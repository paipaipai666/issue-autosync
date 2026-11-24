package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var inRepoConfigCandidates = []string{
	filepath.Join(".github", "issue-autosync.jsonc"),
	filepath.Join(".github", "issue-autosync.json"),
	".issue-autosync.jsonc",
	".issue-autosync.json",
}

// InRepoProfileOverride holds the safe project-level overrides permitted from a repository file.
type InRepoProfileOverride struct {
	ReadFiles          []string `json:"read_files,omitempty"`
	Instructions       []string `json:"instructions,omitempty"`
	ReviewInstructions []string `json:"review_instructions,omitempty"`
	SetupCommands      []string `json:"setup_commands,omitempty"`
	VerifyCommands     []string `json:"verify_commands,omitempty"`
	ForbiddenPaths     []string `json:"forbidden_paths,omitempty"`
	MaxFileSizeBytes   *int64   `json:"max_file_size_bytes,omitempty"`
	CloseIssueOnMerge  *bool    `json:"close_issue_on_merge,omitempty"`
}

// InRepoConfig represents optional repository-owned configuration (.github/issue-autosync.json[c]).
// Credentials, agent selection, timeouts, and author filters cannot be overridden by repositories.
type InRepoConfig struct {
	ReadFiles          []string                         `json:"read_files,omitempty"`
	Instructions       []string                         `json:"instructions,omitempty"`
	ReviewInstructions []string                         `json:"review_instructions,omitempty"`
	SetupCommands      []string                         `json:"setup_commands,omitempty"`
	VerifyCommands     []string                         `json:"verify_commands,omitempty"`
	ForbiddenPaths     []string                         `json:"forbidden_paths,omitempty"`
	MaxFileSizeBytes   *int64                           `json:"max_file_size_bytes,omitempty"`
	CloseIssueOnMerge  *bool                            `json:"close_issue_on_merge,omitempty"`
	Profiles           map[string]InRepoProfileOverride `json:"profiles,omitempty"`
}

// InRepoConfigCandidates returns the file names an in-repo config may use, in
// the order they are tried.
func InRepoConfigCandidates() []string {
	return append([]string(nil), inRepoConfigCandidates...)
}

// ParseInRepoConfig parses in-repo config bytes from any source.
func ParseInRepoConfig(data []byte) (InRepoConfig, error) {
	return parseInRepoConfig(data)
}

// LoadInRepoConfig loads the first present in-repo config file from worktreeDir.
func LoadInRepoConfig(worktreeDir string) (InRepoConfig, bool, error) {
	if strings.TrimSpace(worktreeDir) == "" {
		return InRepoConfig{}, false, nil
	}
	for _, rel := range inRepoConfigCandidates {
		full := filepath.Join(worktreeDir, rel)
		data, err := os.ReadFile(full)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return InRepoConfig{}, true, fmt.Errorf("read %s: %w", rel, err)
		}
		cfg, err := parseInRepoConfig(data)
		if err != nil {
			return InRepoConfig{}, true, fmt.Errorf("parse %s: %w", rel, err)
		}
		return cfg, true, nil
	}
	return InRepoConfig{}, false, nil
}

func parseInRepoConfig(data []byte) (InRepoConfig, error) {
	clean := StripJSONC(data)
	if len(bytes.TrimSpace(clean)) == 0 {
		return InRepoConfig{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.DisallowUnknownFields()

	var cfg InRepoConfig
	if err := dec.Decode(&cfg); err != nil {
		return InRepoConfig{}, err
	}
	if err := ensureEOF(dec); err != nil {
		return InRepoConfig{}, err
	}
	if err := validateInRepoOverride(InRepoProfileOverride{
		ReadFiles:          cfg.ReadFiles,
		Instructions:       cfg.Instructions,
		ReviewInstructions: cfg.ReviewInstructions,
		SetupCommands:      cfg.SetupCommands,
		VerifyCommands:     cfg.VerifyCommands,
		ForbiddenPaths:     cfg.ForbiddenPaths,
		MaxFileSizeBytes:   cfg.MaxFileSizeBytes,
		CloseIssueOnMerge:  cfg.CloseIssueOnMerge,
	}); err != nil {
		return InRepoConfig{}, err
	}
	for name, prof := range cfg.Profiles {
		if err := validateInRepoOverride(prof); err != nil {
			return InRepoConfig{}, fmt.Errorf("profiles[%q]: %w", name, err)
		}
	}
	return cfg, nil
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("unexpected trailing content after JSON value")
	}
	return nil
}

func validateInRepoOverride(o InRepoProfileOverride) error {
	for _, path := range o.ReadFiles {
		if err := validateRepoRelativePath(path); err != nil {
			return fmt.Errorf("read_files entry %q: %w", path, err)
		}
	}
	if o.MaxFileSizeBytes != nil && *o.MaxFileSizeBytes <= 0 {
		return fmt.Errorf("max_file_size_bytes must be positive")
	}
	return nil
}

func validateRepoRelativePath(p string) error {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return fmt.Errorf("path must not be empty")
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return fmt.Errorf("must be a relative path")
	}
	slash := filepath.ToSlash(trimmed)
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			return fmt.Errorf("path traversal '..' is not allowed")
		}
	}
	return nil
}

// MergeInRepoProfile applies safe repository overrides onto a server ProfileConfig.
// ForbiddenPaths is strictly additive, and MaxFileSizeBytes can only tighten (lower) the server limit.
func MergeInRepoProfile(base ProfileConfig, inRepo InRepoConfig, profileName string) ProfileConfig {
	merged := cloneProfile(base)
	applyOverride(&merged, InRepoProfileOverride{
		ReadFiles:          inRepo.ReadFiles,
		Instructions:       inRepo.Instructions,
		ReviewInstructions: inRepo.ReviewInstructions,
		SetupCommands:      inRepo.SetupCommands,
		VerifyCommands:     inRepo.VerifyCommands,
		ForbiddenPaths:     inRepo.ForbiddenPaths,
		MaxFileSizeBytes:   inRepo.MaxFileSizeBytes,
		CloseIssueOnMerge:  inRepo.CloseIssueOnMerge,
	})
	if profOverride, ok := inRepo.Profiles[profileName]; ok {
		applyOverride(&merged, profOverride)
	}
	return merged
}

func applyOverride(dst *ProfileConfig, src InRepoProfileOverride) {
	if src.ReadFiles != nil {
		dst.ReadFiles = append([]string(nil), src.ReadFiles...)
	}
	if src.Instructions != nil {
		dst.Instructions = append([]string(nil), src.Instructions...)
	}
	if src.ReviewInstructions != nil {
		dst.ReviewInstructions = append([]string(nil), src.ReviewInstructions...)
	}
	if src.SetupCommands != nil {
		dst.SetupCommands = append([]string(nil), src.SetupCommands...)
	}
	if src.VerifyCommands != nil {
		dst.VerifyCommands = append([]string(nil), src.VerifyCommands...)
	}
	if len(src.ForbiddenPaths) > 0 {
		dst.ForbiddenPaths = appendUniqueStrings(dst.ForbiddenPaths, src.ForbiddenPaths...)
	}
	if src.MaxFileSizeBytes != nil && *src.MaxFileSizeBytes > 0 {
		if dst.MaxFileSizeBytes <= 0 || *src.MaxFileSizeBytes < dst.MaxFileSizeBytes {
			dst.MaxFileSizeBytes = *src.MaxFileSizeBytes
		}
	}
	if src.CloseIssueOnMerge != nil {
		dst.CloseIssueOnMerge = boolPtr(*src.CloseIssueOnMerge)
	}
}

func appendUniqueStrings(existing []string, extras ...string) []string {
	seen := make(map[string]bool, len(existing))
	out := make([]string, 0, len(existing)+len(extras))
	for _, item := range existing {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	for _, item := range extras {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	return out
}
