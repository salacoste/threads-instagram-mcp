package installer

import (
	"fmt"
	"strconv"
	"strings"
)

// mergeCodexTOML validates existing TOML content, preserves all unrelated top-level keys,
// comments, and sibling sections, and inserts or replaces [mcp_servers.threads-instagram-mcp].
func mergeCodexTOML(existing, binary string, args []string) (string, error) {
	normalized := strings.ReplaceAll(existing, "\r\n", "\n")
	if strings.TrimSpace(normalized) != "" {
		if err := validateTOML(normalized); err != nil {
			return "", fmt.Errorf("%w: invalid TOML: %v", ErrInvalidConfig, err)
		}
	}

	sectionBlock := renderCodexSection(binary, args)
	if strings.TrimSpace(normalized) == "" {
		return sectionBlock + "\n", nil
	}

	lines := strings.Split(normalized, "\n")
	// Strip a single trailing empty element produced by Split on trailing newline.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	startIdx := -1
	endIdx := len(lines)
	for i, line := range lines {
		header, isHeader := parseTOMLHeaderLine(line)
		if !isHeader {
			continue
		}
		if startIdx == -1 {
			if isTargetCodexHeader(header) {
				startIdx = i
			}
		} else {
			endIdx = i
			break
		}
	}

	blockLines := strings.Split(sectionBlock, "\n")

	var out []string
	if startIdx >= 0 {
		out = append(out, lines[:startIdx]...)
		out = append(out, blockLines...)
		if endIdx < len(lines) {
			// Ensure a blank separator line before the next section header.
			out = append(out, "")
			out = append(out, lines[endIdx:]...)
		}
	} else {
		out = append(out, lines...)
		// Trim trailing blank lines so we add exactly one separator blank line.
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, blockLines...)
	}

	result := strings.Join(out, "\n") + "\n"
	if err := validateTOML(result); err != nil {
		return "", fmt.Errorf("%w: generated invalid TOML: %v", ErrInvalidConfig, err)
	}
	return result, nil
}

func renderCodexSection(binary string, args []string) string {
	quotedArgs := make([]string, len(args))
	for i, a := range args {
		quotedArgs[i] = strconv.Quote(a)
	}
	return fmt.Sprintf(
		"[mcp_servers.%s]\ncommand = %s\nargs = [%s]",
		ServerName,
		strconv.Quote(binary),
		strings.Join(quotedArgs, ", "),
	)
}

func isTargetCodexHeader(header string) bool {
	parts := splitTOMLKeyPath(header)
	if len(parts) != 2 {
		return false
	}
	return parts[0] == "mcp_servers" && parts[1] == ServerName
}

func parseTOMLHeaderLine(line string) (string, bool) {
	cleaned := strings.TrimSpace(stripTOMLComment(line))
	if !strings.HasPrefix(cleaned, "[") {
		return "", false
	}
	if strings.HasPrefix(cleaned, "[[") && strings.HasSuffix(cleaned, "]]") {
		return strings.TrimSpace(cleaned[2 : len(cleaned)-2]), true
	}
	if strings.HasSuffix(cleaned, "]") {
		return strings.TrimSpace(cleaned[1 : len(cleaned)-1]), true
	}
	return "", false
}

// validateTOML performs structural syntax validation on TOML config content so corrupt files
// are cleanly rejected rather than overwritten.
func validateTOML(raw string) error {
	lines := strings.Split(raw, "\n")
	bracketDepth := 0
	braceDepth := 0
	inMultiBasic := false
	inMultiLiteral := false

	for idx, line := range lines {
		lineNo := idx + 1

		if inMultiBasic {
			if strings.Contains(line, `"""`) {
				inMultiBasic = false
			}
			continue
		}
		if inMultiLiteral {
			if strings.Contains(line, `'''`) {
				inMultiLiteral = false
			}
			continue
		}

		if bracketDepth > 0 || braceDepth > 0 {
			cleaned, err := scanTOMLValueFragment(line, &bracketDepth, &braceDepth, &inMultiBasic, &inMultiLiteral)
			if err != nil {
				return fmt.Errorf("line %d: %w", lineNo, err)
			}
			_ = cleaned
			continue
		}

		cleaned := strings.TrimSpace(stripTOMLComment(line))
		if cleaned == "" {
			continue
		}

		if strings.HasPrefix(cleaned, "[") {
			if err := validateTOMLTableHeader(cleaned); err != nil {
				return fmt.Errorf("line %d: %w", lineNo, err)
			}
			continue
		}

		k, v, ok := splitKeyValue(cleaned)
		if !ok {
			return fmt.Errorf("line %d: expected key = value or [table] header", lineNo)
		}
		if err := validateTOMLKeyPath(k); err != nil {
			return fmt.Errorf("line %d: %w", lineNo, err)
		}
		valStr := strings.TrimSpace(v)
		if valStr == "" {
			return fmt.Errorf("line %d: missing value for key %q", lineNo, k)
		}
		if _, err := scanTOMLValueFragment(valStr, &bracketDepth, &braceDepth, &inMultiBasic, &inMultiLiteral); err != nil {
			return fmt.Errorf("line %d: %w", lineNo, err)
		}
	}

	if inMultiBasic || inMultiLiteral {
		return fmt.Errorf("unterminated multiline string")
	}
	if bracketDepth != 0 {
		return fmt.Errorf("unbalanced array brackets")
	}
	if braceDepth != 0 {
		return fmt.Errorf("unbalanced inline table braces")
	}
	return nil
}

func validateTOMLTableHeader(cleaned string) error {
	var inner string
	switch {
	case strings.HasPrefix(cleaned, "[["):
		if !strings.HasSuffix(cleaned, "]]") || len(cleaned) < 5 {
			return fmt.Errorf("unterminated array table header")
		}
		inner = strings.TrimSpace(cleaned[2 : len(cleaned)-2])
	default:
		if !strings.HasSuffix(cleaned, "]") || len(cleaned) < 3 {
			return fmt.Errorf("unterminated table header")
		}
		inner = strings.TrimSpace(cleaned[1 : len(cleaned)-1])
	}
	if inner == "" {
		return fmt.Errorf("empty table header")
	}
	return validateTOMLKeyPath(inner)
}

func validateTOMLKeyPath(path string) error {
	parts := splitTOMLKeyPath(path)
	if len(parts) == 0 {
		return fmt.Errorf("empty key")
	}
	for _, p := range parts {
		if p == "" {
			return fmt.Errorf("empty key segment in %q", path)
		}
	}
	// Verify no unclosed quotes in raw path.
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(path); i++ {
		c := path[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			escaped = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '\'' && !inDouble {
			inSingle = !inSingle
		}
	}
	if inDouble || inSingle {
		return fmt.Errorf("unterminated quote in key %q", path)
	}
	return nil
}

func splitTOMLKeyPath(path string) []string {
	var parts []string
	var cur strings.Builder
	inDouble := false
	inSingle := false
	escaped := false

	flush := func() {
		seg := strings.TrimSpace(cur.String())
		if len(seg) >= 2 && ((seg[0] == '"' && seg[len(seg)-1] == '"') || (seg[0] == '\'' && seg[len(seg)-1] == '\'')) {
			seg = seg[1 : len(seg)-1]
		}
		parts = append(parts, seg)
		cur.Reset()
	}

	for i := 0; i < len(path); i++ {
		c := path[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			cur.WriteByte(c)
			escaped = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(c)
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(c)
			continue
		}
		if c == '.' && !inDouble && !inSingle {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return parts
}

func splitKeyValue(line string) (string, string, bool) {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			escaped = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '=' && !inDouble && !inSingle {
			return strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:]), true
		}
	}
	return "", "", false
}

func scanTOMLValueFragment(s string, bracketDepth, braceDepth *int, inMultiBasic, inMultiLiteral *bool) (string, error) {
	inDouble := false
	inSingle := false
	escaped := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}

		if c == '#' {
			return s[:i], nil
		}
		if c == '"' {
			if i+2 < len(s) && s[i+1] == '"' && s[i+2] == '"' {
				rest := s[i+3:]
				if end := strings.Index(rest, `"""`); end >= 0 {
					i += 3 + end + 2
					continue
				}
				*inMultiBasic = true
				return s, nil
			}
			inDouble = true
			continue
		}
		if c == '\'' {
			if i+2 < len(s) && s[i+1] == '\'' && s[i+2] == '\'' {
				rest := s[i+3:]
				if end := strings.Index(rest, `'''`); end >= 0 {
					i += 3 + end + 2
					continue
				}
				*inMultiLiteral = true
				return s, nil
			}
			inSingle = true
			continue
		}
		switch c {
		case '[':
			*bracketDepth++
		case ']':
			*bracketDepth--
			if *bracketDepth < 0 {
				return "", fmt.Errorf("unexpected ']'")
			}
		case '{':
			*braceDepth++
		case '}':
			*braceDepth--
			if *braceDepth < 0 {
				return "", fmt.Errorf("unexpected '}'")
			}
		}
	}

	if inDouble || inSingle {
		return "", fmt.Errorf("unterminated string literal")
	}
	return s, nil
}

func stripTOMLComment(line string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			escaped = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '#' && !inDouble && !inSingle {
			return line[:i]
		}
	}
	return line
}
