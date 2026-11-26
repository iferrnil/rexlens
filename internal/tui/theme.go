package tui

import (
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
)

// DiffColorConfig holds optional hex color overrides (or "none" for transparent)
// for added and deleted diff lines, word highlights, and gutters.
type DiffColorConfig struct {
	AddLine   string `json:"addLine,omitempty"`
	AddWord   string `json:"addWord,omitempty"`
	AddGutter string `json:"addGutter,omitempty"`
	AddSign   string `json:"addSign,omitempty"`
	DelLine   string `json:"delLine,omitempty"`
	DelWord   string `json:"delWord,omitempty"`
	DelGutter string `json:"delGutter,omitempty"`
	DelSign   string `json:"delSign,omitempty"`
	VisualBg  string `json:"visualBg,omitempty"`
}

// ThemeConfig configures the diff palette preset and optional per-token overrides.
type ThemeConfig struct {
	DiffTheme string          `json:"diffTheme,omitempty"`
	Colors    DiffColorConfig `json:"colors,omitempty"`
}

// WatchConfig controls real-time filesystem watching and debouncing.
type WatchConfig struct {
	LiveWatch  bool `json:"liveWatch"`
	DebounceMs int  `json:"watchDebounceMs,omitempty"`
	Configured bool `json:"-"`
}

// DefaultWatchConfig returns the default live-watch configuration (enabled, 200ms debounce).
func DefaultWatchConfig() WatchConfig {
	return WatchConfig{
		LiveWatch:  true,
		DebounceMs: 200,
		Configured: true,
	}
}

// NormalizeWatchConfig fills unset defaults and clamps debounce into [50ms, 5000ms].
func NormalizeWatchConfig(cfg WatchConfig) WatchConfig {
	cfg.Configured = true
	if cfg.DebounceMs <= 0 {
		cfg.DebounceMs = 200
	} else if cfg.DebounceMs < 50 {
		cfg.DebounceMs = 50
	} else if cfg.DebounceMs > 5000 {
		cfg.DebounceMs = 5000
	}
	return cfg
}

// UserConfig represents the optional JSON configuration loaded from ~/.config/rexeditor/config.json.
type UserConfig struct {
	DiffTheme       string          `json:"diffTheme,omitempty"`
	Colors          DiffColorConfig `json:"colors,omitempty"`
	LiveWatch       *bool           `json:"liveWatch,omitempty"`
	WatchDebounceMs int             `json:"watchDebounceMs,omitempty"`
}

// Theme returns the theme portion of UserConfig.
func (u UserConfig) Theme() ThemeConfig {
	return ThemeConfig{
		DiffTheme: u.DiffTheme,
		Colors:    u.Colors,
	}
}

// Watch returns the resolved WatchConfig layered over DefaultWatchConfig.
func (u UserConfig) Watch() WatchConfig {
	cfg := DefaultWatchConfig()
	if u.LiveWatch != nil {
		cfg.LiveWatch = *u.LiveWatch
	}
	if u.WatchDebounceMs > 0 {
		cfg.DebounceMs = u.WatchDebounceMs
	}
	return NormalizeWatchConfig(cfg)
}

type diffPaletteSpec struct {
	addLine     string
	addWord     string
	addGutterBg string
	addGutterFg string
	addSign     string
	delLine     string
	delWord     string
	delGutterBg string
	delGutterFg string
	delSign     string
}

var presetDiffPalettes = map[string][2]diffPaletteSpec{
	// [0] = light, [1] = dark
	"github": {
		{
			addLine: "#e6ffec", addGutterBg: "#e6ffec", addGutterFg: "#2d7a47", addWord: "#abf2bc", addSign: "#1a7f37",
			delLine: "#ffebe9", delGutterBg: "#ffebe9", delGutterFg: "#b03a43", delWord: "#ffaba8", delSign: "#cf222e",
		},
		{
			addLine: "#1c382c", addGutterBg: "#1c382c", addGutterFg: "#7cc29a", addWord: "#2b6149", addSign: "#4ac26b",
			delLine: "#3b2029", delGutterBg: "#3b2029", delGutterFg: "#d18a98", delWord: "#662f40", delSign: "#ff6b6b",
		},
	},
	"catppuccin": {
		{
			addLine: "#e5f6e8", addGutterBg: "#e5f6e8", addGutterFg: "#3c8241", addWord: "#a9e2b4", addSign: "#40a02b",
			delLine: "#fce8ee", delGutterBg: "#fce8ee", delGutterFg: "#b03352", delWord: "#f3aec2", delSign: "#d20f39",
		},
		{
			addLine: "#213831", addGutterBg: "#213831", addGutterFg: "#86caa6", addWord: "#326352", addSign: "#a6e3a1",
			delLine: "#3e2331", delGutterBg: "#3e2331", delGutterFg: "#d58fa6", delWord: "#6b3550", delSign: "#f38ba8",
		},
	},
	"tokyo": {
		{
			addLine: "#e4f5f2", addGutterBg: "#e4f5f2", addGutterFg: "#1f7b6a", addWord: "#9fd8ce", addSign: "#118c74",
			delLine: "#fde9ee", delGutterBg: "#fde9ee", delGutterFg: "#a83c59", delWord: "#f2a8bc", delSign: "#c6355a",
		},
		{
			addLine: "#1c373b", addGutterBg: "#1c373b", addGutterFg: "#72bfb8", addWord: "#2b5e63", addSign: "#73daca",
			delLine: "#3c2132", delGutterBg: "#3c2132", delGutterFg: "#cf83a0", delWord: "#693250", delSign: "#f7768e",
		},
	},
	"nord": {
		{
			addLine: "#edf4e8", addGutterBg: "#edf4e8", addGutterFg: "#547041", addWord: "#bdd6ae", addSign: "#5a7a42",
			delLine: "#f8ecee", delGutterBg: "#f8ecee", delGutterFg: "#8f4750", delWord: "#e1b2bb", delSign: "#a5424c",
		},
		{
			addLine: "#243832", addGutterBg: "#243832", addGutterFg: "#92b086", addWord: "#3b5d50", addSign: "#a3be8c",
			delLine: "#3d262c", delGutterBg: "#3d262c", delGutterFg: "#c47d86", delWord: "#683c46", delSign: "#bf616a",
		},
	},
	"minimal": {
		{
			addLine: "none", addGutterBg: "#d3f9dc", addGutterFg: "#2d7a47", addWord: "#abf2bc", addSign: "#1a7f37",
			delLine: "none", delGutterBg: "#ffdce0", delGutterFg: "#b03a43", delWord: "#ffcecb", delSign: "#cf222e",
		},
		{
			addLine: "none", addGutterBg: "#1c382c", addGutterFg: "#7cc29a", addWord: "#2b6149", addSign: "#4ac26b",
			delLine: "none", delGutterBg: "#3b2029", delGutterFg: "#d18a98", delWord: "#662f40", delSign: "#ff6b6b",
		},
	},
}

// DiffThemePresets returns the ordered list of built-in diff color presets.
func DiffThemePresets() []string {
	return []string{"github", "catppuccin", "tokyo", "nord", "minimal"}
}

// NormalizeDiffTheme canonicalizes a preset name and falls back to "github".
func NormalizeDiffTheme(name string) string {
	norm := strings.ToLower(strings.TrimSpace(name))
	if _, ok := presetDiffPalettes[norm]; ok {
		return norm
	}
	return "github"
}

// NextDiffTheme advances to the next built-in diff preset in cyclic order.
func NextDiffTheme(name string) string {
	cur := NormalizeDiffTheme(name)
	presets := DiffThemePresets()
	for i, p := range presets {
		if p == cur {
			return presets[(i+1)%len(presets)]
		}
	}
	return presets[0]
}

// MergeThemeConfig layers override on top of base, letting non-empty override values win.
func MergeThemeConfig(base, override ThemeConfig) ThemeConfig {
	out := base
	if v := strings.TrimSpace(override.DiffTheme); v != "" {
		out.DiffTheme = v
	}
	pairs := []struct {
		dst *string
		src string
	}{
		{&out.Colors.AddLine, override.Colors.AddLine},
		{&out.Colors.AddWord, override.Colors.AddWord},
		{&out.Colors.AddGutter, override.Colors.AddGutter},
		{&out.Colors.AddSign, override.Colors.AddSign},
		{&out.Colors.DelLine, override.Colors.DelLine},
		{&out.Colors.DelWord, override.Colors.DelWord},
		{&out.Colors.DelGutter, override.Colors.DelGutter},
		{&out.Colors.DelSign, override.Colors.DelSign},
		{&out.Colors.VisualBg, override.Colors.VisualBg},
	}
	for _, p := range pairs {
		if v := strings.TrimSpace(p.src); v != "" {
			*p.dst = v
		}
	}
	return out
}

// LoadUserConfig reads optional settings from $XDG_CONFIG_HOME/rexeditor/config.json
// or ~/.config/rexeditor/config.json. Missing or invalid configs return zero UserConfig.
func LoadUserConfig() UserConfig {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		if cfg, ok := loadUserConfigFile(filepath.Join(xdg, "rexeditor", "config.json")); ok {
			return cfg
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return UserConfig{}
	}
	cfg, _ := loadUserConfigFile(filepath.Join(home, ".config", "rexeditor", "config.json"))
	return cfg
}

// LoadUserThemeConfig reads optional diff theme settings from
// $XDG_CONFIG_HOME/rexeditor/config.json or ~/.config/rexeditor/config.json.
// Never creates or modifies files; missing or invalid configs return zero ThemeConfig.
func LoadUserThemeConfig() ThemeConfig {
	return LoadUserConfig().Theme()
}

func loadThemeConfigFromPath(path string) ThemeConfig {
	cfg, _ := loadUserConfigFile(path)
	return cfg.Theme()
}

func loadUserConfigFile(path string) (UserConfig, bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return UserConfig{}, false
	}
	var cfg UserConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return UserConfig{}, false
	}
	return cfg, true
}

func parseOptionalColor(raw string, fallback color.Color) color.Color {
	v := strings.TrimSpace(raw)
	if v == "" {
		return fallback
	}
	switch strings.ToLower(v) {
	case "none", "transparent":
		return nil
	}
	if !isValidHexColor(v) {
		return fallback
	}
	return lipgloss.Color(v)
}

func isValidHexColor(s string) bool {
	if len(s) != 4 && len(s) != 7 {
		return false
	}
	if s[0] != '#' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// Theme defines a translucent-friendly palette for Rex/Ghostty.
// Root containers NEVER paint an opaque background so Rex's pane translucency shines through.
type Theme struct {
	IsDark        bool
	DiffThemeName string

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

	AddLineBg   color.Color
	AddWordBg   color.Color
	AddGutterBg color.Color
	AddGutterFg color.Color
	AddSignFg   color.Color
	DelLineBg   color.Color
	DelWordBg   color.Color
	DelGutterBg color.Color
	DelGutterFg color.Color
	DelSignFg   color.Color
	HunkHeader  color.Color
	LineNumFg   color.Color
	SelectBg    color.Color
	VisualBg    color.Color
}

func newTheme(isDark bool) Theme {
	return newThemeWithConfig(isDark, ThemeConfig{})
}

func newThemeWithConfig(isDark bool, cfg ThemeConfig) Theme {
	presetName := NormalizeDiffTheme(cfg.DiffTheme)
	idx := 0
	if isDark {
		idx = 1
	}
	spec := presetDiffPalettes[presetName][idx]

	var t Theme
	if !isDark {
		t = Theme{
			IsDark:         false,
			DiffThemeName:  presetName,
			BorderActive:   lipgloss.Color("#0969da"),
			BorderInactive: lipgloss.Color("#d0d7de"),
			TextPrimary:    lipgloss.Color("#1f2328"),
			TextMuted:      lipgloss.Color("#656d76"),
			Accent:         lipgloss.Color("#0969da"),
			AccentBg:       lipgloss.Color("#ddf4ff"),
			StatusMod:      lipgloss.Color("#9a6700"),
			StatusRename:   lipgloss.Color("#8250df"),
			HunkHeader:     lipgloss.Color("#0969da"),
			LineNumFg:      lipgloss.Color("#6e7781"),
			SelectBg:       lipgloss.Color("#eaeef2"),
			VisualBg:       lipgloss.Color("#d2e4ff"),
		}
	} else {
		t = Theme{
			IsDark:         true,
			DiffThemeName:  presetName,
			BorderActive:   lipgloss.Color("#7aa2f7"),
			BorderInactive: lipgloss.Color("#3b4261"),
			TextPrimary:    lipgloss.Color("#c0caf5"),
			TextMuted:      lipgloss.Color("#6b7394"),
			Accent:         lipgloss.Color("#7aa2f7"),
			AccentBg:       lipgloss.Color("#242b45"),
			StatusMod:      lipgloss.Color("#e0af68"),
			StatusRename:   lipgloss.Color("#bb9af7"),
			HunkHeader:     lipgloss.Color("#7dcfff"),
			LineNumFg:      lipgloss.Color("#565f89"),
			SelectBg:       lipgloss.Color("#24283b"),
			VisualBg:       lipgloss.Color("#263554"),
		}
	}

	t.AddLineBg = parseOptionalColor(spec.addLine, nil)
	t.AddWordBg = parseOptionalColor(spec.addWord, nil)
	t.AddGutterBg = parseOptionalColor(spec.addGutterBg, t.AddLineBg)
	t.AddGutterFg = parseOptionalColor(spec.addGutterFg, t.LineNumFg)
	t.AddSignFg = parseOptionalColor(spec.addSign, nil)

	t.DelLineBg = parseOptionalColor(spec.delLine, nil)
	t.DelWordBg = parseOptionalColor(spec.delWord, nil)
	t.DelGutterBg = parseOptionalColor(spec.delGutterBg, t.DelLineBg)
	t.DelGutterFg = parseOptionalColor(spec.delGutterFg, t.LineNumFg)
	t.DelSignFg = parseOptionalColor(spec.delSign, nil)

	// Apply explicit color overrides on top of the selected preset.
	t.AddLineBg = parseOptionalColor(cfg.Colors.AddLine, t.AddLineBg)
	t.AddWordBg = parseOptionalColor(cfg.Colors.AddWord, t.AddWordBg)
	if strings.TrimSpace(cfg.Colors.AddLine) != "" && t.AddLineBg != nil && strings.TrimSpace(cfg.Colors.AddGutter) == "" {
		t.AddGutterBg = t.AddLineBg
	} else {
		t.AddGutterBg = parseOptionalColor(cfg.Colors.AddGutter, t.AddGutterBg)
	}
	t.AddSignFg = parseOptionalColor(cfg.Colors.AddSign, t.AddSignFg)
	t.DelLineBg = parseOptionalColor(cfg.Colors.DelLine, t.DelLineBg)
	t.DelWordBg = parseOptionalColor(cfg.Colors.DelWord, t.DelWordBg)
	if strings.TrimSpace(cfg.Colors.DelLine) != "" && t.DelLineBg != nil && strings.TrimSpace(cfg.Colors.DelGutter) == "" {
		t.DelGutterBg = t.DelLineBg
	} else {
		t.DelGutterBg = parseOptionalColor(cfg.Colors.DelGutter, t.DelGutterBg)
	}
	t.DelSignFg = parseOptionalColor(cfg.Colors.DelSign, t.DelSignFg)
	t.VisualBg = parseOptionalColor(cfg.Colors.VisualBg, t.VisualBg)

	t.StatusAdd = t.AddSignFg
	t.StatusDel = t.DelSignFg
	return t
}
