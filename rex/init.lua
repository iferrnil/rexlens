-- Rex host orchestration for rexeditor.
-- Loaded from ~/.config/rex/init.lua via dofile("/Users/lang/workspace/rexeditor/rex/init.lua").
--
-- Appearance & frosted-glass note:
-- Both new_layer (float) and new_split (right pane) spawn native Rex terminal blocks,
-- so they automatically inherit whichever appearance / frosted-glass / theme Rex is
-- actively using (GUI Settings or init.lua). rexeditor keeps its root canvas transparent
-- (SGR 49) and adapts dark/light via OSC 11.

local shell = "com.superlogical.terminal.shell"

-- User-tunable settings (adjust freely and reload Rex config):
local config = {
  bin = "/Users/lang/workspace/rexeditor/bin/rexeditor",

  -- Default open mode for Cmd+Shift+F: "float" | "split"
  default_mode = "float",

  -- File tree sidebar position: "left" | "right" (can also flip live inside TUI with Shift+B)
  tree_side = "left",

  -- Floating pane size as fractions of window size (auto-centered).
  -- 0.90 x 0.90 leaves breathing room around the edges while fitting sidebar tree + split diff.
  float_width = 0.90,
  float_height = 0.90,

  -- Right split pane width share for rexeditor (0.35 ~ 0.75).
  -- 0.58 gives rexeditor enough room for file tree (24-34 cols) + readable diff,
  -- while keeping the agent pane on the left at 42%. Resize anytime with Alt+Left/Right.
  split_width = 0.58,
}

local function centered_bounds(w, h)
  local x = math.max(0.0, (1.0 - w) / 2.0)
  local y = math.max(0.0, (1.0 - h) / 2.0)
  return { x, y, w, h }
end

local function rexeditor_block()
  return rex.layout.block({
    flavor = shell,
    label = "rexeditor",
    options = {
      command = { config.bin, "ui", "--tree", config.tree_side },
    },
  })
end

local function open_float(ctx)
  rex.session.new_layer({
    session_id = ctx.session_id,
    bounds = centered_bounds(config.float_width, config.float_height),
    focus = true,
    layout = rexeditor_block(),
  })
end

local function open_right_split(ctx)
  local before_ratio = math.max(0.20, math.min(0.80, 1.0 - config.split_width))
  rex.session.new_split({
    session_id = ctx.session_id,
    anchor_id = ctx.block_id,
    direction = "horizontal",
    side = "after",
    ratio = before_ratio,
    focus = true,
    layout = rexeditor_block(),
  })
end

rex.action({
  name = "rexeditor.float",
  title = "rexeditor: Open Floating Diff Pane",
  run = open_float,
})

rex.action({
  name = "rexeditor.split",
  title = "rexeditor: Open Right Split Diff Pane",
  run = open_right_split,
})

rex.action({
  name = "rexeditor.open",
  title = "rexeditor: Open Diff (Default Mode)",
  run = function(ctx)
    if config.default_mode == "split" then
      open_right_split(ctx)
    else
      open_float(ctx)
    end
  end,
})

-- Shortcuts (no conflict with existing Kitty-style bindings):
-- Cmd+Shift+F : open rexeditor in default_mode ("float" or "split")
-- Cmd+Alt+F   : open rexeditor in the alternate mode (right split when default is float, and vice versa)
rex.bind("cmd+shift+f", "rexeditor.open")
rex.bind("cmd+alt+f", "rexeditor.split")
