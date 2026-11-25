// Package tui implements the Bubble Tea v2 translucent Diff viewer for Rex terminal.
package tui

import (
	"context"
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/snapshot"
)

type focusArea int

const (
	focusFiles focusArea = iota
	focusDiff
)

type diffLoadedMsg struct {
	summary snapshot.DiffSummary
	err     error
}

type renderedRow struct {
	text   string
	isHunk bool
}

// Options configures the TUI startup state.
type Options struct {
	RepoDir string
	Scope   snapshot.Scope
}

// Model holds the state of the Bubble Tea v2 diff viewer.
type Model struct {
	repoDir     string
	scope       snapshot.Scope
	summary     snapshot.DiffSummary
	loadErr     error
	loading     bool
	width       int
	height      int
	focused     bool
	activePane  focusArea
	showSidebar bool
	splitMode   bool
	selectedIdx int
	fileScroll  int
	diffScroll  int
	rows        []renderedRow
	theme       Theme
	hl          *syntaxHighlighter
}

// Run starts the interactive Bubble Tea v2 TUI program.
func Run(ctx context.Context, opts Options) error {
	if opts.RepoDir == "" {
		opts.RepoDir = "."
	}
	if opts.Scope == "" {
		opts.Scope = snapshot.ScopeUncommitted
	}

	m := newModel(opts)
	p := tea.NewProgram(m, tea.WithContext(ctx))
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("running tui program: %w", err)
	}
	return nil
}

func newModel(opts Options) Model {
	return Model{
		repoDir:     opts.RepoDir,
		scope:       opts.Scope,
		loading:     true,
		focused:     true,
		activePane:  focusDiff,
		showSidebar: true,
		splitMode:   false,
		rows:        []renderedRow{},
		theme:       newTheme(true),
		hl:          newSyntaxHighlighter(),
	}
}

// Init queries the Rex terminal background color (OSC 11) and loads the initial diff.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tea.RequestBackgroundColor,
		loadDiffCmd(m.repoDir, m.scope),
	)
}

func loadDiffCmd(repoDir string, scope snapshot.Scope) tea.Cmd {
	return func() tea.Msg {
		summary, err := snapshot.ComputeDiff(context.Background(), repoDir, scope)
		return diffLoadedMsg{summary: summary, err: err}
	}
}

// Update handles keyboard, mouse, resize, focus, and async diff messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.rebuildDiffRows()
		return m, nil

	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.IsDark())
		m.rebuildDiffRows()
		return m, nil

	case tea.FocusMsg:
		m.focused = true
		return m, nil

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case diffLoadedMsg:
		m.loading = false
		m.loadErr = msg.err
		if msg.err == nil {
			m.summary = msg.summary
			if m.selectedIdx >= len(m.summary.Files) {
				m.selectedIdx = max(0, len(m.summary.Files)-1)
			}
			m.diffScroll = 0
			m.rebuildDiffRows()
		}
		return m, nil

	case tea.MouseWheelMsg:
		delta := 3
		if msg.Button == tea.MouseWheelUp {
			delta = -3
		}
		if m.sidebarVisible() && msg.X < m.sidebarWidth() {
			m.moveFileSelection(delta / 3)
		} else {
			m.scrollDiff(delta)
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && m.sidebarVisible() && msg.X < m.sidebarWidth() {
			// Header takes 2 rows, sidebar border takes 1 row.
			row := msg.Y - 3 + m.fileScroll
			if row >= 0 && row < len(m.summary.Files) && row != m.selectedIdx {
				m.selectedIdx = row
				m.diffScroll = 0
				m.rebuildDiffRows()
			}
		}
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "tab":
		if m.sidebarVisible() {
			if m.activePane == focusFiles {
				m.activePane = focusDiff
			} else {
				m.activePane = focusFiles
			}
		}
		return m, nil
	case "b":
		m.showSidebar = !m.showSidebar
		if !m.sidebarVisible() {
			m.activePane = focusDiff
		}
		m.rebuildDiffRows()
		return m, nil
	case "s":
		m.splitMode = !m.splitMode
		m.rebuildDiffRows()
		return m, nil
	case "1":
		return m.switchScope(snapshot.ScopeLastTurn)
	case "2":
		return m.switchScope(snapshot.ScopeUncommitted)
	case "3":
		return m.switchScope(snapshot.ScopeBranch)
	case "r":
		m.loading = true
		return m, loadDiffCmd(m.repoDir, m.scope)
	case "[":
		m.moveFileSelection(-1)
		return m, nil
	case "]":
		m.moveFileSelection(1)
		return m, nil
	case "n":
		m.jumpHunk(1)
		return m, nil
	case "N":
		m.jumpHunk(-1)
		return m, nil
	case "j", "down":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.moveFileSelection(1)
		} else {
			m.scrollDiff(1)
		}
		return m, nil
	case "k", "up":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.moveFileSelection(-1)
		} else {
			m.scrollDiff(-1)
		}
		return m, nil
	case "d", "ctrl+d", "pgdown":
		m.scrollDiff(max(1, m.contentHeight()/2))
		return m, nil
	case "u", "ctrl+u", "pgup":
		m.scrollDiff(-max(1, m.contentHeight()/2))
		return m, nil
	case "g", "home":
		m.diffScroll = 0
		return m, nil
	case "G", "end":
		m.diffScroll = m.maxDiffScroll()
		return m, nil
	case "enter":
		if m.activePane == focusFiles {
			m.activePane = focusDiff
		}
		return m, nil
	}

	return m, nil
}

func (m Model) switchScope(scope snapshot.Scope) (tea.Model, tea.Cmd) {
	if m.scope == scope {
		return m, nil
	}
	m.scope = scope
	m.loading = true
	return m, loadDiffCmd(m.repoDir, m.scope)
}

func (m *Model) moveFileSelection(delta int) {
	if len(m.summary.Files) == 0 {
		return
	}
	next := m.selectedIdx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.summary.Files) {
		next = len(m.summary.Files) - 1
	}
	if next == m.selectedIdx {
		return
	}
	m.selectedIdx = next
	m.diffScroll = 0
	m.ensureFileVisible()
	m.rebuildDiffRows()
}

func (m *Model) ensureFileVisible() {
	h := m.contentHeight()
	if h <= 0 {
		return
	}
	if m.selectedIdx < m.fileScroll {
		m.fileScroll = m.selectedIdx
	}
	if m.selectedIdx >= m.fileScroll+h {
		m.fileScroll = m.selectedIdx - h + 1
	}
}

func (m *Model) scrollDiff(delta int) {
	m.diffScroll += delta
	if m.diffScroll < 0 {
		m.diffScroll = 0
	}
	if maxS := m.maxDiffScroll(); m.diffScroll > maxS {
		m.diffScroll = maxS
	}
}

func (m *Model) jumpHunk(dir int) {
	if len(m.rows) == 0 {
		return
	}
	if dir > 0 {
		for i := m.diffScroll + 1; i < len(m.rows); i++ {
			if m.rows[i].isHunk {
				m.diffScroll = min(i, m.maxDiffScroll())
				return
			}
		}
		return
	}
	for i := m.diffScroll - 1; i >= 0; i-- {
		if m.rows[i].isHunk {
			m.diffScroll = i
			return
		}
	}
}

func (m Model) maxDiffScroll() int {
	h := m.contentHeight()
	if len(m.rows) <= h {
		return 0
	}
	return len(m.rows) - h
}

func (m Model) sidebarVisible() bool {
	return m.showSidebar && m.width >= 76
}

func (m Model) sidebarWidth() int {
	if !m.sidebarVisible() {
		return 0
	}
	w := m.width / 4
	if w < 24 {
		w = 24
	}
	if w > 34 {
		w = 34
	}
	return w
}

func (m Model) diffWidth() int {
	w := m.width - m.sidebarWidth()
	if w < 20 {
		return 20
	}
	return w
}

func (m Model) contentHeight() int {
	// Reserve 2 lines for header, 1 line for footer, 2 lines for box borders.
	h := m.height - 5
	if h < 1 {
		return 1
	}
	return h
}

func (m *Model) rebuildDiffRows() {
	m.rows = []renderedRow{}
	if len(m.summary.Files) == 0 || m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) {
		return
	}

	file := m.summary.Files[m.selectedIdx]
	innerWidth := max(16, m.diffWidth()-4)

	if file.Binary {
		msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Binary file changed (preview skipped)")
		m.rows = append(m.rows, renderedRow{text: msg})
		return
	}
	if file.Truncated {
		msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  File exceeds display limit (>2MB or >50k lines)")
		m.rows = append(m.rows, renderedRow{text: msg})
		return
	}

	useSplit := m.splitMode && innerWidth >= 84
	for idx, hunk := range file.Hunks {
		if idx > 0 {
			m.rows = append(m.rows, renderedRow{text: ""})
		}
		header := lipgloss.NewStyle().
			Foreground(m.theme.HunkHeader).
			Bold(true).
			Render(ansi.Truncate(hunk.Header, innerWidth, "…"))
		m.rows = append(m.rows, renderedRow{text: header, isHunk: true})

		if useSplit {
			m.appendSplitHunk(file.Path, hunk, innerWidth)
		} else {
			m.appendUnifiedHunk(file.Path, hunk, innerWidth)
		}
	}
}

func (m *Model) appendUnifiedHunk(path string, hunk snapshot.Hunk, width int) {
	gutterW := 11 // " 1234 1234 "
	codeW := max(8, width-gutterW-2)

	for _, line := range hunk.Lines {
		oldStr := "    "
		if line.OldLine > 0 {
			oldStr = fmt.Sprintf("%4d", line.OldLine)
		}
		newStr := "    "
		if line.NewLine > 0 {
			newStr = fmt.Sprintf("%4d", line.NewLine)
		}

		var marker string
		var markerColor color.Color
		var lineBg color.Color
		var wordBg color.Color

		switch line.Kind {
		case snapshot.LineAdd:
			marker = "+"
			markerColor = m.theme.StatusAdd
			lineBg = m.theme.AddLineBg
			wordBg = m.theme.AddWordBg
		case snapshot.LineDel:
			marker = "-"
			markerColor = m.theme.StatusDel
			lineBg = m.theme.DelLineBg
			wordBg = m.theme.DelWordBg
		default:
			marker = " "
			markerColor = m.theme.LineNumFg
		}

		gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
		markStyle := lipgloss.NewStyle().Foreground(markerColor).Bold(line.Kind != snapshot.LineContext)
		if lineBg != nil {
			gutterStyle = gutterStyle.Background(lineBg)
			markStyle = markStyle.Background(lineBg)
		}

		renderedCode := m.hl.renderCodeLine(path, line, m.theme, lineBg, wordBg)
		renderedCode = ansi.Truncate(renderedCode, codeW, "…")

		// Pad tinted diff lines to full pane width for clean visual bands.
		if lineBg != nil {
			vis := ansi.StringWidth(renderedCode)
			if vis < codeW {
				pad := lipgloss.NewStyle().Background(lineBg).Render(strings.Repeat(" ", codeW-vis))
				renderedCode += pad
			}
		}

		row := gutterStyle.Render(" "+oldStr+" "+newStr+" ") + markStyle.Render(marker+" ") + renderedCode
		m.rows = append(m.rows, renderedRow{text: row})
	}
}

func (m *Model) appendSplitHunk(path string, hunk snapshot.Hunk, width int) {
	sep := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(" │ ")
	colW := max(10, (width-3)/2)

	lines := hunk.Lines
	for i := 0; i < len(lines); {
		if lines[i].Kind == snapshot.LineContext {
			left := m.renderSplitCell(path, &lines[i], colW, true)
			right := m.renderSplitCell(path, &lines[i], colW, false)
			m.rows = append(m.rows, renderedRow{text: left + sep + right})
			i++
			continue
		}

		delStart := i
		for i < len(lines) && lines[i].Kind == snapshot.LineDel {
			i++
		}
		delEnd := i

		addStart := i
		for i < len(lines) && lines[i].Kind == snapshot.LineAdd {
			i++
		}
		addEnd := i

		rows := max(delEnd-delStart, addEnd-addStart)
		for k := range rows {
			var leftLine *snapshot.DiffLine
			var rightLine *snapshot.DiffLine
			if delStart+k < delEnd {
				leftLine = &lines[delStart+k]
			}
			if addStart+k < addEnd {
				rightLine = &lines[addStart+k]
			}
			left := m.renderSplitCell(path, leftLine, colW, true)
			right := m.renderSplitCell(path, rightLine, colW, false)
			m.rows = append(m.rows, renderedRow{text: left + sep + right})
		}
	}
}

func (m *Model) renderSplitCell(path string, line *snapshot.DiffLine, colW int, isLeft bool) string {
	if line == nil {
		return strings.Repeat(" ", colW)
	}

	num := line.NewLine
	if isLeft {
		num = line.OldLine
	}
	numStr := "    "
	if num > 0 {
		numStr = fmt.Sprintf("%4d", num)
	}

	var lineBg color.Color
	var wordBg color.Color
	switch line.Kind {
	case snapshot.LineAdd:
		lineBg = m.theme.AddLineBg
		wordBg = m.theme.AddWordBg
	case snapshot.LineDel:
		lineBg = m.theme.DelLineBg
		wordBg = m.theme.DelWordBg
	}

	codeW := max(4, colW-6)
	gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
	if lineBg != nil {
		gutterStyle = gutterStyle.Background(lineBg)
	}

	code := m.hl.renderCodeLine(path, *line, m.theme, lineBg, wordBg)
	code = ansi.Truncate(code, codeW, "…")
	vis := ansi.StringWidth(code)
	if vis < codeW {
		padStyle := lipgloss.NewStyle()
		if lineBg != nil {
			padStyle = padStyle.Background(lineBg)
		}
		code += padStyle.Render(strings.Repeat(" ", codeW-vis))
	}

	return gutterStyle.Render(numStr+" ") + code
}

// View renders the translucent Bubble Tea v2 view.
func (m Model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		v := tea.NewView("")
		v.AltScreen = true
		v.MouseMode = tea.MouseModeCellMotion
		return v
	}

	header := m.renderHeader()
	body := m.renderBody()
	footer := m.renderFooter()

	out := lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
	v := tea.NewView(out)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m Model) renderHeader() string {
	title := lipgloss.NewStyle().
		Foreground(m.theme.Accent).
		Bold(true).
		Render(" rexeditor")

	scopes := []struct {
		key   string
		label string
		scope snapshot.Scope
	}{
		{"1", "Last Turn", snapshot.ScopeLastTurn},
		{"2", "Uncommitted", snapshot.ScopeUncommitted},
		{"3", "Branch", snapshot.ScopeBranch},
	}

	var tabs []string
	for _, sc := range scopes {
		label := fmt.Sprintf(" %s:%s ", sc.key, sc.label)
		if m.scope == sc.scope {
			tabs = append(tabs, lipgloss.NewStyle().
				Foreground(m.theme.Accent).
				Background(m.theme.AccentBg).
				Bold(true).
				Render(label))
		} else {
			tabs = append(tabs, lipgloss.NewStyle().
				Foreground(m.theme.TextMuted).
				Render(label))
		}
	}

	stats := fmt.Sprintf(
		"%d files  %s %s",
		m.summary.TotalFiles,
		lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Render(fmt.Sprintf("+%d", m.summary.TotalAdditions)),
		lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render(fmt.Sprintf("-%d", m.summary.TotalDeletions)),
	)

	modeLabel := "unified"
	if m.splitMode {
		modeLabel = "split"
	}
	meta := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("["+modeLabel+"]  ") + stats

	line1 := title + "  " + strings.Join(tabs, " ") + "   " + meta
	return ansi.Truncate(line1, m.width, "…") + "\n"
}

func (m Model) renderBody() string {
	h := m.contentHeight()
	if m.loading {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(h + 2).
			Render("  Loading git diff...")
	}
	if m.loadErr != nil {
		return lipgloss.NewStyle().
			Foreground(m.theme.StatusDel).
			Height(h + 2).
			Render("  Error: " + m.loadErr.Error())
	}
	if len(m.summary.Files) == 0 {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(h + 2).
			Render("  Working tree clean — no changes in scope " + string(m.scope))
	}

	diffPane := m.renderDiffPane(h)
	if !m.sidebarVisible() {
		return diffPane
	}

	sidebar := m.renderSidebar(h)
	return lipgloss.JoinHorizontal(lipgloss.Top, sidebar, diffPane)
}

func (m Model) renderSidebar(h int) string {
	w := m.sidebarWidth()
	innerW := max(10, w-2)

	borderColor := m.theme.BorderInactive
	if m.focused && m.activePane == focusFiles {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	end := min(len(m.summary.Files), m.fileScroll+h)
	for i := m.fileScroll; i < end; i++ {
		f := m.summary.Files[i]
		badgeColor := m.theme.StatusMod
		switch f.Status {
		case "A":
			badgeColor = m.theme.StatusAdd
		case "D":
			badgeColor = m.theme.StatusDel
		case "R":
			badgeColor = m.theme.StatusRename
		}

		name := filepath.Base(f.Path)
		dir := filepath.Dir(f.Path)
		display := name
		if dir != "." && innerW >= 24 {
			display = f.Path
		}

		badge := lipgloss.NewStyle().Foreground(badgeColor).Bold(true).Render(f.Status)
		text := ansi.Truncate(display, max(4, innerW-4), "…")
		row := " " + badge + " " + text

		if i == m.selectedIdx {
			vis := ansi.StringWidth(row)
			if vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().
				Background(m.theme.SelectBg).
				Foreground(m.theme.TextPrimary).
				Bold(true).
				Render(row)
		} else {
			row = lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(row)
		}
		lines = append(lines, row)
	}

	for len(lines) < h {
		lines = append(lines, "")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(w - 2).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderDiffPane(h int) string {
	w := m.diffWidth()
	borderColor := m.theme.BorderInactive
	if m.focused && (m.activePane == focusDiff || !m.sidebarVisible()) {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	start := min(m.diffScroll, len(m.rows))
	end := min(len(m.rows), start+h)
	for i := start; i < end; i++ {
		lines = append(lines, m.rows[i].text)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(max(10, w-2)).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderFooter() string {
	fileInfo := ""
	if len(m.summary.Files) > 0 && m.selectedIdx < len(m.summary.Files) {
		f := m.summary.Files[m.selectedIdx]
		fileInfo = fmt.Sprintf(" %s (%d/%d)  ", f.Path, m.selectedIdx+1, len(m.summary.Files))
	}

	keys := "j/k scroll · n/N hunk · [/] file · s split · b tree · 1/2/3 scope · r reload · q quit"
	line := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(fileInfo) +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(keys)
	return ansi.Truncate(line, m.width, "…")
}
