-- Rex host orchestration for rexeditor.
-- Include or merge into ~/.config/rex/init.lua.
--
-- Translucency & theme note:
-- rex.session.new_layer spawns a native Rex terminal block, so it automatically
-- inherits whichever active appearance/frosted-glass/theme setting Rex is using
-- (whether configured via Rex GUI Settings or init.lua). rexeditor keeps its
-- root canvas transparent (SGR 49) and adapts dark/light via OSC 11.

local shell = "com.superlogical.terminal.shell"
local rexeditor_bin = "/Users/lang/workspace/rexeditor/bin/rexeditor"

rex.action({
  name = "rexeditor.popup",
  title = "Open rexeditor Diff Popup",
  run = function(ctx)
    rex.session.new_layer({
      session_id = ctx.session_id,
      bounds = { 0.08, 0.08, 0.84, 0.84 },
      focus = true,
      layout = rex.layout.block({
        flavor = shell,
        label = "rexeditor",
        options = {
          command = { rexeditor_bin },
        },
      }),
    })
  end,
})

rex.action({
  name = "rexeditor.split",
  title = "Open rexeditor Diff Beside Focused Pane",
  run = function(ctx)
    rex.session.new_split({
      session_id = ctx.session_id,
      block_id = ctx.block_id,
      direction = "right",
      focus = true,
      layout = rex.layout.block({
        flavor = shell,
        label = "rexeditor",
        options = {
          command = { rexeditor_bin },
        },
      }),
    })
  end,
})

-- Shortcuts (free of conflicts with Kitty-style bindings):
-- Cmd+Shift+D : floating translucent popup inheriting Rex's active appearance
-- Cmd+Alt+D   : split beside the focused pane
rex.bind("cmd+shift+d", "rexeditor.popup")
rex.bind("cmd+alt+d", "rexeditor.split")
