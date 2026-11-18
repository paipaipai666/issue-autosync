package config

import (
	"fmt"
	"strings"
	"unicode"
)

// StripJSONC removes // line comments, /* block comments */, and trailing commas from JSONC input
// while preserving newline positions for accurate syntax error reporting.
func StripJSONC(input []byte) []byte {
	noComments := stripComments(input)
	return stripTrailingCommas(noComments)
}

func stripComments(input []byte) []byte {
	out := make([]byte, len(input))
	inString := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(input); i++ {
		c := input[i]
		if inLineComment {
			if c == '\n' || c == '\r' {
				inLineComment = false
				out[i] = c
			} else {
				out[i] = ' '
			}
			continue
		}
		if inBlockComment {
			if c == '*' && i+1 < len(input) && input[i+1] == '/' {
				out[i] = ' '
				out[i+1] = ' '
				i++
				inBlockComment = false
				continue
			}
			if c == '\n' || c == '\r' {
				out[i] = c
			} else {
				out[i] = ' '
			}
			continue
		}
		if inString {
			out[i] = c
			if c == '\\' && i+1 < len(input) {
				i++
				out[i] = input[i]
			} else if c == '"' {
				inString = false
			}
			continue
		}

		if c == '"' {
			inString = true
			out[i] = c
			continue
		}
		if c == '/' && i+1 < len(input) {
			if input[i+1] == '/' {
				inLineComment = true
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
			if input[i+1] == '*' {
				inBlockComment = true
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
		}
		out[i] = c
	}
	return out
}

func stripTrailingCommas(input []byte) []byte {
	out := make([]byte, len(input))
	copy(out, input)
	inString := false

	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			if c == '\\' && i+1 < len(out) {
				i++
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == ',' {
			for j := i + 1; j < len(out); j++ {
				next := out[j]
				if next == ' ' || next == '\t' || next == '\r' || next == '\n' {
					continue
				}
				if next == ']' || next == '}' {
					out[i] = ' '
				}
				break
			}
		}
	}
	return out
}

// SplitArgs splits a command-line argument string while respecting single quotes,
// double quotes, and backslash escapes.
func SplitArgs(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}

	var args []string
	var current strings.Builder
	hasToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			} else {
				current.WriteByte(c)
			}
		case inDouble:
			if c == '"' {
				inDouble = false
			} else if c == '\\' && i+1 < len(raw) {
				next := raw[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					current.WriteByte(next)
					i++
				} else {
					current.WriteByte(c)
				}
			} else {
				current.WriteByte(c)
			}
		default:
			if unicode.IsSpace(rune(c)) {
				if hasToken {
					args = append(args, current.String())
					current.Reset()
					hasToken = false
				}
				continue
			}
			hasToken = true
			switch c {
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '\\':
				if i+1 >= len(raw) {
					return nil, fmt.Errorf("dangling escape in args %q", raw)
				}
				i++
				current.WriteByte(raw[i])
			default:
				current.WriteByte(c)
			}
		}
	}

	if inSingle || inDouble {
		return nil, fmt.Errorf("unterminated quote in args %q", raw)
	}
	if hasToken {
		args = append(args, current.String())
	}
	return args, nil
}
