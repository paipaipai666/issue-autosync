package version

import (
	"fmt"
	"strconv"
	"strings"
)

func Normalize(value string) string {
	return strings.TrimPrefix(strings.TrimSpace(value), "v")
}

func Compare(left, right string) (int, error) {
	a := Normalize(left)
	b := Normalize(right)
	aParts := strings.Split(a, "-")
	bParts := strings.Split(b, "-")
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

	if len(aParts) == 1 && len(bParts) > 1 {
		return 1, nil
	}
	if len(aParts) > 1 && len(bParts) == 1 {
		return -1, nil
	}
	return 0, nil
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
