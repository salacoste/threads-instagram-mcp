package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

type fencedBlock struct {
	lang    string
	content string
}

type mdSection struct {
	level   int
	heading string
	slug    string
	body    string
}

var htmlAnchorRe = regexp.MustCompile(`(?i)<a\s+(?:id|name)=["']([^"']+)["']`)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", wd)
		}
		dir = parent
	}
}

func readRepoFile(t *testing.T, root, rel string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// onboardingDocFiles returns all onboarding Markdown files checked by doc parity/link/flag tests.
func onboardingDocFiles(t *testing.T, root string) []string {
	t.Helper()
	files := []string{"README.md", "README.ru.md"}
	entries, err := os.ReadDir(filepath.Join(root, "docs"))
	if err != nil {
		t.Fatalf("readdir docs: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		files = append(files, filepath.ToSlash(filepath.Join("docs", e.Name())))
	}
	chatgpt := "docs/clients/chatgpt-remote.md"
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(chatgpt))); err == nil {
		files = append(files, chatgpt)
	}
	return files
}

func parseFencedBlocks(md string) []fencedBlock {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var blocks []fencedBlock
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	lang := ""
	var buf []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if fc, fl, rest, ok := parseFenceOpen(trimmed); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				lang = strings.ToLower(strings.TrimSpace(rest))
				if idx := strings.IndexAny(lang, " \t"); idx >= 0 {
					lang = lang[:idx]
				}
				buf = buf[:0]
			}
			continue
		}
		if isFenceClose(trimmed, fenceChar, fenceLen) {
			blocks = append(blocks, fencedBlock{
				lang:    lang,
				content: strings.TrimSpace(strings.Join(buf, "\n")),
			})
			inFence = false
			fenceChar = 0
			fenceLen = 0
			lang = ""
			buf = nil
			continue
		}
		buf = append(buf, line)
	}
	return blocks
}

func parseFenceOpen(trimmed string) (byte, int, string, bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	rest := trimmed[n:]
	if ch == '`' && strings.ContainsRune(rest, '`') {
		return 0, 0, "", false
	}
	return ch, n, rest, true
}

func isFenceClose(trimmed string, ch byte, minLen int) bool {
	if len(trimmed) < minLen {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	return n >= minLen && strings.TrimSpace(trimmed[n:]) == ""
}

func parseH2Sections(md string) []mdSection {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var sections []mdSection
	var cur *mdSection
	var body []string
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	flush := func() {
		if cur != nil {
			cur.body = strings.Join(body, "\n")
			sections = append(sections, *cur)
		}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if fc, fl, _, ok := parseFenceOpen(trimmed); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				if cur != nil {
					body = append(body, line)
				}
				continue
			}
		} else {
			if isFenceClose(trimmed, fenceChar, fenceLen) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			if cur != nil {
				body = append(body, line)
			}
			continue
		}

		if strings.HasPrefix(line, "## ") {
			flush()
			heading := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			cur = &mdSection{
				level:   2,
				heading: heading,
				slug:    githubSlug(heading),
			}
			body = body[:0]
			continue
		}
		if cur != nil {
			body = append(body, line)
		}
	}
	flush()
	return sections
}

func collectAnchors(md string) map[string]bool {
	anchors := make(map[string]bool)
	counts := make(map[string]int)
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if fc, fl, _, ok := parseFenceOpen(trimmed); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				continue
			}
		} else {
			if isFenceClose(trimmed, fenceChar, fenceLen) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}

		for _, m := range htmlAnchorRe.FindAllStringSubmatch(line, -1) {
			if len(m) > 1 && m[1] != "" {
				anchors[m[1]] = true
			}
		}

		if level, title, ok := parseHeadingLine(line); ok && level >= 1 && level <= 6 {
			base := githubSlug(title)
			if base == "" {
				continue
			}
			n := counts[base]
			counts[base] = n + 1
			if n == 0 {
				anchors[base] = true
			} else {
				anchors[base+"-"+itoa(n)] = true
			}
		}
	}
	return anchors
}

func parseHeadingLine(line string) (int, string, bool) {
	if !strings.HasPrefix(line, "#") {
		return 0, "", false
	}
	lvl := 0
	for lvl < len(line) && line[lvl] == '#' {
		lvl++
	}
	if lvl == 0 || lvl > 6 || lvl >= len(line) || line[lvl] != ' ' {
		return 0, "", false
	}
	title := strings.TrimSpace(line[lvl+1:])
	title = strings.TrimRight(title, "#")
	title = strings.TrimSpace(title)
	return lvl, title, title != ""
}

func githubSlug(heading string) string {
	// Strip inline code backticks and basic markdown link wrappers before slugifying.
	s := strings.ReplaceAll(heading, "`", "")
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func stripFencedCodeAndInlineCode(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var kept []string
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if fc, fl, _, ok := parseFenceOpen(trimmed); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				continue
			}
			kept = append(kept, stripInlineCode(line))
			continue
		}
		if isFenceClose(trimmed, fenceChar, fenceLen) {
			inFence = false
			fenceChar = 0
			fenceLen = 0
		}
	}
	return strings.Join(kept, "\n")
}

func stripInlineCode(line string) string {
	var b strings.Builder
	inCode := false
	for i := 0; i < len(line); i++ {
		if line[i] == '`' {
			inCode = !inCode
			continue
		}
		if !inCode {
			b.WriteByte(line[i])
		}
	}
	return b.String()
}
