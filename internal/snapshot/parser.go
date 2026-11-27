package snapshot

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
	Kind      LineKind   `json:"kind"`
	OldLine   int        `json:"oldLine,omitempty"`
	NewLine   int        `json:"newLine,omitempty"`
	Text      string     `json:"text"`
	NoNewline bool       `json:"noNewline,omitempty"`
	Spans     []WordSpan `json:"spans,omitempty"`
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
	if strings.TrimSpace(raw) == "" {
		return []FileChange{}
	}
	files, _ := ParseUnifiedDiffReader(strings.NewReader(raw))
	return files
}

// ParseUnifiedDiffReader streams `git diff --no-color` output from r into structured FileChanges
// without buffering the entire raw diff in memory.
func ParseUnifiedDiffReader(r io.Reader) ([]FileChange, error) {
	files := []FileChange{}
	br := bufio.NewReaderSize(r, 64*1024)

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

	processLine := func(line string) {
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
			return
		}

		if current == nil {
			return
		}

		if current.Truncated {
			return
		}

		if currentHunk == nil {
			switch {
			case strings.HasPrefix(line, "new file mode "):
				current.Status = "A"
				applyModeKind(current, strings.TrimPrefix(line, "new file mode "))
			case strings.HasPrefix(line, "deleted file mode "):
				current.Status = "D"
				applyModeKind(current, strings.TrimPrefix(line, "deleted file mode "))
			case strings.HasPrefix(line, "old mode "):
				applyModeKind(current, strings.TrimPrefix(line, "old mode "))
			case strings.HasPrefix(line, "new mode "):
				applyModeKind(current, strings.TrimPrefix(line, "new mode "))
			case strings.HasPrefix(line, "rename from "):
				current.OldPath = unquoteGitPath(strings.TrimPrefix(line, "rename from "))
				current.Status = "R"
			case strings.HasPrefix(line, "rename to "):
				current.Path = unquoteGitPath(strings.TrimPrefix(line, "rename to "))
				current.Status = "R"
			case strings.HasPrefix(line, "--- "):
				rawOld := strings.TrimPrefix(line, "--- ")
				if rawOld != "/dev/null" {
					p := strings.TrimPrefix(unquoteGitPath(rawOld), "a/")
					if p != "" && current.Status == "R" && current.OldPath == "" {
						current.OldPath = p
					}
				}
			case strings.HasPrefix(line, "+++ "):
				rawNew := strings.TrimPrefix(line, "+++ ")
				if rawNew != "/dev/null" {
					p := strings.TrimPrefix(unquoteGitPath(rawNew), "b/")
					if p != "" {
						current.Path = p
					}
				}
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
			return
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
			return
		}

		if strings.HasPrefix(line, `\ No newline at end of file`) {
			if len(currentHunk.Lines) > 0 {
				currentHunk.Lines[len(currentHunk.Lines)-1].NoNewline = true
			}
			return
		}

		fileBytes += len(line)
		fileLines++
		if fileBytes > maxFileBytes || fileLines > maxFileLines {
			current.Truncated = true
			current.Hunks = []Hunk{}
			currentHunk = nil
			return
		}

		if len(line) == 0 {
			return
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

	for {
		line, err := br.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line != "" || err == nil {
			processLine(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
	}

	flushFile()
	return files, nil
}

func applyModeKind(fc *FileChange, modeStr string) {
	mode := strings.TrimSpace(modeStr)
	switch mode {
	case "120000":
		fc.Kind = KindSymlink
	case "160000":
		fc.Kind = KindSubmodule
	}
}

func parseDiffGitHeader(line string) (string, string) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(line, "diff --git "))
	if trimmed == "" {
		return "", ""
	}

	if trimmed[0] == '"' {
		first, rest, ok := nextGitHeaderToken(trimmed)
		if ok {
			restTrim := strings.TrimSpace(rest)
			second := restTrim
			if strings.HasPrefix(restTrim, `"`) {
				if parsed, _, ok2 := nextGitHeaderToken(restTrim); ok2 {
					second = parsed
				}
			}
			oldPath := strings.TrimPrefix(unquoteGitPath(first), "a/")
			newPath := strings.TrimPrefix(unquoteGitPath(second), "b/")
			if oldPath != "" && newPath != "" {
				return oldPath, newPath
			}
		}
	} else if strings.HasPrefix(trimmed, "a/") {
		// Fast-path symmetric unquoted non-rename paths (including paths containing " b/" or spaces).
		if len(trimmed)%2 == 1 {
			mid := len(trimmed) / 2
			if trimmed[mid] == ' ' && strings.HasPrefix(trimmed[mid+1:], "b/") && trimmed[2:mid] == trimmed[mid+3:] {
				p := trimmed[2:mid]
				return p, p
			}
		}
	}

	parts := strings.SplitN(trimmed, " b/", 2)
	if len(parts) != 2 {
		return "", unquoteGitPath(trimmed)
	}
	oldPath := strings.TrimPrefix(unquoteGitPath(strings.TrimSpace(parts[0])), "a/")
	newPath := unquoteGitPath(strings.TrimSpace(parts[1]))
	return oldPath, newPath
}

func nextGitHeaderToken(s string) (token string, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	if s[0] == '"' {
		escaped := false
		for i := 1; i < len(s); i++ {
			c := s[i]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				return s[:i+1], s[i+1:], true
			}
		}
		return "", "", false
	}
	idx := strings.IndexByte(s, ' ')
	if idx < 0 {
		return s, "", true
	}
	// If unquoted paths themselves contain spaces, look for the exact " b/" separator instead.
	if sep := strings.Index(s, " b/"); sep >= 0 && strings.HasPrefix(s, "a/") {
		return s[:sep], s[sep+1:], true
	}
	return s[:idx], s[idx+1:], true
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

// computeWordDiff calculates changed word spans between two paired lines using token LCS
// with prefix/suffix trimming and a single flat uint16 DP buffer.
func computeWordDiff(oldText, newText string) ([]WordSpan, []WordSpan) {
	oldTokens := tokenizeWords(oldText)
	newTokens := tokenizeWords(newText)

	if len(oldTokens) == 0 && len(newTokens) == 0 {
		return nil, nil
	}

	prefixLen := 0
	minLen := min(len(oldTokens), len(newTokens))
	for prefixLen < minLen && oldTokens[prefixLen] == newTokens[prefixLen] {
		prefixLen++
	}
	oldRem := oldTokens[prefixLen:]
	newRem := newTokens[prefixLen:]

	suffixLen := 0
	remMin := min(len(oldRem), len(newRem))
	for suffixLen < remMin && oldRem[len(oldRem)-1-suffixLen] == newRem[len(newRem)-1-suffixLen] {
		suffixLen++
	}
	oldMid := oldRem[:len(oldRem)-suffixLen]
	newMid := newRem[:len(newRem)-suffixLen]
	oldSuffix := oldRem[len(oldRem)-suffixLen:]
	newSuffix := newRem[len(newRem)-suffixLen:]

	var oldAcc, newAcc spanAccumulator
	for i := range prefixLen {
		oldAcc.add(oldTokens[i], false)
		newAcc.add(newTokens[i], false)
	}

	m, n := len(oldMid), len(newMid)
	if m > maxWordDiff || n > maxWordDiff {
		for _, tok := range oldMid {
			oldAcc.add(tok, true)
		}
		for _, tok := range newMid {
			newAcc.add(tok, true)
		}
	} else if m > 0 || n > 0 {
		stride := n + 1
		dp := make([]uint16, (m+1)*stride)
		for i := m - 1; i >= 0; i-- {
			row := i * stride
			nextRow := (i + 1) * stride
			for j := n - 1; j >= 0; j-- {
				switch {
				case oldMid[i] == newMid[j]:
					dp[row+j] = dp[nextRow+j+1] + 1
				case dp[nextRow+j] >= dp[row+j+1]:
					dp[row+j] = dp[nextRow+j]
				default:
					dp[row+j] = dp[row+j+1]
				}
			}
		}

		i, j := 0, 0
		for i < m && j < n {
			row := i * stride
			nextRow := (i + 1) * stride
			switch {
			case oldMid[i] == newMid[j]:
				oldAcc.add(oldMid[i], false)
				newAcc.add(newMid[j], false)
				i++
				j++
			case dp[nextRow+j] >= dp[row+j+1]:
				oldAcc.add(oldMid[i], true)
				i++
			default:
				newAcc.add(newMid[j], true)
				j++
			}
		}
		for i < m {
			oldAcc.add(oldMid[i], true)
			i++
		}
		for j < n {
			newAcc.add(newMid[j], true)
			j++
		}
	}

	for _, tok := range oldSuffix {
		oldAcc.add(tok, false)
	}
	for _, tok := range newSuffix {
		newAcc.add(tok, false)
	}

	return oldAcc.finish(), newAcc.finish()
}

type spanAccumulator struct {
	spans   []WordSpan
	hasOpen bool
	changed bool
	buf     strings.Builder
}

func (a *spanAccumulator) add(text string, changed bool) {
	if text == "" {
		return
	}
	if !a.hasOpen {
		a.hasOpen = true
		a.changed = changed
		a.buf.WriteString(text)
		return
	}
	if a.changed == changed {
		a.buf.WriteString(text)
		return
	}
	a.spans = append(a.spans, WordSpan{Text: a.buf.String(), Changed: a.changed})
	a.buf.Reset()
	a.changed = changed
	a.buf.WriteString(text)
}

func (a *spanAccumulator) finish() []WordSpan {
	if a.hasOpen {
		a.spans = append(a.spans, WordSpan{Text: a.buf.String(), Changed: a.changed})
	}
	return a.spans
}

func tokenizeWords(s string) []string {
	if s == "" {
		return []string{}
	}
	tokens := make([]string, 0, min(len(s), 64))
	r0, size := utf8.DecodeRuneInString(s)
	start := 0
	kind := runeKind(r0)
	pos := size

	for pos < len(s) {
		r, sz := utf8.DecodeRuneInString(s[pos:])
		k := runeKind(r)
		// Keep punctuation as individual tokens so syntax symbols diff cleanly.
		if k != kind || k == 2 {
			tokens = append(tokens, s[start:pos])
			start = pos
			kind = k
		}
		pos += sz
	}
	tokens = append(tokens, s[start:])
	return tokens
}

func runeKind(r rune) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
		// Split CJK characters individually so unspaced prose gets character-level word diffs.
		return 2
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
		return 1
	default:
		return 2
	}
}
