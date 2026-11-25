package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// Theme defines a translucent-friendly palette for Rex/Ghostty.
// Root containers NEVER paint an opaque background so Rex's pane translucency shines through.
type Theme struct {
	IsDark bool

	BorderActive   color.Color
	BorderInactive color.Color
	TextPrimary    color.Color
	TextMuted      color.Color
	Accent         color.Color
	AccentBg       color.Color

	StatusAdd    color.Color
	StatusDel    color.Color
	StatusMod    color.Color
	StatusRename color.Color

	AddLineBg  color.Color
	AddWordBg  color.Color
	DelLineBg  color.Color
	DelWordBg  color.Color
	HunkHeader color.Color
	LineNumFg  color.Color
	SelectBg   color.Color
}

func newTheme(isDark bool) Theme {
	if !isDark {
		return Theme{
			IsDark:         false,
			BorderActive:   lipgloss.Color("#0969da"),
			BorderInactive: lipgloss.Color("#d0d7de"),
			TextPrimary:    lipgloss.Color("#1f2328"),
			TextMuted:      lipgloss.Color("#656d76"),
			Accent:         lipgloss.Color("#0969da"),
			AccentBg:       lipgloss.Color("#ddf4ff"),
			StatusAdd:      lipgloss.Color("#1a7f37"),
			StatusDel:      lipgloss.Color("#cf222e"),
			StatusMod:      lipgloss.Color("#9a6700"),
			StatusRename:   lipgloss.Color("#8250df"),
			AddLineBg:      lipgloss.Color("#e6ffec"),
			AddWordBg:      lipgloss.Color("#abf2bc"),
			DelLineBg:      lipgloss.Color("#ffebe9"),
			DelWordBg:      lipgloss.Color("#ffcecb"),
			HunkHeader:     lipgloss.Color("#0969da"),
			LineNumFg:      lipgloss.Color("#6e7781"),
			SelectBg:       lipgloss.Color("#eaeef2"),
		}
	}

	return Theme{
		IsDark:         true,
		BorderActive:   lipgloss.Color("#7aa2f7"),
		BorderInactive: lipgloss.Color("#3b4261"),
		TextPrimary:    lipgloss.Color("#c0caf5"),
		TextMuted:      lipgloss.Color("#6b7394"),
		Accent:         lipgloss.Color("#7aa2f7"),
		AccentBg:       lipgloss.Color("#242b45"),
		StatusAdd:      lipgloss.Color("#9ece6a"),
		StatusDel:      lipgloss.Color("#f7768e"),
		StatusMod:      lipgloss.Color("#e0af68"),
		StatusRename:   lipgloss.Color("#bb9af7"),
		AddLineBg:      lipgloss.Color("#172b22"),
		AddWordBg:      lipgloss.Color("#265239"),
		DelLineBg:      lipgloss.Color("#311920"),
		DelWordBg:      lipgloss.Color("#5c2632"),
		HunkHeader:     lipgloss.Color("#7dcfff"),
		LineNumFg:      lipgloss.Color("#565f89"),
		SelectBg:       lipgloss.Color("#24283b"),
	}
}
