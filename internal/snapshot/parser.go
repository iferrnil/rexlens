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

type diffLimits struct {
	maxFiles      int
	maxTotalBytes int
	maxUntracked  int
}

var defaultDiffLimits = diffLimits{
	maxFiles:      1000,
	maxTotalBytes: 32 * 1024 * 1024,
	maxUntracked:  200,
}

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
	files, _, _, err := parseUnifiedDiffReaderWithLimits(r, defaultDiffLimits)
	return files, err
}

func parseUnifiedDiffReaderWithLimits(r io.Reader, limits diffLimits) ([]FileChange, bool, bool, error) {
	p := diffParser{
		limits: limits,
		files:  []FileChange{},
	}
	return p.parse(r)
}

type diffParser struct {
	limits           diffLimits
	files            []FileChange
	cur              *FileChange
	curHunk          *Hunk
	oldLine          int
	newLine          int
	fileBytes        int
	fileLines        int
	totalDiffBytes   int
	summaryTruncated bool
	fileLimitHit     bool
}

func (p *diffParser) parse(r io.Reader) ([]FileChange, bool, bool, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, oversized, eof, err := readLineBounded(br, maxFileBytes)
		if err != nil {
			return nil, false, false, err
		}
		if oversized {
			p.handleOversizedLine()
		} else if line != "" || !eof {
			p.processLine(line)
		}
		if p.fileLimitHit || eof {
			break
		}
	}
	p.flushFile()
	return p.files, p.summaryTruncated, p.fileLimitHit, nil
}

func (p *diffParser) handleOversizedLine() {
	if p.fileLimitHit {
		return
	}
	p.totalDiffBytes += maxFileBytes + 1
	if p.limits.maxTotalBytes > 0 && p.totalDiffBytes > p.limits.maxTotalBytes {
		p.summaryTruncated = true
	}
	if p.cur != nil && !p.cur.Truncated {
		p.cur.Truncated = true
		p.cur.Hunks = []Hunk{}
		p.cur.Additions = 0
		p.cur.Deletions = 0
		p.curHunk = nil
	}
}

func readLineBounded(br *bufio.Reader, maxLen int) (string, bool, bool, error) {
	frag, err := br.ReadSlice('\n')
	if err == nil {
		return strings.TrimRight(string(frag), "\r\n"), false, false, nil
	}
	if errors.Is(err, io.EOF) {
		return strings.TrimRight(string(frag), "\r\n"), false, true, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return "", false, false, err
	}

	var sb strings.Builder
	sb.Grow(min(maxLen, len(frag)*2))
	sb.Write(frag)
	oversized := sb.Len() > maxLen
	for errors.Is(err, bufio.ErrBufferFull) {
		frag, err = br.ReadSlice('\n')
		if !oversized {
			if sb.Len()+len(frag) > maxLen {
				oversized = true
			} else {
				sb.Write(frag)
			}
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", oversized, false, err
	}
	eof := errors.Is(err, io.EOF)
	if oversized {
		return "", true, eof, nil
	}
	return strings.TrimRight(sb.String(), "\r\n"), false, eof, nil
}

func (p *diffParser) flushFile() {
	if p.cur == nil {
		return
	}
	if p.curHunk != nil {
		attachWordDiffs(p.curHunk)
		p.cur.Hunks = append(p.cur.Hunks, *p.curHunk)
		p.curHunk = nil
	}
	if n := len(p.files); n > 0 && p.files[n-1].Path == p.cur.Path && p.files[n-1].Status == "D" && p.cur.Status == "A" {
		prev := &p.files[n-1]
		if prev.OldKind == "" {
			prev.OldKind = prev.Kind
		}
		prev.Status = "T"
		if p.cur.Kind != "" {
			prev.Kind = p.cur.Kind
		}
		prev.Binary = prev.Binary || p.cur.Binary
		prev.Truncated = prev.Truncated || p.cur.Truncated
		if prev.Truncated {
			prev.Additions = 0
			prev.Deletions = 0
			prev.Hunks = []Hunk{}
		} else {
			prev.Additions += p.cur.Additions
			prev.Deletions += p.cur.Deletions
			prev.Hunks = append(prev.Hunks, p.cur.Hunks...)
		}
		p.cur = nil
		return
	}
	p.files = append(p.files, *p.cur)
	p.cur = nil
}

func (p *diffParser) processLine(line string) {
	if strings.HasPrefix(line, "diff --git ") {
		p.flushFile()
		if p.limits.maxFiles > 0 && len(p.files) >= p.limits.maxFiles {
			p.summaryTruncated = true
			p.fileLimitHit = true
			return
		}
		oldPath, newPath := parseDiffGitHeader(line)
		p.cur = &FileChange{
			Path:   newPath,
			Kind:   KindFile,
			Hunks:  []Hunk{},
			Status: "M",
		}
		if oldPath != "" && oldPath != newPath {
			p.cur.OldPath = oldPath
		}
		p.fileBytes = 0
		p.fileLines = 0
		if p.limits.maxTotalBytes > 0 && p.totalDiffBytes > p.limits.maxTotalBytes {
			p.cur.Truncated = true
			p.summaryTruncated = true
		}
		return
	}

	if p.fileLimitHit || p.cur == nil || p.cur.Truncated {
		return
	}
	if p.curHunk == nil {
		p.parseHeaderLine(line)
		return
	}
	p.parseHunkLine(line)
}

func (p *diffParser) parseHeaderLine(line string) {
	if rest, ok := strings.CutPrefix(line, "new file mode "); ok {
		p.cur.Status = "A"
		if k := kindFromGitMode(rest); k != "" {
			p.cur.Kind = k
		}
	} else if rest, ok := strings.CutPrefix(line, "deleted file mode "); ok {
		p.cur.Status = "D"
		if k := kindFromGitMode(rest); k != "" {
			p.cur.OldKind = k
			p.cur.Kind = k
		}
	} else if rest, ok := strings.CutPrefix(line, "old mode "); ok {
		if k := kindFromGitMode(rest); k != "" {
			p.cur.OldKind = k
		}
	} else if rest, ok := strings.CutPrefix(line, "new mode "); ok {
		if k := kindFromGitMode(rest); k != "" {
			p.cur.Kind = k
		}
	} else if rest, ok := strings.CutPrefix(line, "index "); ok {
		if _, mode, hasMode := strings.Cut(rest, " "); hasMode {
			if k := kindFromGitMode(mode); k != "" {
				p.cur.Kind = k
				if p.cur.OldKind == "" {
					p.cur.OldKind = k
				}
			}
		}
	} else if rest, ok := strings.CutPrefix(line, "rename from "); ok {
		p.cur.OldPath = unquoteGitPath(rest)
		p.cur.Status = "R"
	} else if rest, ok := strings.CutPrefix(line, "rename to "); ok {
		p.cur.Path = unquoteGitPath(rest)
		p.cur.Status = "R"
	} else if rawOld, ok := strings.CutPrefix(line, "--- "); ok {
		rawOld, _, _ = strings.Cut(rawOld, "\t")
		if rawOld != "/dev/null" {
			oldPath := strings.TrimPrefix(unquoteGitPath(rawOld), "a/")
			if oldPath != "" && p.cur.Status == "R" && p.cur.OldPath == "" {
				p.cur.OldPath = oldPath
			}
		}
	} else if rawNew, ok := strings.CutPrefix(line, "+++ "); ok {
		rawNew, _, _ = strings.Cut(rawNew, "\t")
		if rawNew != "/dev/null" {
			if newPath := strings.TrimPrefix(unquoteGitPath(rawNew), "b/"); newPath != "" {
				p.cur.Path = newPath
			}
		}
	} else if strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch") {
		p.cur.Binary = true
	} else if strings.HasPrefix(line, "@@ ") {
		if h, ok := parseHunkHeader(line); ok {
			p.curHunk = &h
			p.oldLine = h.OldStart
			p.newLine = h.NewStart
		}
	}
}

func (p *diffParser) parseHunkLine(line string) {
	if strings.HasPrefix(line, "@@ ") {
		attachWordDiffs(p.curHunk)
		p.cur.Hunks = append(p.cur.Hunks, *p.curHunk)
		if h, ok := parseHunkHeader(line); ok {
			p.curHunk = &h
			p.oldLine = h.OldStart
			p.newLine = h.NewStart
		} else {
			p.curHunk = nil
		}
		return
	}

	if strings.HasPrefix(line, `\ No newline at end of file`) {
		if len(p.curHunk.Lines) > 0 {
			p.curHunk.Lines[len(p.curHunk.Lines)-1].NoNewline = true
		}
		return
	}

	p.fileBytes += len(line)
	p.fileLines++
	p.totalDiffBytes += len(line) + 1
	if p.fileBytes > maxFileBytes || p.fileLines > maxFileLines || (p.limits.maxTotalBytes > 0 && p.totalDiffBytes > p.limits.maxTotalBytes) {
		if p.limits.maxTotalBytes > 0 && p.totalDiffBytes > p.limits.maxTotalBytes {
			p.summaryTruncated = true
		}
		p.cur.Truncated = true
		p.cur.Hunks = []Hunk{}
		p.cur.Additions = 0
		p.cur.Deletions = 0
		p.curHunk = nil
		return
	}

	if len(line) == 0 {
		return
	}

	switch line[0] {
	case '+':
		p.cur.Additions++
		p.curHunk.Lines = append(p.curHunk.Lines, DiffLine{
			Kind:    LineAdd,
			NewLine: p.newLine,
			Text:    line[1:],
		})
		p.newLine++
	case '-':
		p.cur.Deletions++
		p.curHunk.Lines = append(p.curHunk.Lines, DiffLine{
			Kind:    LineDel,
			OldLine: p.oldLine,
			Text:    line[1:],
		})
		p.oldLine++
	case ' ':
		p.curHunk.Lines = append(p.curHunk.Lines, DiffLine{
			Kind:    LineContext,
			OldLine: p.oldLine,
			NewLine: p.newLine,
			Text:    line[1:],
		})
		p.oldLine++
		p.newLine++
	}
}

func kindFromGitMode(modeStr string) FileKind {
	mode := strings.TrimSpace(modeStr)
	switch mode {
	case "120000":
		return KindSymlink
	case "160000":
		return KindSubmodule
	case "100644", "100755":
		return KindFile
	default:
		return ""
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

	oldRaw, newRaw, ok := strings.Cut(trimmed, " b/")
	if !ok {
		return "", unquoteGitPath(trimmed)
	}
	oldPath := strings.TrimPrefix(unquoteGitPath(strings.TrimSpace(oldRaw)), "a/")
	newPath := unquoteGitPath(strings.TrimSpace(newRaw))
	return oldPath, newPath
}

func nextGitHeaderToken(s string) (token string, rest string, ok bool) {
	if s == "" || s[0] != '"' {
		return "", "", false
	}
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
	meta, _, ok := strings.Cut(line[3:], " @@")
	if !ok {
		return Hunk{}, false
	}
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
	startStr, countStr, hasCount := strings.Cut(spec, ",")
	start, err := strconv.Atoi(startStr)
	if err != nil {
		return 0, 0, false
	}
	count := 1
	if hasCount {
		c, err := strconv.Atoi(countStr)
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

type wordRange struct {
	start int
	end   int
}

// computeWordDiff calculates changed word spans between two paired lines using token LCS
// with prefix/suffix trimming and a single flat uint16 DP buffer.
func computeWordDiff(oldText, newText string) ([]WordSpan, []WordSpan) {
	if oldText == newText {
		if oldText == "" {
			return nil, nil
		}
		return []WordSpan{{Text: oldText}}, []WordSpan{{Text: newText}}
	}

	var oldBuf, newBuf [64]wordRange
	oldTokens := tokenizeWordRanges(oldText, oldBuf[:0])
	newTokens := tokenizeWordRanges(newText, newBuf[:0])

	prefixLen := 0
	minLen := min(len(oldTokens), len(newTokens))
	for prefixLen < minLen {
		ot := oldTokens[prefixLen]
		nt := newTokens[prefixLen]
		if oldText[ot.start:ot.end] != newText[nt.start:nt.end] {
			break
		}
		prefixLen++
	}
	oldRem := oldTokens[prefixLen:]
	newRem := newTokens[prefixLen:]

	suffixLen := 0
	remMin := min(len(oldRem), len(newRem))
	for suffixLen < remMin {
		ot := oldRem[len(oldRem)-1-suffixLen]
		nt := newRem[len(newRem)-1-suffixLen]
		if oldText[ot.start:ot.end] != newText[nt.start:nt.end] {
			break
		}
		suffixLen++
	}
	oldMid := oldRem[:len(oldRem)-suffixLen]
	newMid := newRem[:len(newRem)-suffixLen]
	oldSuffix := oldRem[len(oldRem)-suffixLen:]
	newSuffix := newRem[len(newRem)-suffixLen:]

	oldAcc := spanAccumulator{src: oldText}
	newAcc := spanAccumulator{src: newText}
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
		var dpBuf [256]uint16
		var dp []uint16
		if need := (m + 1) * stride; need <= len(dpBuf) {
			dp = dpBuf[:need]
		} else {
			dp = make([]uint16, need)
		}
		for i := m - 1; i >= 0; i-- {
			row := i * stride
			nextRow := (i + 1) * stride
			oi := oldMid[i]
			oWord := oldText[oi.start:oi.end]
			for j := n - 1; j >= 0; j-- {
				nj := newMid[j]
				switch {
				case oWord == newText[nj.start:nj.end]:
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
			oi := oldMid[i]
			nj := newMid[j]
			switch {
			case oldText[oi.start:oi.end] == newText[nj.start:nj.end]:
				oldAcc.add(oi, false)
				newAcc.add(nj, false)
				i++
				j++
			case dp[nextRow+j] >= dp[row+j+1]:
				oldAcc.add(oi, true)
				i++
			default:
				newAcc.add(nj, true)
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
	src     string
	spans   []WordSpan
	hasOpen bool
	changed bool
	start   int
	end     int
}

func (a *spanAccumulator) add(rng wordRange, changed bool) {
	if rng.end <= rng.start {
		return
	}
	if !a.hasOpen {
		a.hasOpen = true
		a.changed = changed
		a.start = rng.start
		a.end = rng.end
		return
	}
	if a.changed == changed && a.end == rng.start {
		a.end = rng.end
		return
	}
	a.spans = append(a.spans, WordSpan{Text: a.src[a.start:a.end], Changed: a.changed})
	a.changed = changed
	a.start = rng.start
	a.end = rng.end
}

func (a *spanAccumulator) finish() []WordSpan {
	if a.hasOpen {
		a.spans = append(a.spans, WordSpan{Text: a.src[a.start:a.end], Changed: a.changed})
	}
	return a.spans
}

func decodeRuneFast(s string) (rune, int) {
	if b := s[0]; b < utf8.RuneSelf {
		return rune(b), 1
	}
	return utf8.DecodeRuneInString(s)
}

func tokenizeWordRanges(s string, dst []wordRange) []wordRange {
	if s == "" {
		return dst[:0]
	}
	r0, pos := decodeRuneFast(s)
	start := 0
	kind := runeKind(r0)

	for pos < len(s) {
		r, sz := decodeRuneFast(s[pos:])
		k := runeKind(r)
		// Keep punctuation as individual tokens so syntax symbols diff cleanly.
		if k != kind || k == 2 {
			dst = append(dst, wordRange{start: start, end: pos})
			start = pos
			kind = k
		}
		pos += sz
	}
	dst = append(dst, wordRange{start: start, end: len(s)})
	return dst
}

func runeKind(r rune) int {
	if r < utf8.RuneSelf {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f':
			return 0
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_':
			return 1
		default:
			return 2
		}
	}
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
