package tui

import (
	"os"
	"path/filepath"
	"testing"

	"charm.land/lipgloss/v2"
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
