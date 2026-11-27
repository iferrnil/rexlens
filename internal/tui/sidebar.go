package tui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/snapshot"
)

func (m Model) statusColor(st string) color.Color {
	switch strings.ToUpper(strings.TrimSpace(st)) {
	case "A", "?":
		return m.theme.StatusAdd
	case "M", "T":
		return m.theme.StatusMod
	case "D":
		return m.theme.StatusDel
	case "R":
		return m.theme.StatusRename
	default:
		return m.theme.TextMuted
	}
}

func renderStyledSeg(text string, fg, bg color.Color, bold, underline bool) string {
	if text == "" {
		return ""
	}
	st := lipgloss.NewStyle()
	if fg != nil {
		st = st.Foreground(fg)
	}
	if bg != nil {
		st = st.Background(bg)
	}
	if bold {
		st = st.Bold(true)
	}
	if underline {
		st = st.Underline(true)
	}
	return st.Render(text)
}

// sidebarNerdIcon returns a Nerd Font devicon glyph and accent color for a file path.
func (m Model) sidebarNerdIcon(path string, hasChanges bool) (string, color.Color) {
	fg, nerdGlyph := m.fileTypeVisual(path)
	if !hasChanges {
		fg = m.theme.TextMuted
	}
	return nerdGlyph, fg
}

func (m Model) fileTypeVisual(path string) (color.Color, string) {
	base := strings.ToLower(filepath.Base(path))
	ext := strings.ToLower(filepath.Ext(base))

	switch {
	case base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") || base == "compose.yml" || base == "compose.yaml" || base == "docker-compose.yml" || base == "docker-compose.yaml":
		return m.theme.HunkHeader, "\ue7b0"
	case base == "makefile" || base == "gnumakefile" || ext == ".mk":
		return m.theme.StatusMod, "\ue779"
	case base == "go.mod" || base == "go.sum" || ext == ".go":
		return m.theme.HunkHeader, "\ue627"
	case snapshot.IsGeneratedOrLockfile(path):
		return m.theme.TextMuted, "\uf023"
	}

	switch ext {
	case ".ts", ".mts", ".cts":
		return m.theme.Accent, "\ue628"
	case ".tsx", ".jsx":
		return m.theme.HunkHeader, "\ue7ba"
	case ".js", ".mjs", ".cjs":
		return m.theme.StatusMod, "\ue74e"
	case ".py", ".pyi":
		return m.theme.StatusAdd, "\ue606"
	case ".rs":
		return m.theme.StatusMod, "\ue7a8"
	case ".lua":
		return m.theme.Accent, "\ue620"
	case ".java", ".kt", ".kts", ".scala":
		return m.theme.StatusMod, "\ue738"
	case ".swift", ".zig":
		return m.theme.StatusMod, "\ue755"
	case ".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".cs":
		return m.theme.Accent, "\ue61d"
	case ".rb", ".php":
		return m.theme.StatusRename, "\ue739"
	case ".sh", ".bash", ".zsh", ".fish":
		return m.theme.StatusAdd, "\ue795"
	case ".md", ".markdown", ".txt", ".rst":
		return m.theme.TextPrimary, "\ue609"
	case ".json", ".jsonc", ".yaml", ".yml", ".toml", ".ini", ".env", ".xml":
		return m.theme.StatusRename, "\ue60b"
	case ".html", ".htm", ".vue", ".svelte":
		return m.theme.StatusMod, "\ue736"
	case ".css", ".scss", ".less":
		return m.theme.HunkHeader, "\ue749"
	case ".sql", ".proto", ".graphql", ".gql", ".tf", ".hcl", ".dart", ".ex", ".exs":
		return m.theme.Accent, "\ue706"
	default:
		return m.theme.TextPrimary, "\uf15b"
	}
}

func (m Model) findActiveGuideAncestor() (string, int) {
	if m.selectedPath == "" {
		return "", -1
	}
	bestPath := ""
	bestDepth := -1
	for _, r := range m.treeRows {
		if !r.isDir || r.groupKind != "" || !r.expanded || r.path == "" {
			continue
		}
		if strings.HasPrefix(m.selectedPath, r.path+"/") && r.depth >= bestDepth {
			bestPath = r.path
			bestDepth = r.depth
		}
	}
	return bestPath, bestDepth
}

func (m Model) sidebarRowHighlight(i int, r treeRow) (leftEdge string, edgeFg, rowBg color.Color, focusedCursor bool, boldRow bool) {
	isSidebarFocused := m.focused && m.activePane == focusFiles
	if isSidebarFocused && i == m.treeCursor {
		return "▎", m.theme.Accent, m.theme.SelectBg, true, true
	}
	if !r.isDir && m.selectedPath != "" && r.path == m.selectedPath {
		edgeColor := m.theme.TextMuted
		if m.focused {
			edgeColor = m.theme.Accent
		}
		return "▏", edgeColor, m.theme.TreeActiveBg, false, true
	}
	if !m.focused && m.activePane == focusFiles && i == m.treeCursor {
		return "▏", m.theme.TextMuted, m.theme.TreeActiveBg, false, false
	}
	return " ", nil, nil, false, false
}

func (m Model) renderIndentGuides(r treeRow, maxGuides int, activeGuidePath string, activeGuideDepth int, rowBg color.Color) (string, int) {
	visualDepth := min(r.depth, maxGuides)
	if visualDepth <= 0 {
		return "", 0
	}
	var sb strings.Builder
	for d := 0; d < visualDepth; d++ {
		guideFg := m.theme.TreeGuide
		if activeGuideDepth == d && activeGuidePath != "" && strings.HasPrefix(r.path, activeGuidePath+"/") {
			if m.focused {
				guideFg = m.theme.Accent
			} else {
				guideFg = m.theme.TextMuted
			}
		}
		sb.WriteString(renderStyledSeg("│ ", guideFg, rowBg, false, false))
	}
	return sb.String(), visualDepth * 2
}

func matchFilterPositions(text, query string) map[int]bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || text == "" {
		return nil
	}
	if hits := matchFilterSubstrOrFuzzy(text, q); hits != nil {
		return hits
	}
	if idx := strings.LastIndex(q, "/"); idx >= 0 && idx < len(q)-1 {
		return matchFilterSubstrOrFuzzy(text, q[idx+1:])
	}
	return nil
}

func matchFilterSubstrOrFuzzy(text, q string) map[int]bool {
	if q == "" || text == "" {
		return nil
	}
	lowerText := strings.ToLower(text)
	textRunes := []rune(lowerText)
	queryRunes := []rune(q)
	if idx := strings.Index(lowerText, q); idx >= 0 {
		startRune := len([]rune(lowerText[:idx]))
		hits := make(map[int]bool, len(queryRunes))
		for k := range queryRunes {
			hits[startRune+k] = true
		}
		return hits
	}
	hits := make(map[int]bool, len(queryRunes))
	ti := 0
	for _, qr := range queryRunes {
		matched := false
		for ti < len(textRunes) {
			if textRunes[ti] == qr {
				hits[ti] = true
				ti++
				matched = true
				break
			}
			ti++
		}
		if !matched {
			return nil
		}
	}
	return hits
}

func (m Model) renderTextWithFilterHighlight(text string, fg, bg color.Color, bold bool) string {
	hits := matchFilterPositions(text, m.filterQuery)
	if len(hits) == 0 {
		return renderStyledSeg(text, fg, bg, bold, false)
	}
	var sb strings.Builder
	for idx, r := range []rune(text) {
		ch := string(r)
		if hits[idx] {
			sb.WriteString(renderStyledSeg(ch, m.theme.Accent, bg, true, true))
		} else {
			sb.WriteString(renderStyledSeg(ch, fg, bg, bold, false))
		}
	}
	return sb.String()
}

type sidebarRightColumn struct {
	rendered string
	width    int
}

func (m Model) sidebarFileStatusBadge(r treeRow) (string, color.Color, bool) {
	if r.isDir || !r.hasChanges {
		return "", nil, false
	}
	if m.isFileReviewed(r.path) {
		return "✓", m.theme.StatusAdd, true
	}
	badge := ansi.Truncate(sanitizeSingleLine(r.status), 1, "")
	if badge == "" {
		badge = "M"
	}
	return badge, m.statusColor(r.status), true
}

func (m Model) buildSidebarRightColumn(r treeRow, rowBg color.Color) sidebarRightColumn {
	type piece struct {
		rendered string
		width    int
	}
	parts := make([]piece, 0, 3)

	if !r.isDir && r.hasChanges && m.fileRisks != nil {
		if risk, ok := m.fileRisks[r.path]; ok && risk.Level > snapshot.RiskNone {
			badge, fg, bold := m.riskBadgeVisual(risk.Level)
			parts = append(parts, piece{
				rendered: renderStyledSeg(badge, fg, rowBg, bold, false),
				width:    ansi.StringWidth(badge),
			})
		}
	}

	if !r.isDir {
		if cnt := m.fileOpenCommentCount(r.path); cnt > 0 {
			txt := fmt.Sprintf("(%d)", cnt)
			parts = append(parts, piece{
				rendered: renderStyledSeg(txt, m.theme.StatusMod, rowBg, true, false),
				width:    ansi.StringWidth(txt),
			})
		}
	}

	if r.isDir && r.groupKind == "" && r.hasChanges {
		parts = append(parts, piece{
			rendered: renderStyledSeg("•", m.statusColor(r.status), rowBg, true, false),
			width:    1,
		})
	}

	if len(parts) == 0 {
		return sidebarRightColumn{}
	}

	var sb strings.Builder
	totalW := 0
	for i, p := range parts {
		if i > 0 {
			sb.WriteString(renderStyledSeg(" ", nil, rowBg, false, false))
			totalW++
		}
		sb.WriteString(p.rendered)
		totalW += p.width
	}
	sb.WriteString(renderStyledSeg(" ", nil, rowBg, false, false))
	totalW++
	return sidebarRightColumn{rendered: sb.String(), width: totalW}
}

func (m Model) riskBadgeVisual(lvl snapshot.RiskLevel) (string, color.Color, bool) {
	switch lvl {
	case snapshot.RiskSecret:
		return "!", m.theme.StatusDel, true
	case snapshot.RiskConfig:
		return "C", m.theme.StatusMod, true
	case snapshot.RiskTestDel:
		return "T", m.theme.StatusDel, true
	case snapshot.RiskLockGen:
		return "G", m.theme.TextMuted, false
	default:
		return "", nil, false
	}
}

func (m Model) renderSidebarRow(i int, r treeRow, innerW int, activeGuidePath string, activeGuideDepth int) string {
	leftEdge, edgeFg, rowBg, _, rowBold := m.sidebarRowHighlight(i, r)
	safeLabel := sanitizeSingleLine(r.label)
	safePrefix := sanitizeSingleLine(r.prefix)

	maxGuides := max(0, (innerW-16)/2)
	guidesStr, guidesW := m.renderIndentGuides(r, maxGuides, activeGuidePath, activeGuideDepth, rowBg)

	var leftPrefix strings.Builder
	leftPrefix.WriteString(renderStyledSeg(leftEdge, edgeFg, rowBg, rowBold, false))
	leftPrefix.WriteString(guidesStr)
	prefixW := 1 + guidesW

	mode := NormalizeIconMode(m.iconMode)
	arrow := "▾"
	if !r.expanded {
		arrow = "▸"
	}

	if r.isDir {
		arrowFg := m.theme.TextMuted
		if r.hasChanges || r.expanded {
			arrowFg = m.theme.TreeDirFg
		}
		leftPrefix.WriteString(renderStyledSeg(arrow+" ", arrowFg, rowBg, false, false))
		prefixW += 2

		if r.groupKind == "" && mode == "nerd" {
			folderGlyph := "\ue5ff"
			if r.expanded {
				folderGlyph = "\ue5fe"
			}
			leftPrefix.WriteString(renderStyledSeg(folderGlyph+" ", m.theme.Accent, rowBg, false, false))
			prefixW += 2
		}
	} else {
		if badge, badgeFg, hasBadge := m.sidebarFileStatusBadge(r); hasBadge {
			leftPrefix.WriteString(renderStyledSeg(badge+" ", badgeFg, rowBg, true, false))
		} else if mode == "unicode" {
			leftPrefix.WriteString(renderStyledSeg("· ", m.theme.TextMuted, rowBg, false, false))
		} else {
			leftPrefix.WriteString(renderStyledSeg("  ", nil, rowBg, false, false))
		}
		prefixW += 2

		if innerW >= 24 && mode == "nerd" {
			iconGlyph, iconFg := m.sidebarNerdIcon(r.path, r.hasChanges)
			if iconGlyph != "" {
				leftPrefix.WriteString(renderStyledSeg(iconGlyph+" ", iconFg, rowBg, false, false))
				prefixW += ansi.StringWidth(iconGlyph) + 1
			}
		}
	}

	rightCol := m.buildSidebarRightColumn(r, rowBg)

	availLabelW := max(4, innerW-prefixW-rightCol.width-1)
	if rightCol.width == 0 {
		availLabelW = max(4, innerW-prefixW)
	}

	labelRendered, renderedLabelW := m.renderSidebarRowLabel(r, safePrefix, safeLabel, availLabelW, rowBg, rowBold)

	gap := innerW - prefixW - renderedLabelW - rightCol.width
	if gap < 0 {
		gap = 0
	}

	row := leftPrefix.String() + labelRendered + renderStyledSeg(strings.Repeat(" ", gap), nil, rowBg, false, false) + rightCol.rendered
	if vis := ansi.StringWidth(row); vis > innerW {
		return ansi.Truncate(row, innerW, "…")
	} else if vis < innerW {
		row += renderStyledSeg(strings.Repeat(" ", innerW-vis), nil, rowBg, false, false)
	}
	return row
}

func (m Model) renderSidebarRowLabel(r treeRow, safePrefix, safeLabel string, availW int, rowBg color.Color, rowBold bool) (string, int) {
	if r.isDir {
		switch r.groupKind {
		case "commit":
			hashPart := ""
			hashW := 0
			if safePrefix != "" {
				hashPart = renderStyledSeg(safePrefix+" ", m.theme.Accent, rowBg, true, false)
				hashW = ansi.StringWidth(safePrefix) + 1
			}
			subjColor := m.theme.TextMuted
			if r.expanded {
				subjColor = m.theme.TextPrimary
			}
			subj := ansi.Truncate(safeLabel, max(4, availW-hashW), "…")
			out := hashPart + m.renderTextWithFilterHighlight(subj, subjColor, rowBg, rowBold)
			return out, hashW + ansi.StringWidth(subj)
		case "turn":
			turnColor := m.theme.TextMuted
			if r.expanded {
				turnColor = m.theme.Accent
			}
			txt := ansi.Truncate(safeLabel, availW, "…")
			out := m.renderTextWithFilterHighlight(txt, turnColor, rowBg, r.expanded || rowBold)
			return out, ansi.StringWidth(txt)
		default:
			dirBold := r.hasChanges || rowBold
			txt := ansi.Truncate(safeLabel, availW, "…")
			lastSlash := strings.LastIndex(txt, "/")
			if lastSlash <= 0 || lastSlash >= len(txt)-1 {
				leafFg := m.theme.TextMuted
				if r.hasChanges {
					leafFg = m.theme.TreeDirFg
				}
				return m.renderTextWithFilterHighlight(txt, leafFg, rowBg, dirBold), ansi.StringWidth(txt)
			}
			parent := txt[:lastSlash+1]
			leaf := txt[lastSlash+1:]
			leafFg := m.theme.TextMuted
			if r.hasChanges {
				leafFg = m.theme.TreeDirFg
			}
			out := renderStyledSeg(parent, m.theme.TextMuted, rowBg, false, false) +
				m.renderTextWithFilterHighlight(leaf, leafFg, rowBg, dirBold)
			return out, ansi.StringWidth(txt)
		}
	}

	fileFg := m.theme.TextMuted
	if r.hasChanges {
		switch {
		case m.isFileReviewed(r.path):
			fileFg = m.theme.TextMuted
		case r.status != "":
			fileFg = m.statusColor(r.status)
		default:
			fileFg = m.theme.StatusMod
		}
	}

	lastSlash := strings.LastIndex(safeLabel, "/")
	if lastSlash <= 0 || lastSlash >= len(safeLabel)-1 {
		txt := ansi.Truncate(safeLabel, availW, "…")
		return m.renderTextWithFilterHighlight(txt, fileFg, rowBg, rowBold), ansi.StringWidth(txt)
	}

	dirPart := safeLabel[:lastSlash+1]
	basePart := safeLabel[lastSlash+1:]
	baseW := ansi.StringWidth(basePart)
	if baseW >= availW {
		txt := ansi.Truncate(basePart, availW, "…")
		return m.renderTextWithFilterHighlight(txt, fileFg, rowBg, rowBold), ansi.StringWidth(txt)
	}
	dirBudget := availW - baseW
	if ansi.StringWidth(dirPart) > dirBudget {
		dirPart = truncatePathPrefixLeft(dirPart, dirBudget)
	}
	out := renderStyledSeg(dirPart, m.theme.TextMuted, rowBg, false, false) +
		m.renderTextWithFilterHighlight(basePart, fileFg, rowBg, rowBold)
	return out, ansi.StringWidth(dirPart) + baseW
}

func truncatePathPrefixLeft(dirPrefix string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if ansi.StringWidth(dirPrefix) <= maxW {
		return dirPrefix
	}
	if maxW == 1 {
		return "…"
	}
	if maxW == 2 {
		return "…/"
	}
	trimmed := strings.TrimSuffix(dirPrefix, "/")
	runes := []rune(trimmed)
	keepW := maxW - 2
	start := len(runes)
	curW := 0
	for start > 0 {
		rw := ansi.StringWidth(string(runes[start-1]))
		if curW+rw > keepW {
			break
		}
		curW += rw
		start--
	}
	return "…/" + string(runes[start:]) + "/"
}

func (m Model) sidebarBorderTitles() (string, string) {
	left := "Files"
	switch m.scope {
	case snapshot.ScopeUncommitted:
		if len(m.summary.Files) > 0 {
			left = fmt.Sprintf("Changes · %d", len(m.summary.Files))
		} else {
			left = "Changes"
		}
	case snapshot.ScopeCommit:
		if len(m.commits) > 0 {
			left = fmt.Sprintf("Commits · %d", len(m.commits))
		} else {
			left = "Commits"
		}
	case snapshot.ScopeBranch:
		if len(m.summary.Files) > 0 {
			left = fmt.Sprintf("Branch · %d", len(m.summary.Files))
		} else {
			left = "Branch"
		}
	case snapshot.ScopeLastTurn:
		if len(m.turns) > 0 {
			left = fmt.Sprintf("Turns · %d", len(m.turns))
		} else {
			left = "Turns"
		}
	case snapshot.ScopeRange:
		if len(m.summary.Files) > 0 {
			left = fmt.Sprintf("Diff · %d", len(m.summary.Files))
		} else {
			left = "Diff"
		}
	case snapshot.ScopeStdin:
		if len(m.summary.Files) > 0 {
			left = fmt.Sprintf("Stdin · %d", len(m.summary.Files))
		} else {
			left = "Stdin"
		}
	}

	var mods []string
	if strings.TrimSpace(m.filterQuery) != "" {
		mods = append(mods, "filter")
	}
	if m.hideReviewed && m.canReviewMark() {
		if len(mods) > 0 || (m.treeSortMode != TreeSortPath && m.canSortTree()) {
			mods = append(mods, "unrev")
		} else {
			mods = append(mods, "unreviewed")
		}
	}
	if m.treeSortMode != TreeSortPath && m.canSortTree() {
		mods = append(mods, m.treeSortMode.Label())
	}

	right := strings.Join(mods, "·")
	if right == "" && (m.scope == snapshot.ScopeUncommitted || m.scope == snapshot.ScopeBranch) {
		if m.effectiveShowAllFiles() {
			right = "all"
		} else {
			right = "changed"
		}
	}
	return left, right
}

func (m Model) sidebarHasBanner(h int) bool {
	return (m.scope == snapshot.ScopeBranch || m.scope == snapshot.ScopeRange) && m.summary.Label != "" && h > 2
}

func (m Model) renderSidebarTopBorder(innerW int, borderColor color.Color) string {
	leftTitle, rightTitle := m.sidebarBorderTitles()
	isFocused := m.focused && m.activePane == focusFiles
	titleFg := m.theme.TextMuted
	if isFocused {
		titleFg = m.theme.Accent
	} else if m.focused {
		titleFg = m.theme.TextPrimary
	}

	hasFilter := strings.Contains(rightTitle, "filter")
	rightFg := m.theme.TextMuted
	if hasFilter {
		rightFg = m.theme.Accent
	}

	leftSeg := renderStyledSeg("─", borderColor, nil, false, false) +
		renderStyledSeg(" "+leftTitle+" ", titleFg, nil, isFocused, false)
	leftW := 1 + ansi.StringWidth(leftTitle) + 2

	rightSeg := ""
	rightW := 0
	if rightTitle != "" {
		rightSeg = renderStyledSeg(" "+rightTitle+" ", rightFg, nil, hasFilter, false) +
			renderStyledSeg("─", borderColor, nil, false, false)
		rightW = ansi.StringWidth(rightTitle) + 3
	}

	var middle string
	switch {
	case rightSeg != "" && leftW+rightW+1 <= innerW:
		middle = leftSeg + renderStyledSeg(strings.Repeat("─", innerW-leftW-rightW), borderColor, nil, false, false) + rightSeg
	case leftW+1 <= innerW:
		middle = leftSeg + renderStyledSeg(strings.Repeat("─", innerW-leftW), borderColor, nil, false, false)
	default:
		clipped := ansi.Truncate(leftTitle, max(1, innerW-3), "…")
		used := 1 + ansi.StringWidth(clipped) + 2
		rem := max(0, innerW-used)
		middle = renderStyledSeg("─", borderColor, nil, false, false) +
			renderStyledSeg(" "+clipped+" ", titleFg, nil, isFocused, false) +
			renderStyledSeg(strings.Repeat("─", rem), borderColor, nil, false, false)
	}

	return renderStyledSeg("╭", borderColor, nil, false, false) +
		middle +
		renderStyledSeg("╮", borderColor, nil, false, false)
}

func (m Model) renderSidebar(h int) string {
	w := max(10, m.sidebarWidth())
	innerW := max(8, w-2)

	borderColor := m.theme.BorderInactive
	isSidebarFocused := m.focused && m.activePane == focusFiles
	if isSidebarFocused {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	bannerLines := 0
	if m.sidebarHasBanner(h) {
		bannerText := " ⎇ " + ansi.Truncate(sanitizeSingleLine(m.summary.Label), max(4, innerW-4), "…")
		banner := renderStyledSeg(bannerText, m.theme.Accent, nil, true, false)
		if vis := ansi.StringWidth(banner); vis < innerW {
			banner += strings.Repeat(" ", innerW-vis)
		}
		lines = append(lines, banner)
		bannerLines = 1
	}

	rowCap := max(1, h-bannerLines)
	if len(m.treeRows) == 0 && m.hideReviewed && m.canReviewMark() && len(m.summary.Files) > 0 {
		lines = append(lines,
			renderStyledSeg(" All reviewed ✓", m.theme.StatusAdd, nil, true, false),
			renderStyledSeg(fmt.Sprintf(" Press %s to show all", m.keymap.Primary(actToggleHideReviewed)), m.theme.TextMuted, nil, false, false),
		)
	} else {
		end := min(len(m.treeRows), m.fileScroll+rowCap)
		activeGuidePath, activeGuideDepth := m.findActiveGuideAncestor()
		for i := m.fileScroll; i < end; i++ {
			lines = append(lines, m.renderSidebarRow(i, m.treeRows[i], innerW, activeGuidePath, activeGuideDepth))
		}
	}
	blankLine := strings.Repeat(" ", innerW)
	for len(lines) < h {
		lines = append(lines, blankLine)
	}

	hasScroll := len(m.treeRows) > rowCap && rowCap > 1
	thumbStart, thumbEnd := -1, -1
	if hasScroll {
		thumbH := max(1, (rowCap*rowCap)/len(m.treeRows))
		if thumbH >= rowCap {
			thumbH = rowCap - 1
		}
		maxStart := rowCap - thumbH
		maxScroll := max(1, len(m.treeRows)-rowCap)
		thumbStart = bannerLines + (m.fileScroll*maxStart)/maxScroll
		thumbEnd = thumbStart + thumbH
	}

	thumbColor := m.theme.TextMuted
	if isSidebarFocused {
		thumbColor = m.theme.Accent
	}

	out := make([]string, 0, h+2)
	out = append(out, m.renderSidebarTopBorder(innerW, borderColor))
	leftBorder := renderStyledSeg("│", borderColor, nil, false, false)
	rightNormal := renderStyledSeg("│", borderColor, nil, false, false)
	rightThumb := renderStyledSeg("┃", thumbColor, nil, false, false)
	for rowIdx := 0; rowIdx < h; rowIdx++ {
		content := lines[rowIdx]
		if vis := ansi.StringWidth(content); vis > innerW {
			content = ansi.Truncate(content, innerW, "…")
		} else if vis < innerW {
			content += strings.Repeat(" ", innerW-vis)
		}
		rightEdge := rightNormal
		if hasScroll && rowIdx >= thumbStart && rowIdx < thumbEnd {
			rightEdge = rightThumb
		}
		out = append(out, leftBorder+content+rightEdge)
	}
	out = append(out, renderStyledSeg("╰"+strings.Repeat("─", innerW)+"╯", borderColor, nil, false, false))
	return strings.Join(out, "\n")
}
