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

func (m Model) sidebarRowHighlight(i int, r treeRow) (leftEdge string, edgeFg, rowBg color.Color, boldRow bool) {
	isSidebarFocused := m.focused && m.activePane == focusFiles
	if isSidebarFocused && i == m.treeCursor {
		return "▎", m.theme.Accent, m.theme.SelectBg, true
	}
	if !r.isDir && m.selectedPath != "" && r.path == m.selectedPath {
		edgeColor := m.theme.TextMuted
		if m.focused {
			edgeColor = m.theme.Accent
		}
		return "▏", edgeColor, m.theme.TreeActiveBg, true
	}
	if !m.focused && m.activePane == focusFiles && i == m.treeCursor {
		return "▏", m.theme.TextMuted, m.theme.TreeActiveBg, false
	}
	return " ", nil, nil, false
}

func renderSidebarIndent(depth, maxDepth, step int, rowBg color.Color) (string, int) {
	visualDepth := min(depth, maxDepth)
	if visualDepth <= 0 || step <= 0 {
		return "", 0
	}
	w := visualDepth * step
	return renderStyledSeg(strings.Repeat(" ", w), nil, rowBg, false, false), w
}

func (m Model) isFullNestedTree() bool {
	if m.scope == snapshot.ScopeCommit || m.scope == snapshot.ScopeLastTurn {
		return false
	}
	if m.treeSortMode != TreeSortPath && m.canSortTree() {
		return false
	}
	return m.effectiveShowAllFiles()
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

func (m Model) renderHighlightedRunes(runes []rune, hits map[int]bool, hitOffset int, fg, bg color.Color, bold bool) string {
	if len(runes) == 0 {
		return ""
	}
	if len(hits) == 0 {
		return renderStyledSeg(string(runes), fg, bg, bold, false)
	}
	var sb strings.Builder
	for i := 0; i < len(runes); {
		matched := hits[hitOffset+i]
		j := i + 1
		for j < len(runes) && hits[hitOffset+j] == matched {
			j++
		}
		seg := string(runes[i:j])
		if matched {
			sb.WriteString(renderStyledSeg(seg, m.theme.Accent, bg, true, true))
		} else {
			sb.WriteString(renderStyledSeg(seg, fg, bg, bold, false))
		}
		i = j
	}
	return sb.String()
}

func (m Model) renderTextWithFilterHighlight(text string, fg, bg color.Color, bold bool) string {
	hits := matchFilterPositions(text, m.filterQuery)
	if len(hits) == 0 {
		return renderStyledSeg(text, fg, bg, bold, false)
	}
	return m.renderHighlightedRunes([]rune(text), hits, 0, fg, bg, bold)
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
	parts := make([]piece, 0, 4)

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

	if r.isDir && r.groupKind == "" && !r.expanded && r.hasChanges {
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

func (m Model) renderSidebarRow(i int, r treeRow, innerW int) string {
	leftEdge, edgeFg, rowBg, rowBold := m.sidebarRowHighlight(i, r)
	safeLabel := sanitizeSingleLine(r.label)
	safePrefix := sanitizeSingleLine(r.prefix)

	indentStep := 2
	maxDepth := max(0, (innerW-16)/2)
	if m.isFullNestedTree() {
		indentStep = 1
		maxDepth = max(0, min(6, innerW-16))
	}
	indentStr, indentW := renderSidebarIndent(r.depth, maxDepth, indentStep, rowBg)

	var leftPrefix strings.Builder
	leftPrefix.WriteString(renderStyledSeg(leftEdge, edgeFg, rowBg, rowBold, false))
	leftPrefix.WriteString(indentStr)
	prefixW := 1 + indentW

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
			leafFg := m.theme.TextMuted
			if r.hasChanges {
				leafFg = m.theme.TreeDirFg
			}
			return m.renderPathSplitLabel(safeLabel, leafFg, rowBg, dirBold, availW)
		}
	}

	fileFg := m.theme.TextMuted
	if r.hasChanges && !m.isFileReviewed(r.path) {
		fileFg = m.theme.TextPrimary
	}
	return m.renderPathSplitLabel(safeLabel, fileFg, rowBg, rowBold, availW)
}

func (m Model) renderPathSplitLabel(safeLabel string, leafFg, rowBg color.Color, leafBold bool, availW int) (string, int) {
	lastSlash := strings.LastIndex(safeLabel, "/")
	if lastSlash <= 0 || lastSlash >= len(safeLabel)-1 {
		txt := ansi.Truncate(safeLabel, availW, "…")
		return m.renderTextWithFilterHighlight(txt, leafFg, rowBg, leafBold), ansi.StringWidth(txt)
	}

	parent := safeLabel[:lastSlash+1]
	leaf := safeLabel[lastSlash+1:]
	leafW := ansi.StringWidth(leaf)
	if leafW >= availW {
		txt := ansi.Truncate(leaf, availW, "…")
		return m.renderTextWithFilterHighlight(txt, leafFg, rowBg, leafBold), ansi.StringWidth(txt)
	}
	parentBudget := availW - leafW
	if ansi.StringWidth(parent) > parentBudget {
		parent = truncatePathPrefixLeft(parent, parentBudget)
	}
	parentRunes := []rune(parent)
	leafRunes := []rune(leaf)
	var parentHits, leafHits map[int]bool
	if strings.TrimSpace(m.filterQuery) != "" {
		if combinedHits := matchFilterPositions(parent+leaf, m.filterQuery); len(combinedHits) > 0 {
			parentHits = combinedHits
			leafHits = combinedHits
		} else if lh := matchFilterPositions(leaf, m.filterQuery); len(lh) > 0 {
			leafHits = make(map[int]bool, len(lh))
			for k := range lh {
				leafHits[len(parentRunes)+k] = true
			}
		} else if ph := matchFilterPositions(parent, m.filterQuery); len(ph) > 0 {
			parentHits = ph
		}
	}
	out := m.renderHighlightedRunes(parentRunes, parentHits, 0, m.theme.TextMuted, rowBg, false) +
		m.renderHighlightedRunes(leafRunes, leafHits, len(parentRunes), leafFg, rowBg, leafBold)
	return out, ansi.StringWidth(parent) + leafW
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
	if maxW <= 3 {
		return "…/"
	}
	trimmed := strings.TrimSuffix(dirPrefix, "/")
	parts := strings.Split(trimmed, "/")
	tail := ""
	for i := len(parts) - 1; i >= 0; i-- {
		seg := parts[i]
		if seg == "" {
			continue
		}
		cand := seg
		if tail != "" {
			cand = seg + "/" + tail
		}
		if ansi.StringWidth("…/"+cand+"/") > maxW {
			break
		}
		tail = cand
	}
	if tail == "" {
		return "…/"
	}
	return "…/" + tail + "/"
}

func sidebarCountLabel(n int, singular, plural, empty string) string {
	switch n {
	case 0:
		return empty
	case 1:
		return "1 " + singular
	default:
		return fmt.Sprintf("%d %s", n, plural)
	}
}

func (m Model) sidebarBorderTitles() (string, string) {
	var left string
	switch m.scope {
	case snapshot.ScopeCommit:
		left = sidebarCountLabel(len(m.commits), "commit", "commits", "Commits")
	case snapshot.ScopeLastTurn:
		left = sidebarCountLabel(len(m.turns), "turn", "turns", "Turns")
	default:
		total := len(m.summary.Files)
		if total > 0 && m.canReviewMark() {
			if rev := m.reviewedCount(); rev > 0 {
				left = fmt.Sprintf("%d/%d ✓", rev, total)
			}
		}
		if left == "" {
			left = sidebarCountLabel(total, "file", "files", "Files")
		}
	}

	var mods []string
	if m.scope == snapshot.ScopeUncommitted && m.changesFilter != snapshot.ChangesAll {
		mods = append(mods, string(m.changesFilter))
	}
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

	return left, strings.Join(mods, "·")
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

	hasFilter := strings.Contains(rightTitle, "filter") || (m.scope == snapshot.ScopeUncommitted && m.changesFilter != snapshot.ChangesAll)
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
		suffix := ""
		reserve := 4
		if m.scope == snapshot.ScopeBranch {
			suffix = " ▾"
			reserve = 6
		}
		bannerText := " ⎇ " + ansi.Truncate(sanitizeSingleLine(m.summary.Label), max(1, innerW-reserve), "…") + suffix
		banner := renderStyledSeg(bannerText, m.theme.Accent, nil, true, false)
		if vis := ansi.StringWidth(banner); vis < innerW {
			banner += strings.Repeat(" ", innerW-vis)
		} else if vis > innerW {
			banner = ansi.Truncate(banner, innerW, "…")
		}
		lines = append(lines, banner)
		bannerLines = 1
	}

	rowCap := max(1, h-bannerLines)
	fileScroll := min(max(0, m.fileScroll), max(0, len(m.treeRows)-rowCap))
	if len(m.treeRows) == 0 && m.hideReviewed && m.canReviewMark() && len(m.summary.Files) > 0 {
		lines = append(lines,
			normalizeRenderedRowWidth(renderStyledSeg(" All reviewed ✓", m.theme.StatusAdd, nil, true, false), innerW),
			normalizeRenderedRowWidth(renderStyledSeg(fmt.Sprintf(" Press %s to show all", m.keymap.Primary(actToggleHideReviewed)), m.theme.TextMuted, nil, false, false), innerW),
		)
	} else {
		end := min(len(m.treeRows), fileScroll+rowCap)
		for i := fileScroll; i < end; i++ {
			lines = append(lines, m.renderSidebarRow(i, m.treeRows[i], innerW))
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
		thumbStart = bannerLines + (fileScroll*maxStart)/maxScroll
		thumbEnd = thumbStart + thumbH
	}

	thumbColor := m.theme.TextMuted
	if isSidebarFocused {
		thumbColor = m.theme.Accent
	}

	out := make([]string, 0, h+2)
	out = append(out, m.renderSidebarTopBorder(innerW, borderColor))
	borderV := renderStyledSeg("│", borderColor, nil, false, false)
	rightThumb := renderStyledSeg("┃", thumbColor, nil, false, false)
	for rowIdx := 0; rowIdx < h; rowIdx++ {
		rightEdge := borderV
		if hasScroll && rowIdx >= thumbStart && rowIdx < thumbEnd {
			rightEdge = rightThumb
		}
		out = append(out, borderV+lines[rowIdx]+rightEdge)
	}
	out = append(out, renderStyledSeg("╰"+strings.Repeat("─", innerW)+"╯", borderColor, nil, false, false))
	return strings.Join(out, "\n")
}
