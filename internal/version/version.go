package version

import (
	"fmt"
	"strconv"
	"strings"
)

// Normalize trims surrounding whitespace and a single leading "v" prefix.
func Normalize(value string) string {
	return strings.TrimPrefix(strings.TrimSpace(value), "v")
}

// Validate checks that value is a well-formed, ref/argument-safe version string.
func Validate(value string) error {
	if value == "" {
		return fmt.Errorf("version must not be empty")
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("invalid version %q: surrounding whitespace is not allowed", value)
	}
	if strings.HasPrefix(value, "-") || strings.Contains(value, "..") || strings.ContainsAny(value, "/\\") {
		return fmt.Errorf("invalid version %q: unsafe characters", value)
	}
	normalized := strings.TrimPrefix(value, "v")
	if normalized == "" || strings.HasPrefix(normalized, "-") {
		return fmt.Errorf("invalid version %q", value)
	}
	for i := 0; i < len(normalized); i++ {
		c := normalized[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '.' || c == '-' || c == '+') {
			return fmt.Errorf("invalid version %q: illegal character %q", value, c)
		}
	}
	noBuild, build, hasBuild := strings.Cut(normalized, "+")
	if hasBuild && hasEmptySegment(build) {
		return fmt.Errorf("invalid version %q: empty build metadata segment", value)
	}
	_, pre, hasPre := strings.Cut(noBuild, "-")
	if hasPre && hasEmptySegment(pre) {
		return fmt.Errorf("invalid version %q: empty prerelease segment", value)
	}
	if _, err := Compare(value, value); err != nil {
		return err
	}
	return nil
}

// Compare compares two SemVer-like version strings using SemVer 2.0 prerelease precedence.
func Compare(left, right string) (int, error) {
	a := strings.SplitN(Normalize(left), "+", 2)[0]
	b := strings.SplitN(Normalize(right), "+", 2)[0]
	aParts := strings.SplitN(a, "-", 2)
	bParts := strings.SplitN(b, "-", 2)
	aCore, err := parseCore(aParts[0])
	if err != nil {
		return 0, fmt.Errorf("invalid version %q: %w", left, err)
	}
	bCore, err := parseCore(bParts[0])
	if err != nil {
		return 0, fmt.Errorf("invalid version %q: %w", right, err)
	}

	length := len(aCore)
	if len(bCore) > length {
		length = len(bCore)
	}
	for index := 0; index < length; index++ {
		var aValue, bValue int
		if index < len(aCore) {
			aValue = aCore[index]
		}
		if index < len(bCore) {
			bValue = bCore[index]
		}
		if aValue < bValue {
			return -1, nil
		}
		if aValue > bValue {
			return 1, nil
		}
	}

	aHasPre := len(aParts) > 1
	bHasPre := len(bParts) > 1
	if !aHasPre && !bHasPre {
		return 0, nil
	}
	if !aHasPre {
		return 1, nil
	}
	if !bHasPre {
		return -1, nil
	}
	return comparePrerelease(aParts[1], bParts[1]), nil
}

func comparePrerelease(left, right string) int {
	aIDs := strings.Split(left, ".")
	bIDs := strings.Split(right, ".")
	limit := len(aIDs)
	if len(bIDs) < limit {
		limit = len(bIDs)
	}
	for i := 0; i < limit; i++ {
		aID, bID := aIDs[i], bIDs[i]
		if aID == bID {
			continue
		}
		aNum, aIsNum := parseUint(aID)
		bNum, bIsNum := parseUint(bID)
		switch {
		case aIsNum && bIsNum:
			if aNum < bNum {
				return -1
			}
			return 1
		case aIsNum && !bIsNum:
			return -1
		case !aIsNum && bIsNum:
			return 1
		default:
			return strings.Compare(aID, bID)
		}
	}
	if len(aIDs) < len(bIDs) {
		return -1
	}
	if len(aIDs) > len(bIDs) {
		return 1
	}
	return 0
}

func parseUint(value string) (uint64, bool) {
	if value == "" {
		return 0, false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

func hasEmptySegment(value string) bool {
	if value == "" {
		return true
	}
	for _, seg := range strings.Split(value, ".") {
		if seg == "" {
			return true
		}
	}
	return false
}

func parseCore(value string) ([]int, error) {
	parts := strings.Split(value, ".")
	result := make([]int, 0, len(parts))
	for _, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil || number < 0 {
			return nil, fmt.Errorf("bad component %q", part)
		}
		result = append(result, number)
	}
	return result, nil
}
