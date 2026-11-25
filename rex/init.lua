-- Rex host orchestration starter for rexeditor.
-- Include or merge into ~/.config/rex/init.lua.

local shell = "com.superlogical.terminal.shell"

-- Launch a side-by-side IDE workspace: left 65% Fresh IDE, right 35% agy agent.
local function open_ide_workspace()
  rex.session.new_window({
    layout = rex.layout.horizontal(
      0.65,
      rex.layout.block({
        flavor = shell,
        options = { command = { "fresh" } },
      }),
      rex.layout.block({
        flavor = shell,
        options = { command = { "agy" } },
      })
    ),
  })
end

-- Example keybinding (adjust to avoid conflicts with your existing Rex config):
-- rex.bind("cmd+shift+e", open_ide_workspace)
