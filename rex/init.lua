-- Rex host orchestration for rexeditor.
-- Include or merge into ~/.config/rex/init.lua.

local shell = "com.superlogical.terminal.shell"

-- Mode 1: Centered floating translucent popup (inherits Rex pane translucency & theme).
local function open_diff_popup()
  rex.session.new_layer({
    bounds = { 0.08, 0.08, 0.84, 0.84 },
    layout = rex.layout.block({
      flavor = shell,
      options = { command = { "rexeditor" } },
    }),
  })
end

-- Mode 2: Side-by-side persistent review workspace (left 60% rexeditor, right 40% agy).
local function open_diff_workspace()
  rex.session.new_window({
    layout = rex.layout.horizontal(
      0.60,
      rex.layout.block({
        flavor = shell,
        options = { command = { "rexeditor" } },
      }),
      rex.layout.block({
        flavor = shell,
        options = { command = { "agy" } },
      })
    ),
  })
end

-- Example keybindings (uncomment and adjust to avoid conflicts with your Rex config):
-- rex.bind("cmd+shift+d", open_diff_popup)
-- rex.bind("cmd+alt+d", open_diff_workspace)
