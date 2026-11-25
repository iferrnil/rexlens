-- Rex host orchestration starter for rexeditor.
-- Include or merge into ~/.config/rex/init.lua.

local shell = "com.superlogical.terminal.shell"

-- Launch a side-by-side review workspace: left 60% rexeditor diff sidebar, right 40% agy agent.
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

-- Example keybinding (adjust to avoid conflicts with your existing Rex config):
-- rex.bind("cmd+shift+d", open_diff_workspace)
