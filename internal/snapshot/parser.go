package snapshot

import (
	"strconv"
	"strings"
	"unicode"
)

const (
	maxFileBytes = 2 * 1024 * 1024
	maxFileLines = 50000
	maxWordDiff  = 256 // max tokens per line for O(m*n) LCS word diff
)

// LineKind classifies a single line inside a unified diff hunk.
type LineKind string

// Supported diff line kinds.
const (
	LineContext LineKind = "context"
	LineAdd     LineKind = "add"
	LineDel     LineKind = "del"
)

// WordSpan is a contiguous run of text within a diff line, marked if changed.
type WordSpan struct {
	Text    string `json:"text"`
	Changed bool   `json:"changed,omitempty"`
}

// DiffLine is a single line inside a diff hunk with optional word-level spans.
type DiffLine struct {
	Kind    LineKind   `json:"kind"`
	OldLine int        `json:"oldLine,omitempty"`
	NewLine int        `json:"newLine,omitempty"`
	Text    string     `json:"text"`
	Spans   []WordSpan `json:"spans,omitempty"`
}

// Hunk represents a single @@ ... @@ diff hunk.
type Hunk struct {
	Header   string     `json:"header"`
	OldStart int        `json:"oldStart"`
	OldCount int        `json:"oldCount"`
	NewStart int        `json:"newStart"`
	NewCount int        `json:"newCount"`
	Lines    []DiffLine `json:"lines"`
}

// ParseUnifiedDiff parses `git diff --no-color` output into structured FileChanges
// with hunks and intra-line word-level diff spans.
func ParseUnifiedDiff(raw string) []FileChange {
	files := []FileChange{}
	if strings.TrimSpace(raw) == "" {
		return files
	}

	lines := strings.Split(raw, "\n")
	var current *FileChange
	var currentHunk *Hunk
	oldLine := 0
	newLine := 0
	fileBytes := 0
	fileLines := 0

	flushFile := func() {
		if current == nil {
			return
		}
		if currentHunk != nil {
			attachWordDiffs(currentHunk)
			current.Hunks = append(current.Hunks, *currentHunk)
			currentHunk = nil
		}
		if current.Status == "" {
			current.Status = "M"
		}
		files = append(files, *current)
		current = nil
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flushFile()
			oldPath, newPath := parseDiffGitHeader(line)
			current = &FileChange{
				Path:   newPath,
				Kind:   KindFile,
				Hunks:  []Hunk{},
				Status: "M",
			}
			if oldPath != "" && oldPath != newPath {
				current.OldPath = oldPath
			}
			fileBytes = 0
			fileLines = 0
			continue
		}

		if current == nil {
			continue
		}

		if currentHunk == nil {
			switch {
			case strings.HasPrefix(line, "new file mode "):
				current.Status = "A"
			case strings.HasPrefix(line, "deleted file mode "):
				current.Status = "D"
			case strings.HasPrefix(line, "rename from "):
				current.OldPath = strings.TrimPrefix(line, "rename from ")
				current.Status = "R"
			case strings.HasPrefix(line, "rename to "):
				current.Path = strings.TrimPrefix(line, "rename to ")
				current.Status = "R"
			case strings.HasPrefix(line, "Binary files "), strings.HasPrefix(line, "GIT binary patch"):
				current.Binary = true
			case strings.HasPrefix(line, "@@ "):
				h, ok := parseHunkHeader(line)
				if ok {
					currentHunk = &h
					oldLine = h.OldStart
					newLine = h.NewStart
				}
			}
			continue
		}

		if strings.HasPrefix(line, "@@ ") {
			attachWordDiffs(currentHunk)
			current.Hunks = append(current.Hunks, *currentHunk)
			h, ok := parseHunkHeader(line)
			if ok {
				currentHunk = &h
				oldLine = h.OldStart
				newLine = h.NewStart
			} else {
				currentHunk = nil
			}
			continue
		}

		if strings.HasPrefix(line, `\ No newline at end of file`) {
			continue
		}

		if current.Truncated {
			continue
		}

		fileBytes += len(line)
		fileLines++
		if fileBytes > maxFileBytes || fileLines > maxFileLines {
			current.Truncated = true
			current.Hunks = []Hunk{}
			currentHunk = nil
			continue
		}

		if len(line) == 0 {
			continue
		}

		switch line[0] {
		case '+':
			current.Additions++
			currentHunk.Lines = append(currentHunk.Lines, DiffLine{
				Kind:    LineAdd,
				NewLine: newLine,
				Text:    line[1:],
			})
			newLine++
		case '-':
			current.Deletions++
			currentHunk.Lines = append(currentHunk.Lines, DiffLine{
				Kind:    LineDel,
				OldLine: oldLine,
				Text:    line[1:],
			})
			oldLine++
		case ' ':
			currentHunk.Lines = append(currentHunk.Lines, DiffLine{
				Kind:    LineContext,
				OldLine: oldLine,
				NewLine: newLine,
				Text:    line[1:],
			})
			oldLine++
			newLine++
		}
	}

	flushFile()
	return files
}

func parseDiffGitHeader(line string) (string, string) {
	trimmed := strings.TrimPrefix(line, "diff --git ")
	parts := strings.SplitN(trimmed, " b/", 2)
	if len(parts) != 2 {
		return "", trimmed
	}
	oldPath := strings.TrimPrefix(parts[0], "a/")
	newPath := parts[1]
	return unquoteGitPath(oldPath), unquoteGitPath(newPath)
}

func unquoteGitPath(p string) string {
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if unq, err := strconv.Unquote(p); err == nil {
			return unq
		}
	}
	return p
}

func parseHunkHeader(line string) (Hunk, bool) {
	// Format: @@ -oldStart[,oldCount] +newStart[,newCount] @@[ optional context]
	endIdx := strings.Index(line[3:], " @@")
	if endIdx < 0 {
		return Hunk{}, false
	}
	meta := line[3 : 3+endIdx]
	fields := strings.Fields(meta)
	if len(fields) < 2 {
		return Hunk{}, false
	}

	oldStart, oldCount, okOld := parseRange(strings.TrimPrefix(fields[0], "-"))
	newStart, newCount, okNew := parseRange(strings.TrimPrefix(fields[1], "+"))
	if !okOld || !okNew {
		return Hunk{}, false
	}

	return Hunk{
		Header:   line,
		OldStart: oldStart,
		OldCount: oldCount,
		NewStart: newStart,
		NewCount: newCount,
		Lines:    []DiffLine{},
	}, true
}

func parseRange(spec string) (int, int, bool) {
	parts := strings.SplitN(spec, ",", 2)
	start, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	count := 1
	if len(parts) == 2 {
		c, err := strconv.Atoi(parts[1])
		if err != nil {
			return 0, 0, false
		}
		count = c
	}
	return start, count, true
}

// attachWordDiffs pairs adjacent deletion and addition blocks within a hunk
// and computes intra-line word-level spans.
func attachWordDiffs(h *Hunk) {
	lines := h.Lines
	n := len(lines)
	i := 0
	for i < n {
		if lines[i].Kind != LineDel {
			i++
			continue
		}
		delStart := i
		for i < n && lines[i].Kind == LineDel {
			i++
		}
		delEnd := i

		addStart := i
		for i < n && lines[i].Kind == LineAdd {
			i++
		}
		addEnd := i

		pairCount := min(delEnd-delStart, addEnd-addStart)
		for k := range pairCount {
			oldSpans, newSpans := computeWordDiff(lines[delStart+k].Text, lines[addStart+k].Text)
			lines[delStart+k].Spans = oldSpans
			lines[addStart+k].Spans = newSpans
		}
	}
}

// computeWordDiff calculates changed word spans between two paired lines using token LCS.
func computeWordDiff(oldText, newText string) ([]WordSpan, []WordSpan) {
	oldTokens := tokenizeWords(oldText)
	newTokens := tokenizeWords(newText)

	if len(oldTokens) == 0 && len(newTokens) == 0 {
		return nil, nil
	}
	if len(oldTokens) > maxWordDiff || len(newTokens) > maxWordDiff {
		return []WordSpan{{Text: oldText, Changed: true}}, []WordSpan{{Text: newText, Changed: true}}
	}

	m, n := len(oldTokens), len(newTokens)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if oldTokens[i] == newTokens[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	oldSpans := []WordSpan{}
	newSpans := []WordSpan{}
	i, j := 0, 0
	for i < m && j < n {
		switch {
		case oldTokens[i] == newTokens[j]:
			oldSpans = appendSpan(oldSpans, oldTokens[i], false)
			newSpans = appendSpan(newSpans, newTokens[j], false)
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			oldSpans = appendSpan(oldSpans, oldTokens[i], true)
			i++
		default:
			newSpans = appendSpan(newSpans, newTokens[j], true)
			j++
		}
	}
	for i < m {
		oldSpans = appendSpan(oldSpans, oldTokens[i], true)
		i++
	}
	for j < n {
		newSpans = appendSpan(newSpans, newTokens[j], true)
		j++
	}

	return oldSpans, newSpans
}

func appendSpan(spans []WordSpan, text string, changed bool) []WordSpan {
	if len(spans) > 0 && spans[len(spans)-1].Changed == changed {
		spans[len(spans)-1].Text += text
		return spans
	}
	return append(spans, WordSpan{Text: text, Changed: changed})
}

func tokenizeWords(s string) []string {
	tokens := []string{}
	if s == "" {
		return tokens
	}

	runes := []rune(s)
	start := 0
	kind := runeKind(runes[0])

	for i := 1; i < len(runes); i++ {
		k := runeKind(runes[i])
		// Keep punctuation as individual tokens so syntax symbols diff cleanly.
		if k != kind || k == 2 {
			tokens = append(tokens, string(runes[start:i]))
			start = i
			kind = k
		}
	}
	tokens = append(tokens, string(runes[start:]))
	return tokens
}

func runeKind(r rune) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
		return 1
	default:
		return 2
	}
}
