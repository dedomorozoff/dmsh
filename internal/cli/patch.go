package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var hunkHeader = regexp.MustCompile(`^@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@`)

// filePatch is one file section of a unified diff.
type filePatch struct {
	Path  string
	Patch string
}

// splitFilePatches splits a multi-file unified diff on `--- a/...` headers.
// `+++ b/...` sets the target path; `a/` and `b/` prefixes are stripped.
func splitFilePatches(patch string) []filePatch {
	lines := strings.Split(patch, "\n")
	var sections []filePatch
	cur := -1
	for _, line := range lines {
		if strings.HasPrefix(line, "--- ") {
			sections = append(sections, filePatch{Path: extractPatchPath(line[4:])})
			cur = len(sections) - 1
			continue
		}
		if cur < 0 {
			continue
		}
		if strings.HasPrefix(line, "+++ ") {
			if p := extractPatchPath(line[4:]); p != "" {
				sections[cur].Path = p
			}
			continue
		}
		sections[cur].Patch += line + "\n"
	}
	return sections
}

func extractPatchPath(s string) string {
	s = strings.TrimSpace(s)
	if s == "/dev/null" {
		return ""
	}
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	if strings.HasPrefix(s, "a/") || strings.HasPrefix(s, "b/") {
		s = s[2:]
	}
	return s
}

// applyUnifiedPatch применяет unified diff к одному файлу. Поддерживает
// контекстные строки, `---/+++`, `\ No newline at end of file`. Несовпадение
// контекста/удаления — ошибка, чтобы патч не «применился» вслепую.
func applyUnifiedPatch(original, patch string) (string, error) {
	src := strings.Split(original, "\n")
	patchLines := strings.Split(patch, "\n")
	var out []string
	left := 0

	for _, line := range patchLines {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			continue
		}
		if strings.HasPrefix(line, `\`) { // `\ No newline at end of file`
			continue
		}
		if m := hunkHeader.FindStringSubmatch(line); m != nil {
			fromLine, _ := strconv.Atoi(m[1])
			target := fromLine - 1
			if target < 0 {
				target = 0
			}
			for left < target && left < len(src) {
				out = append(out, src[left])
				left++
			}
			continue
		}
		switch line[0] {
		case '+':
			out = append(out, line[1:])
		case '-':
			if left >= len(src) {
				return "", fmt.Errorf("patch removes beyond end of file")
			}
			if src[left] != line[1:] {
				return "", fmt.Errorf("patch context mismatch at line %d: have %q, patch says remove %q", left+1, src[left], line[1:])
			}
			left++
		case ' ':
			if left >= len(src) {
				return "", fmt.Errorf("patch context beyond end of file")
			}
			if src[left] != line[1:] {
				return "", fmt.Errorf("patch context mismatch at line %d: have %q, patch says context %q", left+1, src[left], line[1:])
			}
			out = append(out, src[left])
			left++
		default:
			// Unknown leading char: ignore (some tools add prose); strict would fail.
			continue
		}
	}
	for left < len(src) {
		out = append(out, src[left])
		left++
	}
	return strings.Join(out, "\n"), nil
}
