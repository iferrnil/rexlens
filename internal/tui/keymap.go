package tui

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// KeySpec represents zero, one, or multiple key tokens bound to an action.
// JSON supports a string ("ctrl+f"), a string array (["ctrl+f", "p"]),
// false/null (explicitly disabled -> empty non-nil slice), or [].
type KeySpec []string

// UnmarshalJSON parses a single key string, an array of key strings, false, or null.
func (k *KeySpec) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "null" || trimmed == "false" {
		*k = KeySpec{}
		return nil
	}
	if trimmed == "true" {
		return fmt.Errorf("invalid keybinding boolean true (use string, array, or false to disable)")
	}
	if strings.HasPrefix(trimmed, "\"") {
		var single string
		if err := json.Unmarshal(data, &single); err != nil {
			return fmt.Errorf("parsing string keybinding: %w", err)
		}
		if normalizeKeyToken(single) == "" {
			*k = KeySpec{}
			return nil
		}
		*k = KeySpec{single}
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal(data, &arr); err != nil {
			return fmt.Errorf("parsing array keybinding: %w", err)
		}
		out := make(KeySpec, 0, len(arr))
		for _, item := range arr {
			if normalizeKeyToken(item) != "" {
				out = append(out, item)
			}
		}
		*k = out
		return nil
	}
	return fmt.Errorf("invalid keybinding value %s", trimmed)
}

// KeyBindingsConfig maps canonical action names (e.g. "quickOpen", "revertHunk")
// to their configured key specs. A non-nil empty KeySpec explicitly disables an action.
type KeyBindingsConfig map[string]KeySpec

func canonicalActionKey(raw string) string {
	if spec, ok := actionLookupByAlias[normalizeActionAlias(raw)]; ok {
		return spec.name
	}
	return raw
}

// MergeKeyBindingsConfig layers override entries on top of base without mutating inputs,
// normalizing known action aliases so CLI/Lua overrides always win over config.json.
func MergeKeyBindingsConfig(base, override KeyBindingsConfig) KeyBindingsConfig {
	out := make(KeyBindingsConfig, len(base)+len(override))
	for k, v := range base {
		if v != nil {
			out[canonicalActionKey(k)] = slices.Clone(v)
		}
	}
	for k, v := range override {
		ck := canonicalActionKey(k)
		if v == nil {
			out[ck] = KeySpec{}
			continue
		}
		out[ck] = slices.Clone(v)
	}
	return out
}

// ParseKeyBindingsJSON parses a JSON object mapping action names to key specs.
func ParseKeyBindingsJSON(raw string) (KeyBindingsConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return KeyBindingsConfig{}, nil
	}
	var cfg KeyBindingsConfig
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return nil, fmt.Errorf("parsing keybindings json: %w", err)
	}
	if cfg == nil {
		return KeyBindingsConfig{}, nil
	}
	return cfg, nil
}

// KeyAction identifies a configurable TUI action.
type KeyAction int

const (
	actNone KeyAction = iota
	// Main view actions
	actQuit
	actHelp
	actCommandPalette
	actQuickOpen
	actRepoSearch
	actJumpBack
	actSearch
	actCommentsPanel
	actDown
	actUp
	actLeft
	actRight
	actHalfPageDown
	actHalfPageUp
	actTop
	actBottom
	actResetHScroll
	actNextMatch
	actPrevMatch
	actNextChange
	actPrevChange
	actPrevFile
	actNextFile
	actSwitchPane
	actToggleSplit
	actToggleFullContext
	actToggleWrap
	actToggleAllFiles
	actToggleHideReviewed
	actCycleTreeSort
	actCycleChangesFilter
	actToggleSidebar
	actFlipSidebar
	actReload
	actScopeChanges
	actScopeCommits
	actScopeBranch
	actScopeTurns
	actPrevHistory
	actNextHistory
	actVisualSelect
	actVisualSend
	actToggleReviewed
	actAddComment
	actToggleCommentStatus
	actDeleteComment
	actCopyCode
	actCopyLocation
	actRevertHunk
	actRevertFile
	actEdit

	// Comments panel actions
	actCommentsSend
	actCommentsSendOne
	actCommentsSelect
	actCommentsFilter
	actCommentsCycleKind
	actCommentsAddGeneral
	actCommentsEdit
	actCommentsToggleStatus
	actCommentsDelete
	actCommentsPrune
	actCommentsCopy
)

type keyContext uint8

const (
	ctxMain keyContext = iota + 1
	ctxComments
)

type actionSpec struct {
	action   KeyAction
	name     string
	ctx      keyContext
	defaults []string
}

var actionSpecs = []actionSpec{
	// Main view
	{actQuit, "quit", ctxMain, []string{"q"}},
	{actHelp, "help", ctxMain, []string{"?"}},
	{actCommandPalette, "commandPalette", ctxMain, []string{":"}},
	{actQuickOpen, "quickOpen", ctxMain, []string{"ctrl+p"}},
	{actRepoSearch, "repoSearch", ctxMain, []string{"ctrl+g"}},
	{actJumpBack, "jumpBack", ctxMain, []string{"ctrl+o"}},
	{actSearch, "search", ctxMain, []string{"/"}},
	{actCommentsPanel, "commentsPanel", ctxMain, []string{"m"}},
	{actDown, "down", ctxMain, []string{"j"}},
	{actUp, "up", ctxMain, []string{"k"}},
	{actLeft, "left", ctxMain, []string{"h"}},
	{actRight, "right", ctxMain, []string{"l"}},
	{actHalfPageDown, "halfPageDown", ctxMain, []string{"d", "ctrl+d"}},
	{actHalfPageUp, "halfPageUp", ctxMain, []string{"u", "ctrl+u"}},
	{actTop, "top", ctxMain, []string{"g"}},
	{actBottom, "bottom", ctxMain, []string{"G"}},
	{actResetHScroll, "resetHScroll", ctxMain, []string{"0"}},
	{actNextMatch, "nextMatch", ctxMain, []string{"n"}},
	{actPrevMatch, "prevMatch", ctxMain, []string{"N"}},
	{actNextChange, "nextChange", ctxMain, []string{"}"}},
	{actPrevChange, "prevChange", ctxMain, []string{"{"}},
	{actPrevFile, "prevFile", ctxMain, []string{"["}},
	{actNextFile, "nextFile", ctxMain, []string{"]"}},
	{actSwitchPane, "switchPane", ctxMain, []string{"tab"}},
	{actToggleSplit, "toggleSplit", ctxMain, []string{"s", "|"}},
	{actToggleFullContext, "toggleFullContext", ctxMain, []string{"f"}},
	{actToggleWrap, "toggleWrap", ctxMain, []string{"w"}},
	{actToggleAllFiles, "toggleAllFiles", ctxMain, []string{"a"}},
	{actToggleHideReviewed, "toggleHideReviewed", ctxMain, []string{"H"}},
	{actCycleTreeSort, "cycleTreeSort", ctxMain, []string{"O"}},
	{actCycleChangesFilter, "cycleChangesFilter", ctxMain, []string{"S"}},
	{actToggleSidebar, "toggleSidebar", ctxMain, []string{"b", "ctrl+b"}},
	{actFlipSidebar, "flipSidebar", ctxMain, []string{"B"}},
	{actReload, "reload", ctxMain, []string{"r"}},
	{actScopeChanges, "scopeChanges", ctxMain, []string{"1"}},
	{actScopeCommits, "scopeCommits", ctxMain, []string{"2"}},
	{actScopeBranch, "scopeBranch", ctxMain, []string{"3"}},
	{actScopeTurns, "scopeTurns", ctxMain, []string{"4"}},
	{actPrevHistory, "prevHistory", ctxMain, []string{","}},
	{actNextHistory, "nextHistory", ctxMain, []string{"."}},
	{actVisualSelect, "visualSelect", ctxMain, []string{"v"}},
	{actVisualSend, "visualSend", ctxMain, []string{"s"}},
	{actToggleReviewed, "toggleReviewed", ctxMain, []string{"space"}},
	{actAddComment, "addComment", ctxMain, []string{"c"}},
	{actToggleCommentStatus, "toggleCommentStatus", ctxMain, []string{"t"}},
	{actDeleteComment, "deleteComment", ctxMain, []string{"D"}},
	{actCopyCode, "copyCode", ctxMain, []string{"y"}},
	{actCopyLocation, "copyLocation", ctxMain, []string{"Y"}},
	{actRevertHunk, "revertHunk", ctxMain, []string{"x"}},
	{actRevertFile, "revertFile", ctxMain, []string{"X"}},
	{actEdit, "edit", ctxMain, []string{"e"}},

	// Comments panel
	{actCommentsSend, "commentsSend", ctxComments, []string{"s"}},
	{actCommentsSendOne, "commentsSendOne", ctxComments, []string{"S"}},
	{actCommentsSelect, "commentsSelect", ctxComments, []string{"space"}},
	{actCommentsFilter, "commentsFilter", ctxComments, []string{"f", "tab"}},
	{actCommentsCycleKind, "commentsCycleKind", ctxComments, []string{"K"}},
	{actCommentsAddGeneral, "commentsAddGeneral", ctxComments, []string{"a"}},
	{actCommentsEdit, "commentsEdit", ctxComments, []string{"e"}},
	{actCommentsToggleStatus, "commentsToggleStatus", ctxComments, []string{"t"}},
	{actCommentsDelete, "commentsDelete", ctxComments, []string{"D"}},
	{actCommentsPrune, "commentsPrune", ctxComments, []string{"p"}},
	{actCommentsCopy, "commentsCopy", ctxComments, []string{"y"}},
}

var actionLookupByAlias = func() map[string]actionSpec {
	out := make(map[string]actionSpec, len(actionSpecs))
	for _, spec := range actionSpecs {
		out[normalizeActionAlias(spec.name)] = spec
	}
	return out
}()

var specByAction = func() map[KeyAction]actionSpec {
	out := make(map[KeyAction]actionSpec, len(actionSpecs))
	for _, spec := range actionSpecs {
		out[spec.action] = spec
	}
	return out
}()

var fixedMainFallbacks = map[string]KeyAction{
	"down":   actDown,
	"up":     actUp,
	"left":   actLeft,
	"right":  actRight,
	"pgdown": actHalfPageDown,
	"pgup":   actHalfPageUp,
	"home":   actTop,
	"end":    actBottom,
}

func normalizeActionAlias(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r == '_' || r == '-' || r == ' ' {
			continue
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// normalizeKeyToken canonicalizes user-configured or incoming Bubble Tea key strings.
// Single-rune tokens preserve case ("b" vs "B"); multi-rune tokens are lowercased ("Ctrl+P" -> "ctrl+p").
func normalizeKeyToken(raw string) string {
	if raw == " " {
		return "space"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if strings.Contains(raw, " ") {
			return "space"
		}
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) == 1 {
		return trimmed
	}
	lower := strings.ToLower(trimmed)
	if lower == "spacebar" {
		return "space"
	}
	return lower
}

func isReservedSafetyKey(norm string) bool {
	return norm == "ctrl+c" || norm == "esc" || norm == "escape" || norm == "enter" || norm == "return"
}

// Keymap holds the resolved action->keys and key->action lookup tables for a Model.
type Keymap struct {
	bindings    map[KeyAction][]string
	mainMap     map[string]KeyAction
	commentsMap map[string]KeyAction
	warnings    []string
}

// NewKeymap builds a resolved Keymap by layering user overrides on top of defaults.
func NewKeymap(cfg KeyBindingsConfig) Keymap {
	km := Keymap{
		bindings:    make(map[KeyAction][]string, len(actionSpecs)),
		mainMap:     make(map[string]KeyAction, len(actionSpecs)),
		commentsMap: make(map[string]KeyAction, len(actionSpecs)),
		warnings:    []string{},
	}

	overrides := make(map[KeyAction]KeySpec, len(cfg))
	if len(cfg) > 0 {
		for _, rawName := range slices.Sorted(maps.Keys(cfg)) {
			spec, ok := actionLookupByAlias[normalizeActionAlias(rawName)]
			if !ok {
				km.warnings = append(km.warnings, fmt.Sprintf("unknown action %q", rawName))
				continue
			}
			overrides[spec.action] = cfg[rawName]
		}
	}

	registerKeys := func(spec actionSpec, rawKeys []string) {
		clean := make([]string, 0, len(rawKeys))
		seen := make(map[string]bool, len(rawKeys))
		for _, rk := range rawKeys {
			nk := normalizeKeyToken(rk)
			if nk == "" {
				continue
			}
			if isReservedSafetyKey(nk) {
				km.warnings = append(km.warnings, fmt.Sprintf("ignored reserved key %q for %s", rk, spec.name))
				continue
			}
			if seen[nk] {
				continue
			}
			seen[nk] = true
			clean = append(clean, nk)
		}
		km.bindings[spec.action] = clean

		// actVisualSend is resolved only during visualMode, so it does not occupy mainMap.
		if spec.action == actVisualSend {
			return
		}

		targetMap := km.mainMap
		if spec.ctx == ctxComments {
			targetMap = km.commentsMap
		}
		for _, nk := range clean {
			if prev, exists := targetMap[nk]; exists && prev != spec.action {
				prevName := specByAction[prev].name
				km.warnings = append(km.warnings, fmt.Sprintf("key %q reassigned from %s to %s", nk, prevName, spec.name))
				km.bindings[prev] = slices.DeleteFunc(km.bindings[prev], func(tok string) bool {
					return tok == nk
				})
			}
			targetMap[nk] = spec.action
		}
	}

	// Pass 1: defaults for non-overridden actions so explicit overrides always take precedence.
	for _, spec := range actionSpecs {
		if _, overridden := overrides[spec.action]; overridden {
			continue
		}
		registerKeys(spec, spec.defaults)
	}

	// Pass 2: explicit user overrides win over any colliding un-overridden defaults.
	for _, spec := range actionSpecs {
		ov, overridden := overrides[spec.action]
		if !overridden {
			continue
		}
		registerKeys(spec, ov)
	}

	// Post-pass: check visualSend overlaps against final mainMap (including actions declared after visualSend).
	if _, visualOverridden := overrides[actVisualSend]; visualOverridden {
		for _, nk := range km.bindings[actVisualSend] {
			if prev, exists := km.mainMap[nk]; exists && prev != actToggleSplit {
				prevName := specByAction[prev].name
				km.warnings = append(km.warnings, fmt.Sprintf("key %q for %s overlaps %s in visual mode", nk, specByAction[actVisualSend].name, prevName))
			}
		}
	}

	// Post-pass: warn if a comments-panel binding shadows up/down navigation in handleCommentsListKey.
	navKeys := make(map[string]bool, len(km.bindings[actDown])+len(km.bindings[actUp]))
	for _, nk := range km.bindings[actDown] {
		navKeys[nk] = true
	}
	for _, nk := range km.bindings[actUp] {
		navKeys[nk] = true
	}
	for _, spec := range actionSpecs {
		if spec.ctx != ctxComments {
			continue
		}
		for _, nk := range km.bindings[spec.action] {
			if navKeys[nk] {
				km.warnings = append(km.warnings, fmt.Sprintf("key %q for %s overlaps navigation in comments panel", nk, spec.name))
			}
		}
	}

	return km
}

// IsEnabled reports whether act has at least one active key binding.
func (k Keymap) IsEnabled(act KeyAction) bool {
	return len(k.bindings[act]) > 0
}

// Warnings returns non-fatal configuration diagnostics collected when building the keymap.
func (k Keymap) Warnings() []string {
	return slices.Clone(k.warnings)
}

// Matches reports whether rawKey (after canonicalization) triggers act.
func (k Keymap) Matches(act KeyAction, rawKey string) bool {
	nk := normalizeKeyToken(rawKey)
	if nk == "" {
		return false
	}
	return slices.Contains(k.bindings[act], nk)
}

// ResolveMain resolves a key press in the main TUI view (including fixed navigation fallbacks).
func (k Keymap) ResolveMain(rawKey string, visualMode bool) (KeyAction, bool) {
	nk := normalizeKeyToken(rawKey)
	if nk == "" {
		return actNone, false
	}
	if visualMode && k.Matches(actVisualSend, nk) {
		return actVisualSend, true
	}
	if act, ok := k.mainMap[nk]; ok {
		return act, true
	}
	if act, ok := fixedMainFallbacks[nk]; ok {
		return act, true
	}
	return actNone, false
}

// ResolveComments resolves a key press inside the comments management overlay.
func (k Keymap) ResolveComments(rawKey string) (KeyAction, bool) {
	nk := normalizeKeyToken(rawKey)
	if nk == "" {
		return actNone, false
	}
	act, ok := k.commentsMap[nk]
	return act, ok
}

// FormatKeyToken formats a normalized key token cleanly for UI badges and help text.
func FormatKeyToken(tok string) string {
	nk := normalizeKeyToken(tok)
	switch nk {
	case "":
		return "—"
	case "space":
		return "Space"
	case "tab":
		return "Tab"
	case "esc", "escape":
		return "Esc"
	case "enter", "return":
		return "Enter"
	case "pgdown":
		return "PgDn"
	case "pgup":
		return "PgUp"
	}
	if strings.Contains(nk, "+") {
		parts := strings.Split(nk, "+")
		for i, p := range parts {
			switch p {
			case "ctrl":
				parts[i] = "Ctrl"
			case "alt":
				parts[i] = "Alt"
			case "shift":
				parts[i] = "Shift"
			case "cmd", "super", "meta":
				parts[i] = "Cmd"
			default:
				if len(p) == 1 && p[0] >= 'a' && p[0] <= 'z' {
					parts[i] = strings.ToUpper(p)
				} else if len(p) > 0 {
					parts[i] = strings.ToUpper(p[:1]) + p[1:]
				}
			}
		}
		return strings.Join(parts, "+")
	}
	return nk
}

// Primary returns the first formatted key bound to act, or "—" when disabled.
func (k Keymap) Primary(act KeyAction) string {
	keys := k.bindings[act]
	if len(keys) == 0 {
		return "—"
	}
	return FormatKeyToken(keys[0])
}

// Label returns all keys bound to act joined by "/", or "—" when disabled.
func (k Keymap) Label(act KeyAction) string {
	keys := k.bindings[act]
	if len(keys) == 0 {
		return "—"
	}
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = FormatKeyToken(key)
	}
	return strings.Join(parts, "/")
}

// PairSlash formats two related actions tightly as "a/b".
func (k Keymap) PairSlash(a, b KeyAction) string {
	return k.Primary(a) + "/" + k.Primary(b)
}

// PairSpaced formats two related actions with spaces as "a / b".
func (k Keymap) PairSpaced(a, b KeyAction) string {
	return k.Primary(a) + " / " + k.Primary(b)
}

// SeqLabel formats a two-step shortcut sequence as "a → b", or "—" if disabled.
func (k Keymap) SeqLabel(a, b KeyAction) string {
	pa := k.Primary(a)
	pb := k.Primary(b)
	if pa == "—" || pb == "—" {
		return "—"
	}
	return pa + " → " + pb
}
