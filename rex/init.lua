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
  -- Installed via `make install` into ~/.local/bin/rexeditor (in PATH).
  bin = "rexeditor",

  -- Default open mode for Cmd+Shift+F: "float" | "split"
  default_mode = "float",

  -- File tree sidebar position: "left" | "right" (can also flip live inside TUI with Shift+B)
  tree_side = "left",

  -- Floating pane size as fractions of window size (auto-centered).
  float_width = 0.90,
  float_height = 0.90,

  -- Right split pane width share for rexeditor (0.35 ~ 0.75).
  -- Resize anytime with Alt+Left/Right.
  split_width = 0.58,
}

-- Track each terminal block's latest working directory so Cmd+Shift+F opens
-- rexeditor directly in the focused pane's Git repository.
local block_cwds = {}
if rex.on then
  pcall(function()
    rex.on("terminal.pwd_changed", function(ev)
      if ev and ev.block_id and ev.pwd and ev.pwd ~= "" then
        block_cwds[ev.block_id] = ev.pwd
      end
    end)
  end)
end

local function centered_bounds(w, h)
  local x = math.max(0.0, (1.0 - w) / 2.0)
  local y = math.max(0.0, (1.0 - h) / 2.0)
  return { x, y, w, h }
end

local function resolve_cwd(ctx)
  if ctx and ctx.block_id and block_cwds[ctx.block_id] then
    return block_cwds[ctx.block_id]
  end
  return nil
end

local function rexeditor_block(ctx)
  local opts = {
    command = { config.bin, "ui", "--tree", config.tree_side },
  }
  local cwd = resolve_cwd(ctx)
  if cwd then
    opts.cwd = cwd
  end
  return rex.layout.block({
    flavor = shell,
    label = "rexeditor",
    options = opts,
  })
end

local function open_float(ctx)
  rex.session.new_layer({
    session_id = ctx.session_id,
    bounds = centered_bounds(config.float_width, config.float_height),
    focus = true,
    layout = rexeditor_block(ctx),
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
    layout = rexeditor_block(ctx),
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
-- Cmd+Alt+F   : open rexeditor in right split mode
rex.bind("cmd+shift+f", "rexeditor.open")
rex.bind("cmd+alt+f", "rexeditor.split")
