package tui

import (
	"image/color"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/lang/rexlens/internal/snapshot"
)

func TestDiffThemePresetsDarkAndLight(t *testing.T) {
	t.Parallel()

	for _, name := range DiffThemePresets() {
		dark := newThemeWithConfig(true, ThemeConfig{DiffTheme: name})
		light := newThemeWithConfig(false, ThemeConfig{DiffTheme: name})
		if dark.DiffThemeName != name || light.DiffThemeName != name {
			t.Fatalf("expected preset %q, got dark=%q light=%q", name, dark.DiffThemeName, light.DiffThemeName)
		}
		if dark.AddGutterBg == nil || dark.DelGutterBg == nil || dark.AddWordBg == nil || dark.DelWordBg == nil || dark.VisualBg == nil || light.VisualBg == nil {
			t.Fatalf("expected non-nil gutter/word/visual highlights for %q", name)
		}
		if name == "minimal" {
			if dark.AddLineBg != nil || dark.DelLineBg != nil || light.AddLineBg != nil || light.DelLineBg != nil {
				t.Fatalf("expected minimal preset to keep line backgrounds transparent")
			}
		} else {
			if dark.AddLineBg == nil || dark.DelLineBg == nil || light.AddLineBg == nil || light.DelLineBg == nil {
				t.Fatalf("expected non-nil line backgrounds for %q", name)
			}
			if dark.AddGutterBg != dark.AddLineBg || dark.DelGutterBg != dark.DelLineBg ||
				light.AddGutterBg != light.AddLineBg || light.DelGutterBg != light.DelLineBg {
				t.Fatalf("expected unified row background (gutter == line) for %q", name)
			}
		}
	}

	if got := NormalizeDiffTheme("UNKNOWN"); got != "github" {
		t.Fatalf("expected unknown theme to fall back to github, got %q", got)
	}
}

func TestCustomDiffColorOverridesAndMerge(t *testing.T) {
	t.Parallel()

	base := ThemeConfig{
		DiffTheme: "tokyo",
		Colors: DiffColorConfig{
			AddLine: "#112233",
			DelLine: "#332211",
		},
	}
	override := ThemeConfig{
		Colors: DiffColorConfig{
			AddLine:  "none",
			DelWord:  "#abcdef",
			AddSign:  "not-a-color",
			VisualBg: "#113355",
		},
	}
	merged := MergeThemeConfig(base, override)
	theme := newThemeWithConfig(true, merged)

	if theme.DiffThemeName != "tokyo" {
		t.Fatalf("expected merged DiffTheme to preserve tokyo, got %q", theme.DiffThemeName)
	}
	if theme.AddLineBg != nil {
		t.Fatalf("expected AddLine=\"none\" override to yield nil background, got %v", theme.AddLineBg)
	}
	if theme.DelWordBg != lipgloss.Color("#abcdef") {
		t.Fatalf("expected DelWord hex override #abcdef, got %v", theme.DelWordBg)
	}
	if theme.VisualBg != lipgloss.Color("#113355") {
		t.Fatalf("expected VisualBg override #113355, got %v", theme.VisualBg)
	}
	if theme.DelLineBg != lipgloss.Color("#332211") {
		t.Fatalf("expected preserved DelLine #332211, got %v", theme.DelLineBg)
	}
	if theme.DelGutterBg != theme.DelLineBg {
		t.Fatalf("expected DelGutterBg to sync with overridden DelLineBg (#332211), got %v", theme.DelGutterBg)
	}
	if theme.AddSignFg == nil {
		t.Fatalf("expected invalid hex AddSign to retain preset sign color")
	}
}

func TestLoadThemeConfigFromPath(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missingUC, _ := loadUserConfigFile(filepath.Join(dir, "missing.json"))
	missing := missingUC.Theme()
	if missing.DiffTheme != "" {
		t.Fatalf("expected empty config for missing file, got %+v", missing)
	}

	cfgPath := filepath.Join(dir, "config.json")
	payload := `{"diffTheme":"catppuccin","colors":{"addLine":"#102018","delSign":"#ff5577"}}`
	if err := os.WriteFile(cfgPath, []byte(payload), 0o644); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
	loadedUC, _ := loadUserConfigFile(cfgPath)
	loaded := loadedUC.Theme()
	if loaded.DiffTheme != "catppuccin" || loaded.Colors.AddLine != "#102018" || loaded.Colors.DelSign != "#ff5577" {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}

	watchCfgPath := filepath.Join(dir, "watch-config.json")
	watchPayload := `{"diffTheme":"nord","liveWatch":false,"watchDebounceMs":350}`
	if err := os.WriteFile(watchCfgPath, []byte(watchPayload), 0o644); err != nil {
		t.Fatalf("write watch-config.json: %v", err)
	}
	uc, ok := loadUserConfigFile(watchCfgPath)
	if !ok {
		t.Fatalf("expected loadUserConfigFile to succeed")
	}
	wc := uc.Watch()
	if wc.LiveWatch || wc.DebounceMs != 350 {
		t.Fatalf("unexpected WatchConfig: %+v", wc)
	}

	defWatch := (UserConfig{}).Watch()
	if !defWatch.LiveWatch || defWatch.DebounceMs != 200 {
		t.Fatalf("unexpected default WatchConfig: %+v", defWatch)
	}
}

func TestPaletteCycleDiffColorTheme(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir()})
	if m.theme.DiffThemeName != "github" {
		t.Fatalf("expected initial diff theme github, got %q", m.theme.DiffThemeName)
	}

	next, _ := m.executePaletteAction("cycle-diff-theme")
	m = next.(Model)
	if m.theme.DiffThemeName != "catppuccin" || m.statusMsg != "Diff color theme: catppuccin" {
		t.Fatalf("expected second diff theme catppuccin, got theme=%q status=%q", m.theme.DiffThemeName, m.statusMsg)
	}

	for range 4 {
		next, _ = m.executePaletteAction("cycle-diff-theme")
		m = next.(Model)
	}
	if m.theme.DiffThemeName != "github" {
		t.Fatalf("expected full cycle back to github, got %q", m.theme.DiffThemeName)
	}
}

func cmdHasBackgroundProbe(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	if reflect.ValueOf(cmd).Pointer() == reflect.ValueOf(tea.RequestBackgroundColor).Pointer() {
		return true
	}
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, sub := range batch {
			if cmdHasBackgroundProbe(sub) {
				return true
			}
		}
	}
	return false
}

func TestBackgroundColorMsgShortCircuitsAndSwitches(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir()})
	if !m.theme.IsDark {
		t.Fatalf("expected initial theme to default to dark")
	}

	m.rowsGen = 5
	m.rowCache.entries[rowCacheKey{rowIdx: 0, selected: false}] = "cached-dark-row"

	// Same dark polarity should short-circuit without touching rowsGen or rowCache.
	next, cmd := m.Update(tea.BackgroundColorMsg{Color: color.RGBA{R: 0x10, G: 0x10, B: 0x14, A: 0xff}})
	m = next.(Model)
	if cmd != nil {
		t.Fatalf("expected nil cmd on BackgroundColorMsg, got %v", cmd)
	}
	if !m.theme.IsDark || m.rowsGen != 5 || len(m.rowCache.entries) != 1 {
		t.Fatalf("expected dark BackgroundColorMsg to short-circuit: isDark=%v rowsGen=%d cacheLen=%d", m.theme.IsDark, m.rowsGen, len(m.rowCache.entries))
	}

	// Switching to light polarity should update theme, increment rowsGen, and clear rowCache.
	next, _ = m.Update(tea.BackgroundColorMsg{Color: color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}})
	m = next.(Model)
	if m.theme.IsDark || m.rowsGen != 6 || len(m.rowCache.entries) != 0 {
		t.Fatalf("expected light BackgroundColorMsg to rebuild theme: isDark=%v rowsGen=%d cacheLen=%d", m.theme.IsDark, m.rowsGen, len(m.rowCache.entries))
	}

	// Repeating light polarity should short-circuit again.
	m.rowCache.entries[rowCacheKey{rowIdx: 0, selected: false}] = "cached-light-row"
	next, _ = m.Update(tea.BackgroundColorMsg{Color: color.RGBA{R: 0xf4, G: 0xf4, B: 0xf6, A: 0xff}})
	m = next.(Model)
	if m.theme.IsDark || m.rowsGen != 6 || len(m.rowCache.entries) != 1 {
		t.Fatalf("expected repeated light BackgroundColorMsg to short-circuit: isDark=%v rowsGen=%d cacheLen=%d", m.theme.IsDark, m.rowsGen, len(m.rowCache.entries))
	}

	// Switching back to dark polarity should rebuild again.
	next, _ = m.Update(tea.BackgroundColorMsg{Color: color.RGBA{R: 0x16, G: 0x18, B: 0x22, A: 0xff}})
	m = next.(Model)
	if !m.theme.IsDark || m.rowsGen != 7 || len(m.rowCache.entries) != 0 {
		t.Fatalf("expected dark switch to rebuild theme: isDark=%v rowsGen=%d cacheLen=%d", m.theme.IsDark, m.rowsGen, len(m.rowCache.entries))
	}
}

func TestFocusMsgBackgroundProbeCooldown(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		opts func(t *testing.T) Options
	}{
		{
			name: "stdin-scope",
			opts: func(t *testing.T) Options {
				return Options{
					RepoDir:      t.TempDir(),
					StdinSummary: &snapshot.DiffSummary{Scope: snapshot.ScopeStdin},
				}
			},
		},
		{
			name: "repo-scope",
			opts: func(t *testing.T) Options {
				return Options{RepoDir: t.TempDir()}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := newModel(tc.opts(t))

			// Immediately after newModel (within 1s cooldown), FocusMsg must not emit a probe.
			next, cmd := m.Update(tea.FocusMsg{})
			m = next.(Model)
			if cmdHasBackgroundProbe(cmd) {
				t.Fatalf("expected FocusMsg within cooldown to throttle background probe")
			}

			// After cooldown elapses, FocusMsg must emit RequestBackgroundColor and record lastBgProbe.
			stale := time.Now().Add(-2 * time.Second)
			m.lastBgProbe = stale
			m.reloading = false
			next, cmd = m.Update(tea.FocusMsg{})
			m = next.(Model)
			if !cmdHasBackgroundProbe(cmd) {
				t.Fatalf("expected FocusMsg after cooldown to request background color")
			}
			if !m.lastBgProbe.After(stale) || time.Since(m.lastBgProbe) >= bgProbeCooldown {
				t.Fatalf("expected lastBgProbe to refresh on probe, got %v", m.lastBgProbe)
			}

			// Subsequent immediate FocusMsg must be throttled again.
			m.reloading = false
			next, cmd = m.Update(tea.FocusMsg{})
			m = next.(Model)
			if cmdHasBackgroundProbe(cmd) {
				t.Fatalf("expected second FocusMsg within cooldown to be throttled")
			}
		})
	}
}
